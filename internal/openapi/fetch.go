package openapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultRawBaseURL = "https://raw.githubusercontent.com"
	defaultAPIBaseURL = "https://api.github.com"
	defaultFetchUA    = "oxidegen"
)

// FetchOptions specifies which OpenAPI specification to retrieve from a GitHub
// repository such as oxidecomputer/omicron.
type FetchOptions struct {
	// Repository is the GitHub owner/repo (for example "oxidecomputer/omicron").
	Repository string
	// Revision is a Git commit SHA, branch name, or tag in Repository.
	Revision string
	// SpecDir is the directory inside Repository containing OpenAPI documents
	// (for example "openapi/nexus").
	SpecDir string
	// LatestFile is the filename inside SpecDir pointing to (or containing) the
	// current OpenAPI document (for example "nexus-latest.json").
	LatestFile string
}

// FetchResult holds the validated OpenAPI document and provenance metadata
// returned by Fetcher.Fetch.
type FetchResult struct {
	RequestedRevision string
	ResolvedRevision  string
	ResolvedFromAPI   bool
	SourceFilename    string
	SourceURL         string
	APIVersion        string
	Data              []byte
}

// Fetcher retrieves OpenAPI specifications from GitHub repositories.
type Fetcher struct {
	HTTPClient *http.Client
	RawBaseURL string
	APIBaseURL string
	Token      string
	UserAgent  string
}

// NewFetcher returns a Fetcher configured for GitHub with sensible defaults.
// If GITHUB_TOKEN or GH_TOKEN is set in the environment, it is used for
// GitHub API commit-SHA resolution.
func NewFetcher() *Fetcher {
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		token = os.Getenv("GH_TOKEN")
	}
	return &Fetcher{
		HTTPClient: &http.Client{Timeout: 60 * time.Second},
		RawBaseURL: defaultRawBaseURL,
		APIBaseURL: defaultAPIBaseURL,
		Token:      token,
		UserAgent:  defaultFetchUA,
	}
}

// Fetch retrieves and validates the OpenAPI 3.0.x document for opts.Revision.
//
// If opts.Revision is not already a full 40-character commit SHA, Fetch resolves
// it to a pinned commit SHA via the GitHub commits API so callers can record an
// immutable revision. If the GitHub API is rate-limited or unreachable, Fetch
// falls back to fetching directly at opts.Revision and leaves ResolvedFromAPI
// false.
//
// In oxidecomputer/omicron, openapi/nexus/nexus-latest.json is a Git symlink to
// the versioned specification (for example nexus-2026120700.0.0-56fd2a.json).
// Because raw.githubusercontent.com serves symlink targets as plain text rather
// than following them, Fetch detects non-JSON pointer content and fetches the
// referenced file from the same directory.
func (f *Fetcher) Fetch(ctx context.Context, opts FetchOptions) (*FetchResult, error) {
	if err := validateFetchOptions(opts); err != nil {
		return nil, err
	}

	resolvedRev := opts.Revision
	resolvedFromAPI := false
	if isFullCommitSHA(opts.Revision) {
		resolvedRev = strings.ToLower(opts.Revision)
		resolvedFromAPI = true
	} else {
		sha, err := f.resolveCommitSHA(ctx, opts.Repository, opts.Revision)
		if err != nil {
			if _, ok := errors.AsType[*revisionNotFoundError](err); ok {
				return nil, err
			}
			// Non-404 API failure (for example rate limit or offline API): proceed with
			// the requested revision directly against raw.githubusercontent.com.
		} else {
			resolvedRev = sha
			resolvedFromAPI = true
		}
	}

	latestURL, err := f.rawFileURL(opts.Repository, resolvedRev, opts.SpecDir, opts.LatestFile)
	if err != nil {
		return nil, err
	}
	latestBody, err := f.getBytes(ctx, latestURL, "")
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", latestURL, err)
	}

	var (
		specData       []byte
		sourceFilename string
		sourceURL      string
	)
	trimmed := bytes.TrimSpace(latestBody)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty response from %s", latestURL)
	}
	if trimmed[0] == '{' {
		// LatestFile directly contains the OpenAPI JSON document.
		specData = latestBody
		sourceFilename = opts.LatestFile
		sourceURL = latestURL
	} else {
		// LatestFile is a Git symlink containing the relative target filename.
		target, err := validateRelativeTarget(string(trimmed))
		if err != nil {
			return nil, fmt.Errorf("invalid symlink target in %s: %w", latestURL, err)
		}
		targetURL, err := f.rawFileURL(opts.Repository, resolvedRev, opts.SpecDir, target)
		if err != nil {
			return nil, err
		}
		specData, err = f.getBytes(ctx, targetURL, "")
		if err != nil {
			return nil, fmt.Errorf("fetch %s: %w", targetURL, err)
		}
		sourceFilename = target
		sourceURL = targetURL
	}

	doc, err := Parse(specData)
	if err != nil {
		return nil, fmt.Errorf("validate downloaded spec from %s: %w", sourceURL, err)
	}
	if strings.TrimSpace(doc.Info.Version) == "" {
		return nil, fmt.Errorf("downloaded spec from %s has empty info.version", sourceURL)
	}

	return &FetchResult{
		RequestedRevision: opts.Revision,
		ResolvedRevision:  resolvedRev,
		ResolvedFromAPI:   resolvedFromAPI,
		SourceFilename:    sourceFilename,
		SourceURL:         sourceURL,
		APIVersion:        doc.Info.Version,
		Data:              specData,
	}, nil
}

