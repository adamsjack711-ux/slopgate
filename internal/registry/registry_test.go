package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestClient wires an NpmClient to a stub server that serves both the
// packument and downloads endpoints off the same handler.
func newTestClient(h http.HandlerFunc) (*NpmClient, *httptest.Server) {
	srv := httptest.NewServer(h)
	c := &NpmClient{
		HTTP:          srv.Client(),
		RegistryBase:  srv.URL + "/reg",
		DownloadsBase: srv.URL + "/dl",
	}
	return c, srv
}

func TestLookupExistingPackage(t *testing.T) {
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/reg/"):
			w.Write([]byte(`{"dist-tags":{"latest":"4.21.0"},"time":{"created":"2010-01-05T12:00:00.500Z","4.21.0":"2024-01-01T00:00:00Z"}}`))
		case strings.HasPrefix(r.URL.Path, "/dl/"):
			w.Write([]byte(`{"downloads":123456,"package":"express"}`))
		}
	})
	defer srv.Close()

	meta, err := c.Lookup(context.Background(), "express")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !meta.Exists {
		t.Fatal("express should exist")
	}
	if meta.LatestVersion != "4.21.0" {
		t.Errorf("latest = %q", meta.LatestVersion)
	}
	if !meta.CreatedAt.Equal(time.Date(2010, 1, 5, 12, 0, 0, 500_000_000, time.UTC)) {
		t.Errorf("createdAt = %v (fractional seconds should parse)", meta.CreatedAt)
	}
	if meta.WeeklyDownloads != 123456 || !meta.DownloadsKnown {
		t.Errorf("downloads = %d known=%v", meta.WeeklyDownloads, meta.DownloadsKnown)
	}
}

func TestLookupNonExistentShortCircuits(t *testing.T) {
	var downloadsHit bool
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/dl/") {
			downloadsHit = true
		}
		if strings.HasPrefix(r.URL.Path, "/reg/") {
			http.NotFound(w, r)
		}
	})
	defer srv.Close()

	meta, err := c.Lookup(context.Background(), "totally-hallucinated-pkg-xyz")
	if err != nil {
		t.Fatalf("a 404 is definitive non-existence, not an error: %v", err)
	}
	if meta.Exists {
		t.Fatal("should not exist")
	}
	if downloadsHit {
		t.Fatal("downloads must not be queried once existence is disproven")
	}
}

func TestLookupNewPackageNoDownloadStats(t *testing.T) {
	// Registry 200 but downloads 404: brand-new package, stats not counted yet.
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/reg/") {
			w.Write([]byte(`{"dist-tags":{"latest":"0.0.1"},"time":{"created":"2026-07-20T00:00:00Z"}}`))
			return
		}
		http.NotFound(w, r)
	})
	defer srv.Close()

	meta, err := c.Lookup(context.Background(), "brand-new-thing")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !meta.Exists {
		t.Fatal("should exist")
	}
	if meta.DownloadsKnown {
		t.Fatal("downloads should be unknown for a package with no stats")
	}
	if meta.WeeklyDownloads != 0 {
		t.Fatalf("unknown downloads should read as 0, got %d", meta.WeeklyDownloads)
	}
}

func TestLookupRegistryErrorIsPropagated(t *testing.T) {
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	defer srv.Close()

	if _, err := c.Lookup(context.Background(), "x"); err == nil {
		t.Fatal("a 500 from the registry should surface as an error")
	}
}

func TestEncodePkgPath(t *testing.T) {
	cases := map[string]string{
		"express":     "express",
		"left-pad":    "left-pad",
		"@scope/pkg":  "@scope%2Fpkg",
		"@babel/core": "@babel%2Fcore",
	}
	for in, want := range cases {
		if got := encodePkgPath(in); got != want {
			t.Errorf("encodePkgPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAssessFreshness(t *testing.T) {
	now := time.Date(2026, 7, 23, 0, 0, 0, 0, time.UTC)
	newDate := now.AddDate(0, 0, -5) // 5 days old
	oldDate := now.AddDate(-3, 0, 0) // 3 years old

	cases := []struct {
		name         string
		meta         Meta
		wantEligible bool
	}{
		{
			name:         "new + low downloads => eligible",
			meta:         Meta{CreatedAt: newDate, WeeklyDownloads: 3, DownloadsKnown: true},
			wantEligible: true,
		},
		{
			name:         "new + unknown downloads => eligible (no stats yet is part of the signal)",
			meta:         Meta{CreatedAt: newDate, DownloadsKnown: false},
			wantEligible: true,
		},
		{
			name:         "new but popular => not eligible",
			meta:         Meta{CreatedAt: newDate, WeeklyDownloads: 5000, DownloadsKnown: true},
			wantEligible: false,
		},
		{
			name:         "old + low downloads => not eligible (age half fails)",
			meta:         Meta{CreatedAt: oldDate, WeeklyDownloads: 3, DownloadsKnown: true},
			wantEligible: false,
		},
		{
			name:         "unknown created date => not eligible",
			meta:         Meta{WeeklyDownloads: 1, DownloadsKnown: true},
			wantEligible: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := AssessFreshness(tc.meta, 30, 100, now)
			if f.Eligible != tc.wantEligible {
				t.Fatalf("eligible = %v, want %v (%+v)", f.Eligible, tc.wantEligible, f)
			}
			if f.Eligible && len(f.Reasons) == 0 {
				t.Fatal("an eligible freshness verdict must carry reasons")
			}
		})
	}
}

func TestAssessFreshnessDisabledByZeroThreshold(t *testing.T) {
	now := time.Date(2026, 7, 23, 0, 0, 0, 0, time.UTC)
	m := Meta{CreatedAt: now.AddDate(0, 0, -1), WeeklyDownloads: 0, DownloadsKnown: false}
	if AssessFreshness(m, 0, 100, now).Eligible {
		t.Fatal("ageDays=0 should disable freshness")
	}
	if AssessFreshness(m, 30, 0, now).Eligible {
		t.Fatal("minDownloads=0 should disable freshness")
	}
}
