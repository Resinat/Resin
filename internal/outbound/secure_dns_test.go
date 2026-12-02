package outbound

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"

	mDNS "github.com/miekg/dns"
)

type failoverDNSTransport struct {
	adapter.DNSTransport
	exchange func(context.Context, *mDNS.Msg) (*mDNS.Msg, error)
}

func (t *failoverDNSTransport) Exchange(ctx context.Context, message *mDNS.Msg) (*mDNS.Msg, error) {
	return t.exchange(ctx, message)
}

func TestSecureDNSFailoverTransport_ReservesFallbackBudget(t *testing.T) {
	for _, fastFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "first_times_out", true: "fast_error_then_timeout"}[fastFirst], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
			defer cancel()
			parentDeadline, _ := ctx.Deadline()
			var attempts []string
			var contexts []context.Context
			response := successDNSResponse("node.example.")
			firstError := errors.New("first upstream unavailable")
			upstreams := map[string]adapter.DNSTransport{}
			for _, tag := range []string{"first", "second", "third"} {
				upstreams[tag] = &failoverDNSTransport{exchange: func(attempt context.Context, _ *mDNS.Msg) (*mDNS.Msg, error) {
					attempts = append(attempts, tag)
					contexts = append(contexts, attempt)
					deadline, ok := attempt.Deadline()
					if !ok || deadline.After(parentDeadline) || attempt.Err() != nil {
						t.Fatalf("%s has no live budget within the parent deadline", tag)
					}
					if fastFirst && tag == "first" {
						return nil, firstError
					}
					if (!fastFirst && tag == "first") || (fastFirst && tag == "second") {
						if !deadline.Before(parentDeadline) {
							t.Fatal("early upstream could consume the whole parent budget")
						}
						<-attempt.Done()
						return nil, attempt.Err()
					}
					return response, nil
				}}
			}
			transport := &secureDNSFailoverTransport{
				manager:      &stubDNSTransportManager{transports: upstreams},
				upstreamTags: []string{"first", "second", "third"},
			}
			got, err := transport.Exchange(ctx, dnsQuestion("node.example."))
			wantAttempts := []string{"first", "second"}
			if fastFirst {
				wantAttempts = append(wantAttempts, "third")
			}
			if err != nil || got != response || !slices.Equal(attempts, wantAttempts) {
				t.Fatalf("fallback failed or changed order: attempts=%v response=%v error=%v", attempts, got, err)
			}
			if ctx.Err() != nil {
				t.Fatalf("fallback consumed or canceled the parent budget: %v", ctx.Err())
			}
			firstDeadline, _ := contexts[0].Deadline()
			secondDeadline, _ := contexts[1].Deadline()
			if !secondDeadline.After(firstDeadline) {
				t.Fatal("fallback did not receive a later deadline")
			}
			for _, attempt := range contexts {
				if attempt.Err() == nil {
					t.Fatal("completed attempt context was not released")
				}
			}
		})
	}
}

func TestSecureDNSFailoverTransport_TotalDeadlineAndCancellation(t *testing.T) {
	for _, kind := range []string{"deadline", "canceled_before", "canceled_during"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			parentDeadline, _ := ctx.Deadline()
			if kind == "canceled_before" {
				cancel()
			}
			var attempts []string
			var contexts []context.Context
			upstreams := map[string]adapter.DNSTransport{}
			for _, tag := range []string{"first", "second", "third"} {
				upstreams[tag] = &failoverDNSTransport{exchange: func(attempt context.Context, _ *mDNS.Msg) (*mDNS.Msg, error) {
					attempts = append(attempts, tag)
					contexts = append(contexts, attempt)
					deadline, ok := attempt.Deadline()
					if !ok || deadline.After(parentDeadline) {
						t.Fatal("attempt extended the total deadline")
					}
					if kind == "canceled_during" {
						cancel()
					}
					<-attempt.Done()
					return nil, attempt.Err()
				}}
			}
			transport := &secureDNSFailoverTransport{
				manager:      &stubDNSTransportManager{transports: upstreams},
				upstreamTags: []string{"first", "second", "third"},
			}
			_, err := transport.Exchange(ctx, dnsQuestion("node.example."))
			wantError, wantCalls := context.Canceled, 0
			if kind == "deadline" {
				wantError, wantCalls = context.DeadlineExceeded, 3
			} else if kind == "canceled_during" {
				wantCalls = 1
			}
			if !errors.Is(err, wantError) || (kind != "deadline" && !errors.Is(ctx.Err(), wantError)) {
				t.Fatalf("lost parent deadline or cancellation: parent=%v error=%v", ctx.Err(), err)
			}
			if kind == "deadline" && (len(attempts) == 0 || len(attempts) > wantCalls) {
				t.Fatalf("invalid attempts within total deadline: %v", attempts)
			}
			if kind != "deadline" && len(attempts) != wantCalls {
				t.Fatalf("attempts after deadline/cancellation: %v", attempts)
			}
			for _, attempt := range contexts {
				if attempt.Err() == nil {
					t.Fatal("attempt outlived the total deadline/cancellation")
				}
			}
		})
	}
}

func TestSecureDNSFailoverTransport_WithoutDeadline(t *testing.T) {
	type contextKey struct{}
	ctx := context.WithValue(context.Background(), contextKey{}, "preserved")
	cause := errors.New("transport failure")
	upstream := &failoverDNSTransport{exchange: func(attempt context.Context, _ *mDNS.Msg) (*mDNS.Msg, error) {
		if attempt != ctx {
			t.Fatal("added a deadline or replaced an unlimited context")
		}
		return nil, cause
	}}
	transport := &secureDNSFailoverTransport{
		manager:      &stubDNSTransportManager{transports: map[string]adapter.DNSTransport{"only": upstream}},
		upstreamTags: []string{"only"},
	}
	_, err := transport.Exchange(ctx, dnsQuestion("node.example."))
	if !errors.Is(err, cause) {
		t.Fatalf("lost original transport error: %v", err)
	}
}

func TestSecureDNSFailoverTransport_UDPTimeoutFallsBack(t *testing.T) {
	var addresses []string
	for _, respond := range []bool{false, true} {
		packet, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		server := &mDNS.Server{
			PacketConn: packet,
			Handler: mDNS.HandlerFunc(func(writer mDNS.ResponseWriter, query *mDNS.Msg) {
				if respond {
					response := successDNSResponse(query.Question[0].Name)
					response.SetReply(query)
					_ = writer.WriteMsg(response)
				}
			}),
		}
		go func() { _ = server.ActivateAndServe() }()
		t.Cleanup(func() { _ = server.Shutdown() })
		addresses = append(addresses, "udp://"+packet.LocalAddr().String())
	}
	builder, err := NewSingboxBuilderWithConfig(SingboxBuilderConfig{DNSUpstreams: addresses})
	if err != nil {
		t.Fatal(err)
	}
	defer builder.Close()
	transport, _ := builder.dnsTransportManager.Transport(secureDNSFailoverTransportTag)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	response, err := transport.Exchange(ctx, dnsQuestion("node.example."))
	if err != nil || response == nil || len(response.Answer) != 1 || ctx.Err() != nil {
		t.Fatalf("real UDP fallback failed within total budget: response=%v error=%v parent=%v", response, err, ctx.Err())
	}
}
