package oxide_test

import (
	"context"
	jsonv2 "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/oxidecomputer/oxide.go/oxide"
	"github.com/oxidecomputer/oxide.go/oxide/types"
)

func TestNewClientAuthResolution(t *testing.T) {
	t.Run("explicit host and token", func(t *testing.T) {
		t.Setenv(oxide.EnvHost, "")
		t.Setenv(oxide.EnvToken, "")
		t.Setenv(oxide.EnvProfile, "")

		c, err := oxide.NewClient(
			oxide.WithHost("https://rack.example.com"),
			oxide.WithToken("oxide-token-123"),
		)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		if c.Instances == nil || c.System == nil || c.System.Networking == nil || c.Experimental == nil {
			t.Fatal("expected nested service fields to be initialized")
		}
	})

	t.Run("env vars and option override", func(t *testing.T) {
		var gotAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		defer srv.Close()

		t.Setenv(oxide.EnvHost, srv.URL)
		t.Setenv(oxide.EnvToken, "env-token")
		t.Setenv(oxide.EnvProfile, "")

		c, err := oxide.NewClient(oxide.WithToken("override-token"))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		res, err := c.System.Status.Ping(context.Background())
		if err != nil {
			t.Fatalf("Ping: %v", err)
		}
		if res.Status != types.PingStatusOk {
			t.Fatalf("status = %q, want ok", res.Status)
		}
		if gotAuth != "Bearer override-token" {
			t.Fatalf("Authorization = %q, want Bearer override-token", gotAuth)
		}
	})

	t.Run("credentials.toml and config.toml default profile", func(t *testing.T) {
		var gotAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		defer srv.Close()

		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("default-profile = \"prod\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		creds := "[profile.prod]\nhost = \"" + srv.URL + "\"\ntoken = \"prod-secret\"\n\n[profile.dev]\nhost = \"https://dev.example.com\"\ntoken = \"dev-secret\"\n"
		if err := os.WriteFile(filepath.Join(dir, "credentials.toml"), []byte(creds), 0o600); err != nil {
			t.Fatal(err)
		}

		t.Setenv(oxide.EnvHost, "")
		t.Setenv(oxide.EnvToken, "")
		t.Setenv(oxide.EnvProfile, "")

		c, err := oxide.NewClient(
			oxide.WithConfigDir(dir),
			oxide.WithDefaultProfile(),
		)
		if err != nil {
			t.Fatalf("NewClient default profile: %v", err)
		}
		if _, err := c.System.Status.Ping(context.Background()); err != nil {
			t.Fatalf("Ping: %v", err)
		}
		if gotAuth != "Bearer prod-secret" {
			t.Fatalf("Authorization = %q, want Bearer prod-secret", gotAuth)
		}

		// Named profile via OXIDE_PROFILE env var.
		t.Setenv(oxide.EnvProfile, "dev")
		if _, err := oxide.NewClient(oxide.WithConfigDir(dir)); err != nil {
			t.Fatalf("NewClient OXIDE_PROFILE: %v", err)
		}
	})

	t.Run("conflicting options return errors", func(t *testing.T) {
		t.Setenv(oxide.EnvHost, "")
		t.Setenv(oxide.EnvToken, "")
		t.Setenv(oxide.EnvProfile, "")

		if _, err := oxide.NewClient(oxide.WithHost("https://x"), oxide.WithProfile("p")); err == nil {
			t.Fatal("expected error when combining host and profile")
		}
		if _, err := oxide.NewClient(oxide.WithProfile("p"), oxide.WithDefaultProfile()); err == nil {
			t.Fatal("expected error when combining profile and default profile")
		}
		if _, err := oxide.NewClient(); err == nil {
			t.Fatal("expected error when no credentials configured")
		}
	})
}

func TestCredentialPrecedence(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`default-profile = "prod"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "credentials.toml"), []byte(`
[profile.prod]
host = "prod.example:8443"
token = "prod-token"
[profile.dev]
host = "dev.example"
token = "dev-token"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(oxide.EnvHost, "env.example")
	t.Setenv(oxide.EnvToken, "env-token")
	t.Setenv(oxide.EnvProfile, "dev")
	for _, tc := range []struct {
		name       string
		opts       []oxide.ClientOption
		host, auth string
	}{
		{"environment profile wins", nil, "dev.example", "Bearer dev-token"},
		{"environment profile beats default", []oxide.ClientOption{oxide.WithDefaultProfile()}, "dev.example", "Bearer dev-token"},
		{"named profile wins", []oxide.ClientOption{oxide.WithProfile("prod")}, "prod.example:8443", "Bearer prod-token"},
		{"direct token", []oxide.ClientOption{oxide.WithToken("explicit")}, "env.example", "Bearer explicit"},
		{"direct host", []oxide.ClientOption{oxide.WithHost("direct.example")}, "direct.example", "Bearer env-token"},
		{"unauthenticated", []oxide.ClientOption{oxide.WithUnauthenticated()}, "env.example", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := oxide.NewClient(append(tc.opts, oxide.WithConfigDir(dir))...)
			if err != nil {
				t.Fatal(err)
			}
			req, err := c.Instances.SerialConsoleStreamRequest(oxide.InstanceSerialConsoleStreamParams{Instance: "vm"})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(req.URL, "wss://"+tc.host+"/") || req.Header.Get("Authorization") != tc.auth {
				t.Errorf("wrong host or credentials for %s", req.URL)
			}
		})
	}
	for name, opt := range map[string]oxide.ClientOption{"host": oxide.WithHost(""), "token": oxide.WithToken(""), "profile": oxide.WithProfile("")} {
		if _, err := oxide.NewClient(oxide.WithConfigDir(dir), opt); err == nil {
			t.Errorf("empty %s unexpectedly accepted environment credentials", name)
		}
	}
}

