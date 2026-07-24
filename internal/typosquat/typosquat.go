// Package typosquat flags a package whose name is a near-miss of a popular npm
// package — the shape of a malicious clone registered under a subtly misspelled
// name (lodahs → lodash, expres → express, reactt → react). Unlike existence and
// freshness, a typosquat is a package that DOES exist; the signal is purely the
// name's proximity to a well-known one.
//
// It compares against an embedded, rank-ordered corpus of the most popular
// unscoped npm packages (the top slice of npm-high-impact by Titus Wormer), so
// it needs no network access — matching slopgate's offline-capable posture.
// Regenerate popular.txt from a newer npm-high-impact release as the ecosystem
// shifts; only unscoped names are used (a scope can't be squatted from outside).
package typosquat

import (
	"bufio"
	_ "embed"
	"fmt"
	"strings"
)

//go:embed popular.txt
var popularData string

var (
	popular     = map[string]struct{}{} // fast "is this itself popular?" check
	popularList []string                // rank order preserved, for scanning
)

func init() {
	sc := bufio.NewScanner(strings.NewReader(popularData))
	for sc.Scan() {
		n := strings.TrimSpace(sc.Text())
		if n == "" {
			continue
		}
		if _, seen := popular[n]; seen {
			continue
		}
		popular[n] = struct{}{}
		popularList = append(popularList, n)
	}
}

// Tuning, deliberately conservative so legitimate names aren't false-flagged:
const (
	// minLen skips very short names, where distance-1 collisions are everywhere.
	minLen = 4
	// A name this long or longer may match at distance 2 (a longer name has room
	// for a plausible two-character slip); shorter names only match at distance 1.
	longThreshold = 8
	// A candidate with at least this many known weekly downloads is an
	// established package in its own right, not a squat — real typosquats are
	// low-traffic. Only applied when the download count is actually known.
	establishedDownloads = 5000
)

// Result is the typosquat assessment for one package name.
type Result struct {
	// Eligible is true when the name looks like a typosquat of a popular package.
	// On its own this makes the package REVIEW-eligible (the gate folds it).
	Eligible bool `json:"eligible"`
	// Nearest is the popular package the name resembles; Distance is the edit
	// distance to it (1 or 2).
	Nearest  string   `json:"nearest,omitempty"`
	Distance int      `json:"distance,omitempty"`
	Reasons  []string `json:"reasons,omitempty"`
}

// Assess reports whether name looks like a typosquat of a popular package.
// weeklyDownloads / downloadsKnown come from the registry lookup: an established
// package (many downloads) is never flagged, and a name that IS itself popular
// is never flagged.
func Assess(name string, weeklyDownloads int, downloadsKnown bool) Result {
	n := strings.ToLower(strings.TrimSpace(name))

	// Scoped names and very short names are out of scope.
	if n == "" || strings.HasPrefix(n, "@") || len(n) < minLen {
		return Result{}
	}
	// It IS a popular package — not a squat of one.
	if _, ok := popular[n]; ok {
		return Result{}
	}
	// A package with real traction isn't a typosquat (those are low-traffic).
	if downloadsKnown && weeklyDownloads >= establishedDownloads {
		return Result{}
	}

	maxDist := 1
	if len(n) >= longThreshold {
		maxDist = 2
	}
	nearest, dist := nearestPopular(n, maxDist)
	if nearest == "" {
		return Result{}
	}
	return Result{
		Eligible: true,
		Nearest:  nearest,
		Distance: dist,
		Reasons: []string{
			fmt.Sprintf("name is %d edit%s from the popular package %q — possible typosquat",
				dist, plural(dist), nearest),
		},
	}
}

// nearestPopular returns the closest popular package within maxDist and its
// distance, or ("", 0) if nothing is that close. Scans in rank order and
// short-circuits on a distance-1 hit (nothing beats a single edit).
func nearestPopular(name string, maxDist int) (string, int) {
	best := ""
	bestDist := maxDist + 1
	for _, p := range popularList {
		if abs(len(p)-len(name)) >= bestDist {
			continue // length alone rules it out
		}
		d := boundedOSA(name, p, bestDist-1)
		if d < bestDist {
			best, bestDist = p, d
			if bestDist == 1 {
				break
			}
		}
	}
	if best == "" {
		return "", 0
	}
	return best, bestDist
}

// boundedOSA is the optimal-string-alignment (Damerau-Levenshtein with adjacent
// transpositions) distance between a and b, capped at max: if the true distance
// exceeds max it returns max+1 without finishing. Transpositions matter because
// swapped adjacent characters (lodahs→lodash) are a classic typosquat.
func boundedOSA(a, b string, max int) int {
	la, lb := len(a), len(b)
	if abs(la-lb) > max {
		return max + 1
	}
	prev2 := make([]int, lb+1)
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		rowMin := cur[0]
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			v := min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				if t := prev2[j-2] + 1; t < v {
					v = t
				}
			}
			cur[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > max {
			return max + 1
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[lb]
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
