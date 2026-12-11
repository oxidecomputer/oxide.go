package oxide_test

import (
	"bytes"
	"context"
	jsonv1 "encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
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

func TestPointerNullOmitZeroAndByteArraySemantics(t *testing.T) {
	// 1. Required + nullable fields on InstanceUpdate must marshal nil as null (not omitted).
	// Optional slice MulticastGroups: nil omits, empty slice sends [].
	upd := types.InstanceUpdate{
		Ncpus:              4,
		Memory:             4096,
		BootDisk:           nil, // required + nullable -> null
		AutoRestartPolicy:  nil, // required + nullable -> null
		CPUPlatform:        nil, // required + nullable -> null
		EnableJumboFrames:  false,
		StopTimeoutSeconds: 30,
		MulticastGroups:    nil, // optional -> omitted
	}
	raw, err := jsonv2.Marshal(upd)
	if err != nil {
		t.Fatalf("marshal InstanceUpdate: %v", err)
	}
	var m map[string]any
	if err := jsonv2.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"boot_disk", "auto_restart_policy", "cpu_platform"} {
		v, exists := m[k]
		if !exists || v != nil {
			t.Fatalf("expected key %q = null, got exists=%v val=%v (json=%s)", k, exists, v, raw)
		}
	}
	if _, exists := m["multicast_groups"]; exists {
		t.Fatalf("expected multicast_groups omitted when nil, got %s", raw)
	}

	// Empty non-nil slice must be emitted as [] to clear multicast groups.
	upd.MulticastGroups = []types.MulticastGroupJoinSpec{}
	raw, err = jsonv2.Marshal(upd)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"multicast_groups":[]`) {
		t.Fatalf("expected empty multicast_groups array, got %s", raw)
	}

	// 2. Optional bool with non-zero server default: nil omits, new(false) sends false.
	ic := types.InstanceCreate{
		Name:        "vm1",
		Description: "test",
		Hostname:    "vm1",
		Ncpus:       2,
		Memory:      1024,
		Start:       new(false),
		UserData:    []byte("hello cloud-init"),
	}
	raw, err = jsonv2.Marshal(ic)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"start":false`) {
		t.Fatalf("expected start:false, got %s", raw)
	}
	if !strings.Contains(string(raw), `"user_data":"aGVsbG8gY2xvdWQtaW5pdA=="`) {
		t.Fatalf("expected base64 user_data, got %s", raw)
	}

	// 3. []uint8 JSON array (format:array) vs base64: InstanceSerialConsoleData.Data must be a number array!
	serialJSON := `{"data":[72,101,108,108,111],"last_byte_offset":5}`
	var serial types.InstanceSerialConsoleData
	if err := jsonv2.Unmarshal([]byte(serialJSON), &serial); err != nil {
		t.Fatalf("unmarshal InstanceSerialConsoleData: %v", err)
	}
	if string(serial.Data) != "Hello" || serial.LastByteOffset != 5 {
		t.Fatalf("unexpected serial data: %+v", serial)
	}
	reEncoded, err := jsonv2.Marshal(serial)
	if err != nil {
		t.Fatalf("marshal InstanceSerialConsoleData: %v", err)
	}
	if !strings.Contains(string(reEncoded), `[72,101,108,108,111]`) {
		t.Fatalf("expected JSON byte array [72,101,108,108,111], got %s", reEncoded)
	}
}