// WriteFileAtomic writes data to path via a temporary file in the same
// directory and renames it into place so partial writes cannot corrupt path.
func WriteFileAtomic(dest string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".oxidegen-*")
	if err != nil {
		return fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file %q: %w", tmpName, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file %q: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %q: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return fmt.Errorf("rename %q to %q: %w", tmpName, dest, err)
	}
	cleanup = false
	return nil
}

type revisionNotFoundError struct {
	repo string
	rev  string
}

func (e *revisionNotFoundError) Error() string {
	return fmt.Sprintf("revision %q not found in %s", e.rev, e.repo)
}

func (f *Fetcher) resolveCommitSHA(ctx context.Context, repo, rev string) (string, error) {
	base := f.APIBaseURL
	if base == "" {
		base = defaultAPIBaseURL
	}
	owner, name, _ := strings.Cut(repo, "/")
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil {
		return "", fmt.Errorf("invalid api base URL %q: %w", base, err)
	}
	u = u.JoinPath("repos", owner, name, "commits", rev)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github.sha")
	if f.UserAgent != "" {
		req.Header.Set("User-Agent", f.UserAgent)
	}
	if f.Token != "" {
		req.Header.Set("Authorization", "Bearer "+f.Token)
	}

	resp, err := f.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity {
		return "", &revisionNotFoundError{repo: repo, rev: rev}
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github api status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	sha := strings.ToLower(strings.TrimSpace(string(body)))
	if !isFullCommitSHA(sha) {
		return "", fmt.Errorf("unexpected commit sha %q from github api", sha)
	}
	return sha, nil
}

func (f *Fetcher) rawFileURL(repo, rev, specDir, filename string) (string, error) {
	base := f.RawBaseURL
	if base == "" {
		base = defaultRawBaseURL
	}
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil {
		return "", fmt.Errorf("invalid raw base URL %q: %w", base, err)
	}
	owner, name, _ := strings.Cut(repo, "/")
	segments := []string{owner, name, rev}
	for seg := range strings.SplitSeq(strings.Trim(specDir, "/"), "/") {
		if seg != "" {
			segments = append(segments, seg)
		}
	}
	for seg := range strings.SplitSeq(strings.Trim(filename, "/"), "/") {
		if seg != "" {
			segments = append(segments, seg)
		}
	}
	return u.JoinPath(segments...).String(), nil
}

func (f *Fetcher) getBytes(ctx context.Context, rawURL, accept string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if f.UserAgent != "" {
		req.Header.Set("User-Agent", f.UserAgent)
	}

	resp, err := f.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200] + "..."
		}
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, msg)
	}
	return body, nil
}

func (f *Fetcher) httpClient() *http.Client {
	if f.HTTPClient != nil {
		return f.HTTPClient
	}
	return http.DefaultClient
}

func validateFetchOptions(opts FetchOptions) error {
	owner, repo, ok := strings.Cut(opts.Repository, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return fmt.Errorf("invalid repository %q (expected owner/repo)", opts.Repository)
	}
	if strings.TrimSpace(opts.Revision) == "" || strings.ContainsAny(opts.Revision, " \t\r\n") {
		return fmt.Errorf("invalid revision %q", opts.Revision)
	}
	if strings.TrimSpace(opts.SpecDir) == "" {
		return errors.New("spec directory must not be empty")
	}
	if strings.TrimSpace(opts.LatestFile) == "" {
		return errors.New("latest filename must not be empty")
	}
	return nil
}

func validateRelativeTarget(target string) (string, error) {
	if target == "" || strings.ContainsAny(target, "\r\n") {
		return "", fmt.Errorf("unexpected target %q", target)
	}
	if strings.HasPrefix(target, "/") || strings.Contains(target, "\\") {
		return "", fmt.Errorf("target %q must be a relative POSIX path", target)
	}
	cleaned := path.Clean(target)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("target %q escapes spec directory", target)
	}
	return cleaned, nil
}

func isFullCommitSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
