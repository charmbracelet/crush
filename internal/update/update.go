package update

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const userAgent = "crush/1.0"

// releasesURL is the GitHub API endpoint for Crush releases. It is a
// variable so tests can point it at a local server.
var releasesURL = "https://api.github.com/repos/charmbracelet/crush/releases"

// Default is the default [Client].
var Default Client = &github{}

// Info contains information about an available update.
type Info struct {
	Current string
	Latest  string
	URL     string
	// Notes is the release notes of the latest version, in Markdown.
	Notes string
}

// Matches a version string like:
// v0.0.0-0.20251231235959-06c807842604
var goInstallRegexp = regexp.MustCompile(`^v?\d+\.\d+\.\d+-\d+\.\d{14}-[0-9a-f]{12}$`)

func (i Info) IsDevelopment() bool {
	return i.Current == "devel" || i.Current == "unknown" || strings.Contains(i.Current, "dirty") || goInstallRegexp.MatchString(i.Current)
}

// IsStable reports whether version is a tagged, non pre-release version,
// such as v0.12.3. Development builds and pre-releases are not stable.
func IsStable(version string) bool {
	return version != "" && !strings.Contains(version, "-") && !(Info{Current: version}).IsDevelopment()
}

// Available returns true if there's an update available.
//
// If both current and latest are stable versions, returns true if versions are
// different.
// If current is a pre-release and latest isn't, returns true.
// If latest is a pre-release and current isn't, returns false.
func (i Info) Available() bool {
	cpr := strings.Contains(i.Current, "-")
	lpr := strings.Contains(i.Latest, "-")
	// current is pre release && latest isn't a prerelease
	if cpr && !lpr {
		return true
	}
	// latest is pre release && current isn't a prerelease
	if lpr && !cpr {
		return false
	}
	return i.Current != i.Latest
}

// Check checks if a new version is available.
func Check(ctx context.Context, current string, client Client) (Info, error) {
	info := Info{
		Current: current,
		Latest:  current,
	}

	release, err := client.Latest(ctx)
	if err != nil {
		return info, fmt.Errorf("failed to fetch latest release: %w", err)
	}

	info.Latest = strings.TrimPrefix(release.TagName, "v")
	info.Current = strings.TrimPrefix(info.Current, "v")
	info.URL = release.HTMLURL
	info.Notes = release.Body
	return info, nil
}

// Release represents a GitHub release.
type Release struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
	// Body is the release notes in Markdown.
	Body string `json:"body"`
}

// Client is a client that can get the latest release.
type Client interface {
	Latest(ctx context.Context) (*Release, error)
}

type github struct{}

// Latest implements [Client].
func (c *github) Latest(ctx context.Context) (*Release, error) {
	return fetchRelease(ctx, releasesURL+"/latest")
}

// ForVersion fetches the GitHub release of the given version, with or
// without its leading "v".
func ForVersion(ctx context.Context, version string) (*Release, error) {
	tag := "v" + strings.TrimPrefix(version, "v")
	return fetchRelease(ctx, releasesURL+"/tags/"+url.PathEscape(tag))
}

// ErrRateLimited is returned when GitHub refuses more requests for now.
var ErrRateLimited = errors.New("GitHub's API rate limit was reached. Try again later, or set GITHUB_TOKEN to raise the limit")

func fetchRelease(ctx context.Context, endpoint string) (*Release, error) {
	token := cmp.Or(os.Getenv("GITHUB_TOKEN"), os.Getenv("GH_TOKEN"))
	resp, err := getRelease(ctx, endpoint, token)
	if err == nil && resp.StatusCode == http.StatusUnauthorized && token != "" {
		// A stale token must not stop the check: public releases need none.
		resp.Body.Close()
		resp, err = getRelease(ctx, endpoint, "")
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if resp.Header.Get("X-RateLimit-Remaining") == "0" {
			return nil, ErrRateLimited
		}
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("GitHub API returned status %d: %s", resp.StatusCode, string(body))
	}

	var release Release
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return nil, err
	}

	return &release, nil
}

// getRelease requests a release, authenticated when there is a token: the
// limit for anonymous requests is shared by everyone behind the same
// address, and is easily used up.
func getRelease(ctx context.Context, endpoint, token string) (*http.Response, error) {
	client := &http.Client{
		Timeout: 30 * time.Second,
	}

	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return client.Do(req)
}
