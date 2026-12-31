package subscription

import "testing"

func TestParseUserinfoHeader(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		wantOK bool
		want   Userinfo
	}{
		{
			name:   "empty",
			raw:    "",
			wantOK: false,
		},
		{
			name:   "unknown keys only",
			raw:    "foo=1; bar=2",
			wantOK: false,
		},
		{
			name:   "standard format",
			raw:    "upload=16884874750; download=4686473047; total=64424509440; expire=1798075369",
			wantOK: true,
			want: Userinfo{
				Upload:   16884874750,
				Download: 4686473047,
				Total:    64424509440,
				Expire:   1798075369,
			},
		},
		{
			name:   "case insensitive and scientific notation",
			raw:    "Upload=1.5e3; DOWNLOAD=2048.5; Total=107374182400; Expire=0; extra=abc",
			wantOK: true,
			want: Userinfo{
				Upload:   1500,
				Download: 2048,
				Total:    107374182400,
				Expire:   0,
			},
		},
		{
			name:   "partial fields without expire",
			raw:    "download=1024; total=4096",
			wantOK: true,
			want: Userinfo{
				Download: 1024,
				Total:    4096,
			},
		},
		{
			name:   "negative and invalid values ignored",
			raw:    "upload=-10; download=abc; total=5000; expire=-1",
			wantOK: true,
			want: Userinfo{
				Total: 5000,
			},
		},
		{
			name:   "all invalid values",
			raw:    "upload=-10; download=nan; total=inf",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseUserinfoHeader(tc.raw)
			if ok != tc.wantOK {
				t.Fatalf("ParseUserinfoHeader(%q) ok = %v, want %v", tc.raw, ok, tc.wantOK)
			}
			if !tc.wantOK {
				if got != nil {
					t.Fatalf("expected nil userinfo, got %+v", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("expected non-nil userinfo")
			}
			if *got != tc.want {
				t.Fatalf("got %+v, want %+v", *got, tc.want)
			}
		})
	}
}
