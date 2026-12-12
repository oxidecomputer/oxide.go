package oxide_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/oxidecomputer/oxide.go/oxide"
	"github.com/oxidecomputer/oxide.go/oxide/types"
)

func TestPaginationIteratorAndEarlyBreak(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("page_token") {
		case "":
			if r.URL.Query().Has("page_token") {
				t.Error("sent an empty page token")
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"00000000-0000-0000-0000-000000000001","name":"p1","description":"d1","time_created":"2026-01-01T00:00:00Z","time_modified":"2026-01-01T00:00:00Z"},{"id":"00000000-0000-0000-0000-000000000002","name":"p2","description":"d2","time_created":"2026-01-01T00:00:00Z","time_modified":"2026-01-01T00:00:00Z"}],"next_page":"tok-2"}`))
		case "tok-2":
			_, _ = w.Write([]byte(`{"items":[{"id":"00000000-0000-0000-0000-000000000003","name":"p3","description":"d3","time_created":"2026-01-01T00:00:00Z","time_modified":"2026-01-01T00:00:00Z"}],"next_page":null}`))
		default:
			t.Errorf("unexpected page_token %q", r.URL.Query().Get("page_token"))
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	c, err := oxide.NewClient(oxide.WithHost(srv.URL), oxide.WithToken("tok"))
	if err != nil {
		t.Fatal(err)
	}

	// Full iteration over both pages.
	var names []types.Name
	for proj, err := range c.Projects.ListAll(context.Background(), oxide.ProjectListParams{Limit: new(uint32(2))}) {
		if err != nil {
			t.Fatalf("ListAll error: %v", err)
		}
		names = append(names, proj.Name)
	}
	if !slices.Equal(names, []types.Name{"p1", "p2", "p3"}) {
		t.Fatalf("names = %v, want [p1 p2 p3]", names)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}

	// Early break on first item must NOT fetch page 2.
	calls = 0
	for proj, err := range c.Projects.ListAll(context.Background(), oxide.ProjectListParams{}) {
		if err != nil {
			t.Fatal(err)
		}
		if proj.Name == "p1" {
			break
		}
	}
	if calls != 1 {
		t.Fatalf("early break calls = %d, want 1", calls)
	}
}

func TestPaginationRepeatedTokens(t *testing.T) {
	for _, tokens := range [][]string{{"start"}, {"start", "second"}} {
		t.Run(strings.Join(tokens, "-"), func(t *testing.T) {
			var requests []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.URL.Query().Get("page_token"))
				if len(requests) > len(tokens) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				fmt.Fprintf(w, `{"items":[],"next_page":%q}`, tokens[len(requests)%len(tokens)])
			}))
			defer srv.Close()
			c, err := oxide.NewClient(oxide.WithHost(srv.URL), oxide.WithToken("tok"))
			if err != nil {
				t.Fatal(err)
			}
			errors := 0
			for _, err := range c.Projects.ListAll(t.Context(), oxide.ProjectListParams{PageToken: "start"}) {
				if err == nil || !strings.Contains(err.Error(), "repeated page token") {
					t.Fatalf("expected pagination error, got %v", err)
				}
				errors++
			}
			if errors != 1 || !slices.Equal(requests, tokens) {
				t.Fatalf("got %d errors and requests %v, want one error and %v", errors, requests, tokens)
			}
		})
	}
}