func TestPositionalPathParamsAndTypesPackageSplit(t *testing.T) {
	sledID := uuid.MustParse("22222222-3333-4444-5555-666666666666")
	reqID := uuid.MustParse("33333333-4444-5555-6666-777777777777")
	rackID := uuid.MustParse("44444444-5555-6666-7777-888888888888")

	var gotSerial string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/system/hardware/sleds/"+sledID.String()+"/expunge":
			var body types.SledExpungeParams
			if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
				t.Errorf("unmarshal SledExpungeParams: %v", err)
			}
			gotSerial = body.Serial
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"outcome":"created","request":{"id":"` + reqID.String() + `","sled_id":"` + sledID.String() + `","rack_id":"` + rackID.String() + `","baseboard_id":{"part_number":"913-0000019","serial_number":"BRM42220001"},"state":{"state":"done"},"time_created":"2026-12-10T00:00:00Z","time_modified":"2026-12-10T00:00:00Z"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/anti-affinity-groups/web-ha/members":
			if r.URL.Query().Get("project") != "prod" {
				t.Errorf("project = %q, want prod", r.URL.Query().Get("project"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[],"next_page":null}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := oxide.NewClient(oxide.WithHost(srv.URL), oxide.WithToken("tok"))
	if err != nil {
		t.Fatal(err)
	}

	// oxide.SledExpungeParams and types.SledExpungeParams coexist cleanly across packages.
	expungeResp, err := c.System.Hardware.SledExpunge(context.Background(), oxide.SledExpungeParams{
		SledID: sledID,
		Body:   types.SledExpungeParams{Serial: "BRM42220001"},
	})
	if err != nil {
		t.Fatalf("SledExpunge: %v", err)
	}
	if gotSerial != "BRM42220001" || expungeResp.Outcome != types.SledExpungeResponseOutcomeCreated {
		t.Fatalf("unexpected expunge response: serial=%q resp=%+v", gotSerial, expungeResp)
	}

	// Paginated iterator with a path field.
	for _, err := range c.Affinity.AntiAffinityGroupMemberListAll(
		context.Background(),
		oxide.AntiAffinityGroupMemberListParams{AntiAffinityGroup: "web-ha", Project: new(types.NameOrID("prod"))},
	) {
		if err != nil {
			t.Fatalf("AntiAffinityGroupMemberListAll: %v", err)
		}
	}
}
