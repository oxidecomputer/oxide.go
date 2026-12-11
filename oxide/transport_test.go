package oxide_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/oxidecomputer/oxide.go/oxide"
	"github.com/oxidecomputer/oxide.go/oxide/types"
)

func TestStructuredAndRawAPIErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/projects/missing":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error_code":"ObjectNotFound","message":"not found: project \"missing\"","request_id":"req-abc-123"}`))
		case "/v1/ping":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream gateway timeout"))
		}
	}))
	defer srv.Close()

	c, err := oxide.NewClient(oxide.WithHost(srv.URL), oxide.WithToken("tok"))
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.Projects.View(context.Background(), "missing")
	if !oxide.IsNotFound(err) {
		t.Fatalf("expected IsNotFound, got %v", err)
	}
	apiErr, ok := errors.AsType[*oxide.APIError](err)
	if !ok {
		t.Fatalf("errors.AsType[*oxide.APIError] failed on %v", err)
	}
	if apiErr.StatusCode != 404 || apiErr.ErrorCode != "ObjectNotFound" || apiErr.RequestID != "req-abc-123" {
		t.Fatalf("unexpected APIError: %+v", apiErr)
	}

	_, err = c.System.Status.Ping(context.Background())
	apiErr, ok = oxide.AsAPIError(err)
	if !ok || apiErr.StatusCode != 502 || apiErr.Message != "upstream gateway timeout" {
		t.Fatalf("unexpected non-JSON APIError: ok=%v err=%+v", ok, apiErr)
	}
}

func TestUnexpectedStatuses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/followed" {
			t.Error("unexpected redirect follow")
			return
		}
		w.Header().Set("Location", "/followed")
		switch r.URL.Path {
		case "/login/silo/saml/ok":
			w.WriteHeader(http.StatusOK)
		case "/login/silo/saml/found":
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusSeeOther)
		}
		_, _ = w.Write([]byte("unexpected status"))
	}))
	defer srv.Close()
	hc := &http.Client{}
	c, err := oxide.NewClient(oxide.WithHost(srv.URL), oxide.WithToken("tok"), oxide.WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	check := func(err error, status int) {
		t.Helper()
		apiErr, ok := oxide.AsAPIError(err)
		if !ok || apiErr.StatusCode != status || apiErr.Header.Get("Location") != "/followed" || string(apiErr.RawBody) != "unexpected status" {
			t.Errorf("expected APIError with status %d, headers and body, got %+v", status, err)
		}
	}
	_, err = c.System.Status.Ping(t.Context())
	check(err, http.StatusSeeOther)
	check(c.Projects.Delete(t.Context(), "project"), http.StatusSeeOther)
	raw, err := c.ConsoleAuth.DeviceAuthRequest(t.Context(), oxide.DeviceAuthRequestParams{})
	defer raw.Close()
	check(err, http.StatusSeeOther)
	for idp, status := range map[types.Name]int{"ok": http.StatusOK, "found": http.StatusFound} {
		_, err = c.Login.SAML(t.Context(), "silo", idp, oxide.LoginSAMLParams{Body: strings.NewReader("SAMLResponse=x")})
		check(err, status)
	}
	if hc.CheckRedirect != nil {
		t.Error("SDK modified caller's HTTP client")
	}
}

func TestMissingRequestInputs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
	}))
	defer srv.Close()
	c, err := oxide.NewClient(oxide.WithHost(srv.URL), oxide.WithToken("tok"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Projects.Delete(t.Context(), ""); err == nil {
		t.Error("accepted empty project")
	}
	if _, err := c.Instances.SerialConsoleStreamRequest("", oxide.InstanceSerialConsoleStreamParams{}); err == nil {
		t.Error("accepted empty instance")
	}
	if _, err := c.System.Update.RepositoryUpload(t.Context(), oxide.SystemUpdateRepositoryUploadParams{FileName: "repo.zip"}); err == nil {
		t.Error("accepted missing upload body")
	}
}

func TestNonJSONEndpointsAndPathEscaping(t *testing.T) {
	bundleID := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	clientID := uuid.MustParse("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/device/auth":
			if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
				t.Errorf("device auth content-type = %q", ct)
			}
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), "client_id="+clientID.String()) || !strings.Contains(string(body), "ttl_seconds=3600") {
				t.Errorf("unexpected form body: %s", body)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"device_code":"dev-1","user_code":"ABCD-EFGH"}`))

		case r.Method == http.MethodPut && r.URL.Path == "/v1/system/update/repositories":
			if r.URL.Query().Get("file_name") != "repo.zip" {
				t.Errorf("file_name = %q", r.URL.Query().Get("file_name"))
			}
			if ct := r.Header.Get("Content-Type"); ct != "application/octet-stream" {
				t.Errorf("upload content-type = %q", ct)
			}
			body, _ := io.ReadAll(r.Body)
			if string(body) != "ZIPDATA" {
				t.Errorf("upload body = %q", body)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"repo":{"hash":"abc","system_version":"1.0.0","file_name":"repo.zip","time_created":"2026-01-01T00:00:00Z"},"status":"inserted"}`))

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.RawPath, "/v1/system/support-bundles/") && strings.Contains(r.URL.RawPath, "dir%2Flog.txt"):
			if r.Header.Get("Range") != "bytes=0-4" {
				t.Errorf("Range header = %q", r.Header.Get("Range"))
			}
			w.Header().Set("Content-Range", "bytes 0-4/10")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("HELLO"))

		case r.Method == http.MethodHead && r.URL.Path == "/v1/system/support-bundles/"+bundleID.String()+"/download":
			w.Header().Set("Content-Length", "12345")
			w.WriteHeader(http.StatusOK)

		case r.Method == http.MethodPost && r.URL.Path == "/login/my-silo/saml/okta":
			w.Header().Set("Location", "https://console.oxide.computer/home")
			w.WriteHeader(http.StatusSeeOther)

		default:
			t.Errorf("unexpected request: %s %s (rawPath=%q)", r.Method, r.URL.Path, r.URL.RawPath)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. Unauthenticated form-urlencoded device auth.
	unauthClient, err := oxide.NewClient(oxide.WithHost(srv.URL), oxide.WithUnauthenticated())
	if err != nil {
		t.Fatal(err)
	}
	rawResp, err := unauthClient.ConsoleAuth.DeviceAuthRequest(context.Background(), oxide.DeviceAuthRequestParams{
		Body: types.DeviceAuthRequest{
			ClientID:   clientID,
			TTLSeconds: new(uint32(3600)),
		},
	})
	if err != nil {
		t.Fatalf("DeviceAuthRequest: %v", err)
	}
	var deviceGrant map[string]string
	if err := rawResp.DecodeJSON(&deviceGrant); err != nil {
		t.Fatalf("DecodeJSON: %v", err)
	}
	if deviceGrant["user_code"] != "ABCD-EFGH" {
		t.Fatalf("deviceGrant = %v", deviceGrant)
	}

	c, err := oxide.NewClient(oxide.WithHost(srv.URL), oxide.WithToken("secret-tok"))
	if err != nil {
		t.Fatal(err)
	}

	// 2. Binary octet-stream upload returning typed JSON.
	uploadRes, err := c.System.Update.RepositoryUpload(context.Background(), oxide.SystemUpdateRepositoryUploadParams{
		FileName: "repo.zip",
		Body:     bytes.NewBufferString("ZIPDATA"),
	})
	if err != nil {
		t.Fatalf("RepositoryUpload: %v", err)
	}
	if uploadRes.Status != types.TUFRepoUploadStatusInserted {
		t.Fatalf("upload status = %q", uploadRes.Status)
	}

	// 3. Support bundle file download with Range header AND slash in path param (verifies no double-escaping!).
	dlResp, err := c.System.SupportBundles.DownloadFile(
		context.Background(),
		bundleID,
		"dir/log.txt",
		oxide.SupportBundleDownloadFileParams{Range: new("bytes=0-4")},
	)
	if err != nil {
		t.Fatalf("DownloadFile: %v", err)
	}
	data, err := dlResp.Bytes()
	if err != nil {
		t.Fatalf("Read download bytes: %v", err)
	}
	if dlResp.StatusCode != http.StatusPartialContent || string(data) != "HELLO" {
		t.Fatalf("download status=%d data=%q", dlResp.StatusCode, data)
	}

	// 4. Support bundle HEAD request.
	headResp, err := c.System.SupportBundles.Head(context.Background(), bundleID, oxide.SupportBundleHeadParams{})
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	_ = headResp.Close()
	if headResp.Header.Get("Content-Length") != "12345" {
		t.Fatalf("Content-Length = %q", headResp.Header.Get("Content-Length"))
	}

	// 5. SAML login 303 redirect (must NOT follow redirect) with URL-ordered positional path args.
	redir, err := c.Login.SAML(
		context.Background(),
		"my-silo",
		"okta",
		oxide.LoginSAMLParams{Body: strings.NewReader("SAMLResponse=xyz")},
	)
	if err != nil {
		t.Fatalf("Login.SAML: %v", err)
	}
	if redir.StatusCode != http.StatusSeeOther || redir.Location != "https://console.oxide.computer/home" {
		t.Fatalf("unexpected redirect: %+v", redir)
	}

	// 6. WebSocket generic hook (Go 1.27 generic method!) and request builder.
	httpsClient, err := oxide.NewClient(oxide.WithHost("https://rack.oxide.computer"), oxide.WithToken("ws-tok"))
	if err != nil {
		t.Fatal(err)
	}
	type fakeConn struct {
		url        string
		auth       string
		apiVersion string
	}
	conn, err := httpsClient.Instances.SerialConsoleStream(
		context.Background(),
		"web-1",
		oxide.InstanceSerialConsoleStreamParams{
			Project:    new(types.NameOrID("prod")),
			MostRecent: new(uint64(1024)),
		},
		func(_ context.Context, req oxide.WebSocketRequest) (*fakeConn, error) {
			return &fakeConn{
				url:        req.URL,
				auth:       req.Header.Get("Authorization"),
				apiVersion: req.Header.Get("API-Version"),
			}, nil
		},
	)
	if err != nil {
		t.Fatalf("SerialConsoleStream: %v", err)
	}
	wantWSURL := "wss://rack.oxide.computer/v1/instances/web-1/serial-console/stream?most_recent=1024&project=prod"
	if conn.url != wantWSURL {
		t.Fatalf("ws url = %q, want %q", conn.url, wantWSURL)
	}
	if conn.auth != "Bearer ws-tok" {
		t.Fatalf("ws auth = %q, want Bearer ws-tok", conn.auth)
	}
	if conn.apiVersion != oxide.APIVersion {
		t.Fatalf("ws API-Version = %q, want %q", conn.apiVersion, oxide.APIVersion)
	}
}

func TestAPIVersionHeader(t *testing.T) {
	if oxide.APIVersion == "" {
		t.Fatal("oxide.APIVersion must not be empty")
	}

	var received []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received = append(received, r.Method+" "+r.URL.Path+"="+r.Header.Get("API-Version"))
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/ping":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/projects/my-proj":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodHead && strings.HasPrefix(r.URL.Path, "/v1/system/support-bundles/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/login/"):
			w.Header().Set("Location", "https://console.oxide.computer/home")
			w.WriteHeader(http.StatusSeeOther)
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

	// JSON endpoint (doJSON)
	if _, err := c.System.Status.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	// Empty response endpoint (doEmpty) with positional path param and no Params struct.
	if err := c.Projects.Delete(context.Background(), "my-proj"); err != nil {
		t.Fatalf("Projects.Delete: %v", err)
	}
	// Raw response endpoint (doRaw)
	bundleID := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	headResp, err := c.System.SupportBundles.Head(context.Background(), bundleID, oxide.SupportBundleHeadParams{})
	if err != nil {
		t.Fatalf("SupportBundles.Head: %v", err)
	}
	_ = headResp.Close()
	// Redirect endpoint (doRedirect)
	if _, err := c.Login.SAML(
		context.Background(),
		"silo",
		"idp",
		oxide.LoginSAMLParams{Body: strings.NewReader("SAMLResponse=x")},
	); err != nil {
		t.Fatalf("Login.SAML: %v", err)
	}

	want := []string{
		"GET /v1/ping=" + oxide.APIVersion,
		"DELETE /v1/projects/my-proj=" + oxide.APIVersion,
		"HEAD /v1/system/support-bundles/" + bundleID.String() + "/download=" + oxide.APIVersion,
		"POST /login/silo/saml/idp=" + oxide.APIVersion,
	}
	if !slices.Equal(received, want) {
		t.Fatalf("API-Version headers:\n got: %v\nwant: %v", received, want)
	}

	// WebSocket request builder
	wsReq, err := c.Instances.SerialConsoleStreamRequest("web-1", oxide.InstanceSerialConsoleStreamParams{})
	if err != nil {
		t.Fatalf("SerialConsoleStreamRequest: %v", err)
	}
	if got := wsReq.Header.Get("API-Version"); got != oxide.APIVersion {
		t.Fatalf("WebSocketRequest API-Version = %q, want %q", got, oxide.APIVersion)
	}
}
