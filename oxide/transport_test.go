package oxide_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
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

	_, err = c.Projects.View(context.Background(), oxide.ProjectViewParams{Project: "missing"})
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
	check(c.Projects.Delete(t.Context(), oxide.ProjectDeleteParams{Project: "project"}), http.StatusSeeOther)
	raw, err := c.ConsoleAuth.DeviceAuthRequest(t.Context(), oxide.DeviceAuthRequestParams{Body: &types.DeviceAuthRequest{}})
	defer raw.Close()
	check(err, http.StatusSeeOther)
	for idp, status := range map[types.Name]int{"ok": http.StatusOK, "found": http.StatusFound} {
		_, err = c.Login.SAML(t.Context(), oxide.LoginSAMLParams{SiloName: "silo", ProviderName: idp, Body: strings.NewReader("SAMLResponse=x")})
		check(err, status)
	}
	if hc.CheckRedirect != nil {
		t.Error("SDK modified caller's HTTP client")
	}
}

func TestBaseURLParsing(t *testing.T) {
	for _, host := range []string{"ftp://rack.example", "https:///api", "https://rack.example/%zz", "https://user:secret@rack.example", "user:secret@rack.example"} {
		_, err := oxide.NewClient(oxide.WithHost(host), oxide.WithToken("tok"))
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("expected a credential-free error for %q, got %v", host, err)
		}
	}
	c, err := oxide.NewClient(oxide.WithHost("[::1]:8443/api"), oxide.WithToken("tok"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := c.Instances.SerialConsoleStreamRequest(oxide.InstanceSerialConsoleStreamParams{Instance: "edge"})
	if err != nil || ws.URL != "wss://[::1]:8443/api/v1/instances/edge/serial-console/stream" {
		t.Fatalf("WebSocket URL = %q, %v", ws.URL, err)
	}
}

func TestSharedClientURLs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/a%2Fb/api/v1/projects?page_token=a%2Bb+%26%3F%23%25" {
			t.Errorf("unexpected URI: %s", r.RequestURI)
		}
		io.WriteString(w, `{"items":[]}`)
	}))
	t.Cleanup(srv.Close)
	c, err := oxide.NewClient(oxide.WithHost(srv.URL+"/a%2Fb//api/"), oxide.WithToken("tok"))
	if err != nil {
		t.Fatal(err)
	}
	t.Run("WebSocket", func(t *testing.T) {
		t.Parallel()
		ws, err := c.Instances.SerialConsoleStreamRequest(oxide.InstanceSerialConsoleStreamParams{Instance: "edge", Project: "demo"})
		want := "ws" + strings.TrimPrefix(srv.URL, "http") + "/a%2Fb/api/v1/instances/edge/serial-console/stream?project=demo"
		if err != nil || ws.URL != want {
			t.Errorf("WebSocket URL = %q, %v; want %q", ws.URL, err, want)
		}
	})
	t.Run("HTTP", func(t *testing.T) {
		t.Parallel()
		if _, err := c.Projects.List(t.Context(), oxide.ProjectListParams{PageToken: "a+b &?#%"}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestResponseContractAndBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/prefix/v1/projects/a-b" {
			t.Errorf("unexpected URI: %s", r.RequestURI)
		}
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNoContent)
		} else {
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	for _, suffix := range []string{"?debug=1", "#fragment", "?", "#"} {
		if _, err := oxide.NewClient(oxide.WithHost(srv.URL+suffix), oxide.WithToken("tok")); err == nil {
			t.Errorf("accepted URL with %q", suffix)
		}
	}
	c, err := oxide.NewClient(oxide.WithHost(srv.URL+"/prefix/"), oxide.WithToken("tok"))
	if err != nil {
		t.Fatal(err)
	}
	project, err := c.Projects.View(t.Context(), oxide.ProjectViewParams{Project: "a-b"})
	if apiErr, ok := oxide.AsAPIError(err); project != nil || !ok || apiErr.StatusCode != 204 {
		t.Errorf("View returned %v, %v; want 204 error", project, err)
	}
	if apiErr, ok := oxide.AsAPIError(c.Projects.Delete(t.Context(), oxide.ProjectDeleteParams{Project: "a-b"})); !ok || apiErr.StatusCode != 200 {
		t.Errorf("Delete returned %v; want 200 error", apiErr)
	}
	ws, err := c.Instances.SerialConsoleStreamRequest(oxide.InstanceSerialConsoleStreamParams{Instance: "a-b"})
	if err != nil || ws.URL != "ws"+strings.TrimPrefix(srv.URL, "http")+"/prefix/v1/instances/a-b/serial-console/stream" {
		t.Errorf("WebSocket URL = %q, %v", ws.URL, err)
	}
}

