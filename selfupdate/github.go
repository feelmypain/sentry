package selfupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Repo is the default GitHub release source ("owner/repo"). The owner can
// override this to another GitHub repository in Settings, subject to strict
// owner/repo validation and the GitHub-only HTTPS host allowlist below.
const Repo = "feelmypain/sentry"

// latestURL is the default repository's "latest stable release" endpoint. It
// automatically skips prereleases and drafts.
const latestURL = "https://api.github.com/repos/feelmypain/sentry/releases/latest"

var (
	reGitHubOwner = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	reGitHubRepo  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

// NormalizeRepo validates and normalizes a GitHub repository reference into
// "owner/repo". Empty input resolves to the default Repo ("feelmypain/sentry").
// Accepts "owner/repo", "github.com/owner/repo", or "https://github.com/owner/repo(.git)".
func NormalizeRepo(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Repo, nil
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("invalid GitHub repository URL: %w", err)
		}
		if u.Scheme != "https" && u.Scheme != "http" {
			return "", fmt.Errorf("unsupported repository URL scheme: %s", u.Scheme)
		}
		host := strings.ToLower(u.Hostname())
		if host != "github.com" && host != "www.github.com" {
			return "", fmt.Errorf("update repository must be hosted on github.com, got %s", u.Hostname())
		}
		s = u.Path
	} else {
		lower := strings.ToLower(s)
		switch {
		case strings.HasPrefix(lower, "github.com/"):
			s = s[len("github.com/"):]
		case strings.HasPrefix(lower, "www.github.com/"):
			s = s[len("www.github.com/"):]
		}
	}
	s = strings.Trim(s, "/")
	s = strings.TrimSuffix(s, ".git")
	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return "", fmt.Errorf("GitHub repository must be in owner/repo format")
	}
	owner, name := parts[0], parts[1]
	if !reGitHubOwner.MatchString(owner) || !reGitHubRepo.MatchString(name) || name == "." || name == ".." {
		return "", fmt.Errorf("invalid GitHub repository slug: %q", raw)
	}
	return owner + "/" + name, nil
}

// LatestURLForRepo builds the GitHub latest-release API URL for repo.
func LatestURLForRepo(repo string) (string, error) {
	norm, err := NormalizeRepo(repo)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", norm), nil
}

// allowedHosts limits the domains the upgrade path may reach. Together with
// checkRedirect below, any hop redirected to a host outside this list fails outright
// — this is the first gate against DNS poisoning / man-in-the-middle swapping out the
// binary; the second is the SHA256SUMS comparison.
var allowedHosts = map[string]bool{
	"api.github.com":                       true,
	"github.com":                           true,
	"objects.githubusercontent.com":        true, // the object storage release assets actually land in
	"release-assets.githubusercontent.com": true,
	"raw.githubusercontent.com":            true,
}

// Release holds the fields we care about from a GitHub Release.
type Release struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	HTMLURL     string    `json:"html_url"`
	Assets      []Asset   `json:"assets"`
}

// Asset is a single file attached to a Release.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

// NewClient builds an HTTP client that only accepts trusted release hosts. An empty
// proxy means a direct connection.
//
// The default Transport is deliberately not reused: the upgrade path must enforce TLS
// with certificate verification and must not be affected by an InsecureSkipVerify or
// similar set elsewhere.
func NewClient(proxy string) *http.Client {
	tr := &http.Transport{
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	if p := strings.TrimSpace(proxy); p != "" {
		if pu, err := url.Parse(p); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   30 * time.Minute, // downloading the whole package; can't be capped at per-request timeouts
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return checkURL(req.URL)
		},
	}
}

// checkURL enforces https plus the domain allowlist.
func checkURL(u *url.URL) error {
	if u.Scheme != "https" {
		return fmt.Errorf("rejected non-HTTPS address: %s", u.Scheme+"://"+u.Host)
	}
	if !allowedHosts[strings.ToLower(u.Hostname())] {
		return fmt.Errorf("rejected untrusted release host: %s", u.Hostname())
	}
	return nil
}

// FetchLatest queries the latest stable release for the default Repo.
func FetchLatest(ctx context.Context, c *http.Client) (*Release, error) {
	return FetchLatestForRepo(ctx, c, Repo)
}

// FetchLatestForRepo queries GitHub for the latest stable release of repo.
func FetchLatestForRepo(ctx context.Context, c *http.Client, repo string) (*Release, error) {
	norm, err := NormalizeRepo(repo)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", norm)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if err := checkURL(req.URL); err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "sentry-selfupdate")

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to reach GitHub (you can configure a global proxy in system settings): %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusForbidden, resp.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("GitHub API rate-limited, please try again later")
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("repository %s has not published any stable release yet", norm)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub returned %d", resp.StatusCode)
	}

	var rel Release
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("failed to parse Release: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return nil, fmt.Errorf("Release is missing a tag")
	}
	return &rel, nil
}

// AssetName returns the release package name for the current platform, matching
// build.sh's package_binary: sentry-<version>-<os>-<arch>.zip (version without the v
// prefix).
func AssetName(tag, goos, goarch string) string {
	return fmt.Sprintf("sentry-%s-%s-%s.zip", strings.TrimPrefix(tag, "v"), goos, goarch)
}

// FindAsset looks up an asset in the Release by name.
func (r *Release) FindAsset(name string) (Asset, bool) {
	for _, a := range r.Assets {
		if strings.EqualFold(a.Name, name) {
			return a, true
		}
	}
	return Asset{}, false
}