func TestTaggedAdjacentExternalUntaggedUnionsAndV1V2Interop(t *testing.T) {
	// 1. Internally tagged unit + struct + Unrecognized fallback (DiskBackend).
	orig := types.NewDiskBackend(types.DiskBackendDistributed{
		DiskSource: types.NewDiskSource(types.DiskSourceBlank{
			BlockSize: types.BlockSize4096,
		}),
	})
	// Test both encoding/json/v2 AND encoding/json (v1)!
	for _, mode := range []string{"v2", "v1"} {
		var data []byte
		var err error
		if mode == "v2" {
			data, err = jsonv2.Marshal(orig)
		} else {
			data, err = jsonv1.Marshal(orig)
		}
		if err != nil {
			t.Fatalf("[%s] marshal DiskBackend: %v", mode, err)
		}
		if !strings.Contains(string(data), `"type":"distributed"`) || !strings.Contains(string(data), `"block_size":4096`) {
			t.Fatalf("[%s] unexpected DiskBackend JSON: %s", mode, data)
		}

		var decoded types.DiskBackend
		if mode == "v2" {
			err = jsonv2.Unmarshal(data, &decoded)
		} else {
			err = jsonv1.Unmarshal(data, &decoded)
		}
		if err != nil {
			t.Fatalf("[%s] unmarshal DiskBackend: %v", mode, err)
		}
		dist, ok := decoded.Value().(types.DiskBackendDistributed)
		if !ok {
			t.Fatalf("[%s] expected DiskBackendDistributed, got %T", mode, decoded.Value())
		}
		blank, ok := dist.DiskSource.Value().(types.DiskSourceBlank)
		if !ok || blank.BlockSize != types.BlockSize4096 {
			t.Fatalf("[%s] unexpected nested DiskSource: %#v", mode, dist.DiskSource.Value())
		}
	}

	// Unknown variant forward compatibility + lossless round-trip!
	futureJSON := `{"type":"nvme_over_fabrics","target":"nqn.2026.oxide"}`
	var futureBackend types.DiskBackend
	if err := jsonv2.Unmarshal([]byte(futureJSON), &futureBackend); err != nil {
		t.Fatalf("unmarshal future variant: %v", err)
	}
	unrec, ok := futureBackend.Value().(types.DiskBackendUnrecognized)
	if !ok || unrec.Discriminator != "nvme_over_fabrics" {
		t.Fatalf("expected DiskBackendUnrecognized, got %#v", futureBackend.Value())
	}
	roundTrip, err := jsonv2.Marshal(futureBackend)
	if err != nil {
		t.Fatalf("marshal unrecognized: %v", err)
	}
	if string(roundTrip) != futureJSON {
		t.Fatalf("unrecognized round-trip = %s, want %s", roundTrip, futureJSON)
	}

	// 2. Adjacently tagged nullable value (VPCFirewallRuleProtocol: icmp with null vs filter).
	icmpAll := types.NewVPCFirewallRuleProtocol(types.VPCFirewallRuleProtocolICMP{Value: nil})
	data, err := jsonv2.Marshal(icmpAll)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"type":"icmp","value":null}` {
		t.Fatalf("icmp null JSON = %s", data)
	}
	var decodedProto types.VPCFirewallRuleProtocol
	if err := jsonv2.Unmarshal(data, &decodedProto); err != nil {
		t.Fatal(err)
	}
	if v, ok := decodedProto.Value().(types.VPCFirewallRuleProtocolICMP); !ok || v.Value != nil {
		t.Fatalf("unexpected decoded icmp: %#v", decodedProto.Value())
	}

	// 3. Adjacently tagged inline object (PrivateIPConfig DualStack).
	dualJSON := `{"type":"dual_stack","value":{"v4":{"ip":"10.0.0.5","transit_ips":["10.1.0.0/24"]},"v6":{"ip":"fd00::5","transit_ips":[]}}}`
	var pip types.PrivateIPConfig
	if err := jsonv2.Unmarshal([]byte(dualJSON), &pip); err != nil {
		t.Fatalf("unmarshal PrivateIPConfig: %v", err)
	}
	ds, ok := pip.Value().(types.PrivateIPConfigDualStack)
	if !ok || ds.V4.IP != netip.MustParseAddr("10.0.0.5") || ds.V6.IP != netip.MustParseAddr("fd00::5") {
		t.Fatalf("unexpected PrivateIPConfigDualStack: %#v", pip.Value())
	}
	if len(ds.V4.TransitIPs) != 1 || ds.V4.TransitIPs[0] != netip.MustParsePrefix("10.1.0.0/24") {
		t.Fatalf("unexpected transit_ips: %#v", ds.V4.TransitIPs)
	}

	// 4. Externally tagged union with uint8 array (NetworkAddress.IEEE802).
	mac := types.NewNetworkAddress(types.NetworkAddressIEEE802{Value: types.ByteArray{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}})
	data, err = jsonv2.Marshal(mac)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"i_e_e_e802":[170,187,204,221,238,255]}` {
		t.Fatalf("NetworkAddress JSON = %s", data)
	}
	var decodedMAC types.NetworkAddress
	if err := jsonv2.Unmarshal(data, &decodedMAC); err != nil {
		t.Fatal(err)
	}
	if v, ok := decodedMAC.Value().(types.NetworkAddressIEEE802); !ok || !slices.Equal(v.Value, types.ByteArray{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}) {
		t.Fatalf("unexpected decoded NetworkAddress: %#v", decodedMAC.Value())
	}

	// 5. Untagged union (IPRange): IPv6 must NOT mis-decode as IPv4Range!
	v6JSON := `{"first":"2001:db8::1","last":"2001:db8::ff"}`
	var ipr types.IPRange
	if err := jsonv2.Unmarshal([]byte(v6JSON), &ipr); err != nil {
		t.Fatalf("unmarshal IPRange v6: %v", err)
	}
	v6, ok := ipr.Value().(types.IPRangeV6)
	if !ok || v6.Value.First != netip.MustParseAddr("2001:db8::1") {
		t.Fatalf("expected IPRangeV6, got %#v", ipr.Value())
	}
	v4JSON := `{"first":"192.0.2.1","last":"192.0.2.10"}`
	if err := jsonv2.Unmarshal([]byte(v4JSON), &ipr); err != nil {
		t.Fatalf("unmarshal IPRange v4: %v", err)
	}
	if _, ok := ipr.Value().(types.IPRangeV4); !ok {
		t.Fatalf("expected IPRangeV4, got %#v", ipr.Value())
	}

	// 6. Real domain "unknown" variant vs unrecognized fallback (AuditLogEntryResult).
	var auditRes types.AuditLogEntryResult
	if err := jsonv2.Unmarshal([]byte(`{"kind":"unknown"}`), &auditRes); err != nil {
		t.Fatal(err)
	}
	if _, ok := auditRes.Value().(types.AuditLogEntryResultUnknown); !ok {
		t.Fatalf("expected AuditLogEntryResultUnknown, got %T", auditRes.Value())
	}
	if err := jsonv2.Unmarshal([]byte(`{"kind":"future_status"}`), &auditRes); err != nil {
		t.Fatal(err)
	}
	if _, ok := auditRes.Value().(types.AuditLogEntryResultUnrecognized); !ok {
		t.Fatalf("expected AuditLogEntryResultUnrecognized, got %T", auditRes.Value())
	}
}