func TestSupportBundleFileSegments(t *testing.T) {
	id := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	files := map[string]string{
		".hidden":       ".hidden",
		"...":           "...",
		"dir/file..txt": "dir%2Ffile..txt",
		"a%2Fb ?#":      "a%252Fb%20%3F%23",
	}
	for file, escaped := range files {
		t.Run(file, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				want := "/prefix/v1/system/support-bundles/" + id.String() + "/download/" + escaped
				if r.RequestURI != want {
					t.Errorf("URI = %q, want %q", r.RequestURI, want)
				}
			}))
			defer srv.Close()
			c, err := oxide.NewClient(oxide.WithHost(srv.URL+"/prefix"), oxide.WithToken("tok"))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := c.System.SupportBundles.DownloadFile(t.Context(), oxide.SupportBundleDownloadFileParams{BundleID: id, File: file})
			if err != nil {
				t.Fatal(err)
			}
			resp.Close()
		})
	}
}

func TestInvalidRequestInputs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
	}))
	defer srv.Close()
	c, err := oxide.NewClient(oxide.WithHost(srv.URL), oxide.WithToken("tok"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{".", "..", "../../..", "../file.txt", "dir/./log", "dir/../log", "dir/.."} {
		_, err := c.System.SupportBundles.DownloadFile(t.Context(), oxide.SupportBundleDownloadFileParams{File: file})
		if err == nil || !strings.Contains(err.Error(), "request path") {
			t.Errorf("DownloadFile(%q): %v", file, err)
		}
	}
	if err := c.Projects.Delete(t.Context(), oxide.ProjectDeleteParams{}); err == nil {
		t.Error("accepted empty project")
	}
	if _, err := c.Instances.SerialConsoleStreamRequest(oxide.InstanceSerialConsoleStreamParams{}); err == nil {
		t.Error("accepted empty instance")
	}
	if _, err := c.System.Update.RepositoryUpload(t.Context(), oxide.SystemUpdateRepositoryUploadParams{FileName: "repo.zip"}); err == nil {
		t.Error("accepted missing upload body")
	}
	if _, err := c.FloatingIPs.Update(t.Context(), oxide.FloatingIPUpdateParams{FloatingIP: "a/b", Body: &types.FloatingIPUpdate{}}); err == nil {
		t.Error("accepted malformed path name")
	}
	if _, err := c.FloatingIPs.Update(t.Context(), oxide.FloatingIPUpdateParams{FloatingIP: "edge"}); err == nil || !strings.Contains(err.Error(), "Body is required") {
		t.Errorf("missing JSON body: %v", err)
	}
	if _, err := c.ConsoleAuth.DeviceAccessToken(t.Context(), oxide.DeviceAccessTokenParams{}); err == nil || !strings.Contains(err.Error(), "Body is required") {
		t.Errorf("missing form body: %v", err)
	}
	if _, err := c.FloatingIPs.List(t.Context(), oxide.FloatingIPListParams{Limit: new(uint32(0))}); err == nil {
		t.Error("accepted zero limit")
	}
	p := oxide.FloatingIPCreateParams{Project: "demo", Body: &types.FloatingIPCreate{Name: "edge", AddressAllocator: new(types.NewAddressAllocator(types.AddressAllocatorExplicit{}))}}
	want := p.Validate()
	if want == nil || !strings.Contains(want.Error(), "Body: AddressAllocator: IP") {
		t.Fatalf("missing nested field path: %v", want)
	}
	if _, err := c.FloatingIPs.Create(t.Context(), p); err == nil || err.Error() != want.Error() {
		t.Errorf("Create returned %v, want %v", err, want)
	}
}

func TestFloatingIPUpdatePresence(t *testing.T) {
	for _, tc := range []struct {
		project     types.NameOrID
		description *string
		query, body string
	}{
		{"", nil, "", `{}`},
		{"demo", new(""), "project=demo", `{"description":""}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != tc.body || r.URL.RawQuery != tc.query {
				t.Errorf("got query %q body %s (%v), want %q %s", r.URL.RawQuery, b, err, tc.query, tc.body)
			}
			io.WriteString(w, `{}`)
		}))
		defer srv.Close()
		c, err := oxide.NewClient(oxide.WithHost(srv.URL), oxide.WithToken("tok"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.FloatingIPs.Update(t.Context(), oxide.FloatingIPUpdateParams{FloatingIP: "edge", Project: tc.project, Body: &types.FloatingIPUpdate{Description: tc.description}})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRequestConstraints(t *testing.T) {
	const id = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	addr := netip.MustParseAddr("192.0.2.7")
	ports := make([]types.L4PortRange, 257)
	for i := range ports {
		ports[i] = "80"
	}
	for _, tc := range []struct {
		name  string
		err   error
		valid bool
	}{
		{"optional fields omitted", oxide.FloatingIPUpdateParams{FloatingIP: id, Body: &types.FloatingIPUpdate{}}.Validate(), true},
		{"invalid optional project", oxide.FloatingIPUpdateParams{FloatingIP: "edge", Project: "bad!", Body: &types.FloatingIPUpdate{}}.Validate(), false},
		{"UUID forbidden as name", types.Name(id).Validate(), false},
		{"name at limit", types.Name(strings.Repeat("a", 63)).Validate(), true},
		{"name too long", types.Name(strings.Repeat("a", 64)).Validate(), false},
		{"minimum limit", oxide.FloatingIPListParams{Limit: new(uint32(1))}.Validate(), true},
		{"unknown enum", oxide.FloatingIPListParams{SortBy: "future"}.Validate(), false},
		{"unknown variant", types.NewAddressAllocator(types.AddressAllocatorUnrecognized{}).Validate(), false},
		{"empty union", types.AddressAllocator{}.Validate(), false},
		{"explicit IP", types.NewAddressAllocator(types.AddressAllocatorExplicit{IP: addr}).Validate(), true},
		{"wrong address family", types.IPv6Range{First: addr, Last: addr}.Validate(), false},
		{"duplicate elements", types.RackMembershipAddSledsRequest{SledIDs: []types.BaseboardID{{}, {}}}.Validate(), false},
		{"maximum items", types.VPCFirewallRuleFilter{Ports: ports[:256]}.Validate(), true},
		{"too many items", types.VPCFirewallRuleFilter{Ports: ports}.Validate(), false},
		{"single letter label", types.Hostname("a.b-c").Validate(), true},
		{"trailing label dash", types.Hostname("a-.b").Validate(), false},
		{"relative URI", types.WebhookReceiverUpdate{Endpoint: new("/path")}.Validate(), false},
		{"Unicode length", types.Password(strings.Repeat("é", 512)).Validate(), true},
	} {
		if (tc.err == nil) != tc.valid {
			t.Errorf("%s: got %v, want valid=%t", tc.name, tc.err, tc.valid)
		}
	}
	if err := types.Password(strings.Repeat("é", 513)).Validate(); err == nil || strings.Contains(err.Error(), "é") {
		t.Error("expected a length error without password contents")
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
		Body: &types.DeviceAuthRequest{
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
		oxide.SupportBundleDownloadFileParams{BundleID: bundleID, File: "dir/log.txt", Range: "bytes=0-4"},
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
	headResp, err := c.System.SupportBundles.Head(context.Background(), oxide.SupportBundleHeadParams{BundleID: bundleID})
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	_ = headResp.Close()
	if headResp.Header.Get("Content-Length") != "12345" {
		t.Fatalf("Content-Length = %q", headResp.Header.Get("Content-Length"))
	}

	// 5. SAML login 303 redirect with two path fields.
	redir, err := c.Login.SAML(
		context.Background(),
		oxide.LoginSAMLParams{SiloName: "my-silo", ProviderName: "okta", Body: strings.NewReader("SAMLResponse=xyz")},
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
		oxide.InstanceSerialConsoleStreamParams{
			Instance:   "web-1",
			Project:    "prod",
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
	// Empty response endpoint (doEmpty) with only a path field.
	if err := c.Projects.Delete(context.Background(), oxide.ProjectDeleteParams{Project: "my-proj"}); err != nil {
		t.Fatalf("Projects.Delete: %v", err)
	}
	// Raw response endpoint (doRaw)
	bundleID := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	headResp, err := c.System.SupportBundles.Head(context.Background(), oxide.SupportBundleHeadParams{BundleID: bundleID})
	if err != nil {
		t.Fatalf("SupportBundles.Head: %v", err)
	}
	_ = headResp.Close()
	// Redirect endpoint (doRedirect)
	if _, err := c.Login.SAML(
		context.Background(),
		oxide.LoginSAMLParams{SiloName: "silo", ProviderName: "idp", Body: strings.NewReader("SAMLResponse=x")},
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
	wsReq, err := c.Instances.SerialConsoleStreamRequest(oxide.InstanceSerialConsoleStreamParams{Instance: "web-1"})
	if err != nil {
		t.Fatalf("SerialConsoleStreamRequest: %v", err)
	}
	if got := wsReq.Header.Get("API-Version"); got != oxide.APIVersion {
		t.Fatalf("WebSocketRequest API-Version = %q, want %q", got, oxide.APIVersion)
	}
}
