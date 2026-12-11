package openapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oxidecomputer/oxide.go/internal/openapi"
)

const sampleSpec = `{
  "openapi": "3.0.3",
  "info": {
    "title": "Oxide Region API",
    "version": "2026121001.0.0"
  },
  "paths": {}
}`

func TestFetcherSymlinkAndFullSHA(t *testing.T) {
	const sha = "dff1ebc6d63f19c44513de849cff55ed3136f06a"
	apiCalled := false
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalled = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer apiSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oxidecomputer/omicron/" + sha + "/openapi/nexus/nexus-latest.json":
			_, _ = w.Write([]byte("nexus-2026121001.0.0-4fb59d.json\n"))
		case "/oxidecomputer/omicron/" + sha + "/openapi/nexus/nexus-2026121001.0.0-4fb59d.json":
			_, _ = w.Write([]byte(sampleSpec))
		default:
			http.NotFound(w, r)
		}
	}))
	defer rawSrv.Close()

	f := &openapi.Fetcher{
		HTTPClient: rawSrv.Client(),
		RawBaseURL: rawSrv.URL,
		APIBaseURL: apiSrv.URL,
	}
	res, err := f.Fetch(context.Background(), openapi.FetchOptions{
		Repository: "oxidecomputer/omicron",
		Revision:   strings.ToUpper(sha),
		SpecDir:    "openapi/nexus",
		LatestFile: "nexus-latest.json",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if apiCalled {
		t.Fatal("expected GitHub API not to be called for a full 40-char commit SHA")
	}
	if res.ResolvedRevision != sha {
		t.Fatalf("ResolvedRevision = %q, want %q", res.ResolvedRevision, sha)
	}
	if !res.ResolvedFromAPI {
		t.Fatal("expected ResolvedFromAPI = true for full commit SHA")
	}
	if res.SourceFilename != "nexus-2026121001.0.0-4fb59d.json" {
		t.Fatalf("SourceFilename = %q", res.SourceFilename)
	}
	if res.APIVersion != "2026121001.0.0" {
		t.Fatalf("APIVersion = %q, want 2026121001.0.0", res.APIVersion)
	}
	if string(res.Data) != sampleSpec {
		t.Fatalf("unexpected spec payload: %s", res.Data)
	}
}

func TestFetcherResolvesShortRefViaGitHubAPI(t *testing.T) {
	const fullSHA = "7adb16aa6343849d30fe9ce25d5fe16524f37802"
	var gotAccept, gotAuth string

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/oxidecomputer/omicron/commits/main" {
			http.NotFound(w, r)
			return
		}
		gotAccept = r.Header.Get("Accept")
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(fullSHA + "\n"))
	}))
	defer apiSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oxidecomputer/omicron/" + fullSHA + "/openapi/nexus/nexus-latest.json":
			_, _ = w.Write([]byte("nexus-2026121001.0.0-4fb59d.json"))
		case "/oxidecomputer/omicron/" + fullSHA + "/openapi/nexus/nexus-2026121001.0.0-4fb59d.json":
			_, _ = w.Write([]byte(sampleSpec))
		default:
			http.NotFound(w, r)
		}
	}))
	defer rawSrv.Close()

	f := &openapi.Fetcher{
		HTTPClient: rawSrv.Client(),
		RawBaseURL: rawSrv.URL,
		APIBaseURL: apiSrv.URL,
		Token:      "ghp_test",
	}
	res, err := f.Fetch(context.Background(), openapi.FetchOptions{
		Repository: "oxidecomputer/omicron",
		Revision:   "main",
		SpecDir:    "openapi/nexus",
		LatestFile: "nexus-latest.json",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if gotAccept != "application/vnd.github.sha" {
		t.Fatalf("Accept = %q, want application/vnd.github.sha", gotAccept)
	}
	if gotAuth != "Bearer ghp_test" {
		t.Fatalf("Authorization = %q, want Bearer ghp_test", gotAuth)
	}
	if res.ResolvedRevision != fullSHA || !res.ResolvedFromAPI {
		t.Fatalf("resolved = (%q, %v), want (%q, true)", res.ResolvedRevision, res.ResolvedFromAPI, fullSHA)
	}
}

func TestFetcherDirectJSONWithoutSymlink(t *testing.T) {
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oxidecomputer/omicron/"+sha+"/openapi/nexus/nexus-latest.json" {
			_, _ = w.Write([]byte(sampleSpec))
			return
		}
		http.NotFound(w, r)
	}))
	defer rawSrv.Close()

	f := &openapi.Fetcher{
		HTTPClient: rawSrv.Client(),
		RawBaseURL: rawSrv.URL,
	}
	res, err := f.Fetch(context.Background(), openapi.FetchOptions{
		Repository: "oxidecomputer/omicron",
		Revision:   sha,
		SpecDir:    "openapi/nexus",
		LatestFile: "nexus-latest.json",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if res.SourceFilename != "nexus-latest.json" {
		t.Fatalf("SourceFilename = %q, want nexus-latest.json", res.SourceFilename)
	}
}

func TestFetcherErrorHandling(t *testing.T) {
	t.Run("missing ref returns error", func(t *testing.T) {
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer apiSrv.Close()

		f := &openapi.Fetcher{HTTPClient: apiSrv.Client(), APIBaseURL: apiSrv.URL, RawBaseURL: apiSrv.URL}
		_, err := f.Fetch(context.Background(), openapi.FetchOptions{
			Repository: "oxidecomputer/omicron",
			Revision:   "nonexistent-ref",
			SpecDir:    "openapi/nexus",
			LatestFile: "nexus-latest.json",
		})
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("expected not found error, got %v", err)
		}
	})

	t.Run("rate-limited github api falls back to raw fetch", func(t *testing.T) {
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("rate limit exceeded"))
		}))
		defer apiSrv.Close()

		rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/oxidecomputer/omicron/dff1ebc/openapi/nexus/nexus-latest.json":
				_, _ = w.Write([]byte("nexus-2026121001.0.0-4fb59d.json"))
			case "/oxidecomputer/omicron/dff1ebc/openapi/nexus/nexus-2026121001.0.0-4fb59d.json":
				_, _ = w.Write([]byte(sampleSpec))
			default:
				http.NotFound(w, r)
			}
		}))
		defer rawSrv.Close()

		f := &openapi.Fetcher{HTTPClient: rawSrv.Client(), APIBaseURL: apiSrv.URL, RawBaseURL: rawSrv.URL}
		res, err := f.Fetch(context.Background(), openapi.FetchOptions{
			Repository: "oxidecomputer/omicron",
			Revision:   "dff1ebc",
			SpecDir:    "openapi/nexus",
			LatestFile: "nexus-latest.json",
		})
		if err != nil {
			t.Fatalf("Fetch fallback failed: %v", err)
		}
		if res.ResolvedRevision != "dff1ebc" || res.ResolvedFromAPI {
			t.Fatalf("resolved = (%q, %v), want (dff1ebc, false)", res.ResolvedRevision, res.ResolvedFromAPI)
		}
	})

	t.Run("rejects path traversal symlink target", func(t *testing.T) {
		const sha = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("../../secrets.json"))
		}))
		defer rawSrv.Close()

		f := &openapi.Fetcher{HTTPClient: rawSrv.Client(), RawBaseURL: rawSrv.URL}
		_, err := f.Fetch(context.Background(), openapi.FetchOptions{
			Repository: "oxidecomputer/omicron",
			Revision:   sha,
			SpecDir:    "openapi/nexus",
			LatestFile: "nexus-latest.json",
		})
		if err == nil || !strings.Contains(err.Error(), "escapes spec directory") {
			t.Fatalf("expected symlink escape error, got %v", err)
		}
	})

	t.Run("rejects invalid OpenAPI document", func(t *testing.T) {
		const sha = "cccccccccccccccccccccccccccccccccccccccc"
		rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "nexus-latest.json"):
				_, _ = w.Write([]byte("nexus-broken.json"))
			default:
				_, _ = w.Write([]byte(`{"openapi":"3.0.3","info":{"title":"No Version"},"paths":{}}`))
			}
		}))
		defer rawSrv.Close()

		f := &openapi.Fetcher{HTTPClient: rawSrv.Client(), RawBaseURL: rawSrv.URL}
		_, err := f.Fetch(context.Background(), openapi.FetchOptions{
			Repository: "oxidecomputer/omicron",
			Revision:   sha,
			SpecDir:    "openapi/nexus",
			LatestFile: "nexus-latest.json",
		})
		if err == nil || !strings.Contains(err.Error(), "empty info.version") {
			t.Fatalf("expected empty info.version error, got %v", err)
		}
	})
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "nested", "nexus.json")

	if err := openapi.WriteFileAtomic(dest, []byte("first"), 0o644); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := openapi.WriteFileAtomic(dest, []byte("second"), 0o644); err != nil {
		t.Fatalf("overwrite: %v", err)
	}

	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "second" {
		t.Fatalf("content = %q, want second", got)
	}
	entries, err := os.ReadDir(filepath.Dir(dest))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 file after atomic write, found %d", len(entries))
	}
}
