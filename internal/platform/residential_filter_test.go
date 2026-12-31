package platform

import (
	"net/netip"
	"testing"
)

func TestResidentialFilterQualificationAndEviction(t *testing.T) {
	prevCfg := GetResidentialConfig()
	defer func() {
		_, _ = UpdateResidentialConfig(prevCfg)
		SetResidentialIPInspector(nil)
	}()

	cfg := DefaultResidentialConfig()
	cfg.Enabled = true
	cfg.Suffix = "_home"
	cfg.IncludeMobile = true
	cfg.MaxRiskScore = 25
	cfg.ExcludeProxy = true
	if _, err := UpdateResidentialConfig(cfg); err != nil {
		t.Fatalf("UpdateResidentialConfig: %v", err)
	}

	if !IsResidentialPlatformName("hk_home") || !IsResidentialPlatformName("US_HOME") {
		t.Fatalf("expected hk_home and US_HOME to match suffix")
	}
	if IsResidentialPlatformName("hk") || IsResidentialPlatformName("_home") {
		t.Fatalf("did not expect hk or _home to match")
	}

	ipHomeClean := netip.MustParseAddr("1.1.1.1")
	ipMobileClean := netip.MustParseAddr("2.2.2.2")
	ipHomeDirty := netip.MustParseAddr("3.3.3.3")
	ipHomeProxy := netip.MustParseAddr("4.4.4.4")
	ipDatacenter := netip.MustParseAddr("5.5.5.5")

	SetResidentialIPInspector(func(ip netip.Addr) ResidentialIPInfo {
		switch ip {
		case ipHomeClean:
			return ResidentialIPInfo{IsResidential: true, HasScore: true, Score: 10}
		case ipMobileClean:
			return ResidentialIPInfo{IsMobile: true, HasScore: false}
		case ipHomeDirty:
			return ResidentialIPInfo{IsResidential: true, HasScore: true, Score: 45}
		case ipHomeProxy:
			return ResidentialIPInfo{IsResidential: true, IsProxy: true, HasScore: true, Score: 15}
		case ipDatacenter:
			return ResidentialIPInfo{IsDatacenter: true, HasScore: true, Score: 0}
		default:
			return ResidentialIPInfo{}
		}
	})

	if !IsEgressIPQualifiedResidential(ipHomeClean) {
		t.Fatalf("expected clean residential IP to qualify")
	}
	if !IsEgressIPQualifiedResidential(ipMobileClean) {
		t.Fatalf("expected clean mobile IP to qualify when include_mobile=true")
	}
	if IsEgressIPQualifiedResidential(ipHomeDirty) {
		t.Fatalf("expected high-score residential IP to be evicted")
	}
	if IsEgressIPQualifiedResidential(ipHomeProxy) {
		t.Fatalf("expected proxy-flagged residential IP to be evicted")
	}
	if IsEgressIPQualifiedResidential(ipDatacenter) {
		t.Fatalf("expected datacenter IP to be rejected")
	}

	// Turn off include_mobile -> mobile IP should be evicted.
	cfg.IncludeMobile = false
	if _, err := UpdateResidentialConfig(cfg); err != nil {
		t.Fatalf("UpdateResidentialConfig: %v", err)
	}
	if IsEgressIPQualifiedResidential(ipMobileClean) {
		t.Fatalf("expected mobile IP to be rejected when include_mobile=false")
	}
}
