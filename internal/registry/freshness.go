package registry

import (
	"fmt"
	"time"
)

// Freshness is phantompkg's freshness assessment of a package.
type Freshness struct {
	// Eligible is true when the package is suspiciously new AND low-download —
	// the shape of a hallucinated name that was just squatted. On its own this
	// makes the package REVIEW-eligible (the gate folds it with pkgxray).
	Eligible bool `json:"eligible"`
	// AgeDays is the whole-day age of the package (from CreatedAt), or -1 when
	// the created date is unknown.
	AgeDays int `json:"ageDays"`
	// Reasons explains an eligible verdict in human terms.
	Reasons []string `json:"reasons,omitempty"`
}

// AssessFreshness applies the thresholds. Freshness is eligible only when BOTH
// hold: the package is younger than ageDays AND has fewer than minDownloads
// weekly downloads. Either threshold at 0 disables that half (and thus
// freshness entirely, since both are required). `now` is injected for tests.
//
// The download half uses Meta.WeeklyDownloads, which is 0 when the count is
// unknown (Meta.DownloadsKnown == false) — a brand-new package with no stats
// yet reads as low, which is intentional: "too new to have download stats" is
// part of the just-squatted signal, and freshness still requires the age half
// to also trip, so an established package can't be flagged this way.
func AssessFreshness(m Meta, ageDays, minDownloads int, now time.Time) Freshness {
	f := Freshness{AgeDays: -1}

	young := false
	if !m.CreatedAt.IsZero() {
		f.AgeDays = int(now.Sub(m.CreatedAt).Hours() / 24)
		young = ageDays > 0 && f.AgeDays < ageDays
	}
	lowDownloads := minDownloads > 0 && m.WeeklyDownloads < minDownloads

	f.Eligible = young && lowDownloads
	if f.Eligible {
		f.Reasons = []string{
			fmt.Sprintf("package first published %d days ago (< %d-day freshness threshold)", f.AgeDays, ageDays),
			downloadsReason(m, minDownloads),
		}
	}
	return f
}

func downloadsReason(m Meta, minDownloads int) string {
	if !m.DownloadsKnown {
		return fmt.Sprintf("no weekly-download stats yet (treated as < %d)", minDownloads)
	}
	return fmt.Sprintf("%d weekly downloads (< %d)", m.WeeklyDownloads, minDownloads)
}
