// Package registry is phantompkg's own layer: the one thing pkgxray does not
// do. It answers two questions about an npm package name — does it exist in the
// registry at all, and (if so) is it suspiciously new / low-download in a way
// consistent with a hallucinated name that was just squatted.
package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Endpoints (confirmed with the user before wiring):
//   - existence + created date: GET https://registry.npmjs.org/<name>
//     (a full packument; HTTP 404 means the name does not exist)
//   - weekly downloads:         GET https://api.npmjs.org/downloads/point/last-week/<name>
const (
	DefaultRegistryBase  = "https://registry.npmjs.org"
	DefaultDownloadsBase = "https://api.npmjs.org/downloads/point/last-week"
)

// Meta is what the gate needs to know about a package name.
type Meta struct {
	Name            string    `json:"name"`
	Exists          bool      `json:"exists"`
	CreatedAt       time.Time `json:"createdAt,omitempty"`     // npm time.created — the package's earliest publish
	LatestVersion   string    `json:"latestVersion,omitempty"` // dist-tags.latest, for evidence
	WeeklyDownloads int       `json:"weeklyDownloads"`
	// DownloadsKnown is false when the downloads API had no figure for this
	// package (typically because it's brand new and the stats pipeline hasn't
	// counted it yet). It's surfaced honestly in evidence; the freshness check
	// treats an unknown count as 0 (i.e. low), because "too new to have stats"
	// is itself part of the just-squatted signal.
	DownloadsKnown bool `json:"downloadsKnown"`
}

// Client looks up npm package metadata. The gate depends on this interface so
// tests inject a fake — no network, no live registry.
type Client interface {
	Lookup(ctx context.Context, name string) (Meta, error)
}

// NpmClient is the real Client, backed by the public npm registry + downloads
// API. Base URLs are fields so tests can point it at an httptest server.
type NpmClient struct {
	HTTP          *http.Client
	RegistryBase  string
	DownloadsBase string
}

// New returns an NpmClient with sensible defaults.
func New() *NpmClient {
	return &NpmClient{
		HTTP:          &http.Client{Timeout: 10 * time.Second},
		RegistryBase:  DefaultRegistryBase,
		DownloadsBase: DefaultDownloadsBase,
	}
}

// Lookup resolves existence, created date, and weekly downloads. A definitive
// non-existence (registry 404) short-circuits: downloads are not queried.
func (c *NpmClient) Lookup(ctx context.Context, name string) (Meta, error) {
	meta := Meta{Name: name}

	created, latest, exists, err := c.packument(ctx, name)
	if err != nil {
		return meta, err
	}
	meta.Exists = exists
	if !exists {
		return meta, nil
	}
	meta.CreatedAt = created
	meta.LatestVersion = latest

	// Downloads are best-effort. A transport failure here does not sink the
	// whole lookup — existence and freshness-by-age still stand, and an unknown
	// count is treated as low downstream.
	if dl, known, derr := c.downloads(ctx, name); derr == nil {
		meta.WeeklyDownloads = dl
		meta.DownloadsKnown = known
	}
	return meta, nil
}

// packument fetches the registry document for existence + created date.
func (c *NpmClient) packument(ctx context.Context, name string) (created time.Time, latest string, exists bool, err error) {
	base := c.RegistryBase
	if base == "" {
		base = DefaultRegistryBase
	}
	u := base + "/" + encodePkgPath(name)
	resp, err := c.get(ctx, u)
	if err != nil {
		return time.Time{}, "", false, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		// fall through to decode
	case http.StatusNotFound:
		return time.Time{}, "", false, nil // definitive: the name doesn't exist
	default:
		return time.Time{}, "", false, fmt.Errorf("npm registry returned HTTP %d for %q", resp.StatusCode, name)
	}

	var body struct {
		Time     map[string]string `json:"time"`
		DistTags struct {
			Latest string `json:"latest"`
		} `json:"dist-tags"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return time.Time{}, "", true, fmt.Errorf("decoding packument for %q: %w", name, err)
	}
	if ts, ok := body.Time["created"]; ok {
		// npm timestamps carry fractional seconds ("…:53.762Z"); Go's RFC3339
		// parse accepts a fractional-second field even though the layout omits it.
		if t, perr := time.Parse(time.RFC3339, ts); perr == nil {
			created = t.UTC()
		}
	}
	return created, body.DistTags.Latest, true, nil
}

// downloads fetches last-week downloads. A 404 / error payload means "no stats
// for this package yet" (known=false), which is normal for a very new package
// and is NOT treated as a lookup failure.
func (c *NpmClient) downloads(ctx context.Context, name string) (count int, known bool, err error) {
	base := c.DownloadsBase
	if base == "" {
		base = DefaultDownloadsBase
	}
	// The downloads point API takes the raw name (scope slash unescaped).
	resp, err := c.get(ctx, base+"/"+name)
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return 0, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return 0, false, fmt.Errorf("npm downloads API returned HTTP %d for %q", resp.StatusCode, name)
	}
	var body struct {
		Downloads int    `json:"downloads"`
		Error     string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, false, err
	}
	if body.Error != "" {
		return 0, false, nil
	}
	return body.Downloads, true, nil
}

func (c *NpmClient) get(ctx context.Context, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	return client.Do(req)
}

// encodePkgPath builds the registry path for a name. For a scoped name it keeps
// the leading "@" and URL-encodes the "/" ("@scope/pkg" -> "@scope%2Fpkg"),
// which the registry accepts; unscoped names are path-escaped as-is.
func encodePkgPath(name string) string {
	if strings.HasPrefix(name, "@") {
		if i := strings.Index(name, "/"); i >= 0 {
			return name[:i] + "%2F" + url.PathEscape(name[i+1:])
		}
	}
	return url.PathEscape(name)
}