func TestPaginationIteratorAndEarlyBreak(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("page_token") {
		case "":
			_, _ = w.Write([]byte(`{"items":[{"id":"00000000-0000-0000-0000-000000000001","name":"p1","description":"d1","time_created":"2026-01-01T00:00:00Z","time_modified":"2026-01-01T00:00:00Z"},{"id":"00000000-0000-0000-0000-000000000002","name":"p2","description":"d2","time_created":"2026-01-01T00:00:00Z","time_modified":"2026-01-01T00:00:00Z"}],"next_page":"tok-2"}`))
		case "tok-2":
			_, _ = w.Write([]byte(`{"items":[{"id":"00000000-0000-0000-0000-000000000003","name":"p3","description":"d3","time_created":"2026-01-01T00:00:00Z","time_modified":"2026-01-01T00:00:00Z"}],"next_page":null}`))
		default:
			t.Fatalf("unexpected page_token %q", r.URL.Query().Get("page_token"))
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
	expungeResp, err := c.System.Hardware.SledExpunge(context.Background(), sledID, oxide.SledExpungeParams{
		Body: types.SledExpungeParams{Serial: "BRM42220001"},
	})
	if err != nil {
		t.Fatalf("SledExpunge: %v", err)
	}
	if gotSerial != "BRM42220001" || expungeResp.Outcome != types.SledExpungeResponseOutcomeCreated {
		t.Fatalf("unexpected expunge response: serial=%q resp=%+v", gotSerial, expungeResp)
	}

	// Paginated iterator with positional path param.
	for _, err := range c.Affinity.AntiAffinityGroupMemberListAll(
		context.Background(),
		"web-ha",
		oxide.AntiAffinityGroupMemberListParams{Project: new(types.NameOrID("prod"))},
	) {
		if err != nil {
			t.Fatalf("AntiAffinityGroupMemberListAll: %v", err)
		}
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
