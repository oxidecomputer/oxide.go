package transform_test

import (
	"path/filepath"
	"testing"

	"github.com/oxidecomputer/oxide.go/internal/config"
	"github.com/oxidecomputer/oxide.go/internal/ir"
	"github.com/oxidecomputer/oxide.go/internal/openapi"
	"github.com/oxidecomputer/oxide.go/internal/transform"
)

func TestNamerInitialismsAndRenames(t *testing.T) {
	cfg, err := config.Load("../../generator.toml")
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	namer := transform.NewNamer(cfg)

	cases := []struct {
		in   string
		want string
	}{
		{"vpcs", "VPCs"},
		{"floating-ips", "FloatingIPs"},
		{"ip-pools", "IPPools"},
		{"ipv4_net", "IPv4Net"},
		{"ipv6_range", "IPv6Range"},
		{"i_e_e_e802", "IEEE802"},
		{"BinRangedouble", "BinRangeDouble"},
		{"Histogramuint64", "HistogramUint64"},
		{"Bindouble", "BinDouble"},
		{"device_token_max_ttl_seconds", "DeviceTokenMaxTTLSeconds"},
		{"networking_switch_port_lldp_neighbors", "NetworkingSwitchPortLLDPNeighbors"},
		{"saml_identity_provider_create", "SAMLIdentityProviderCreate"},
		{"ssh_public_keys", "SSHPublicKeys"},
	}

	for _, tc := range cases {
		if got := namer.Exported(tc.in); got != tc.want {
			t.Errorf("Exported(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	unexpCases := []struct {
		in   string
		want string
	}{
		{"DiskBackend", "diskBackend"},
		{"IPRange", "ipRange"},
		{"VPCFirewallRuleProtocol", "vpcFirewallRuleProtocol"},
		{"ID", "id"},
	}
	for _, tc := range unexpCases {
		if got := namer.Unexported(tc.in); got != tc.want {
			t.Errorf("Unexported(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFullOxideSpecTransform(t *testing.T) {
	cfg, err := config.Load("../../generator.toml")
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	doc, err := openapi.Load(filepath.Join("../..", cfg.Spec))
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}
	spec, err := ir.Build(doc)
	if err != nil {
		t.Fatalf("build ir: %v", err)
	}
	if err := transform.Apply(spec, cfg); err != nil {
		t.Fatalf("transform apply: %v", err)
	}

	if len(spec.Types) != 503 {
		t.Fatalf("types = %d, want 503", len(spec.Types))
	}
	if len(spec.Operations) != 335 {
		t.Fatalf("operations = %d, want 335", len(spec.Operations))
	}

	// Verify System service has nested subservices (including Networking, Silos, SupportBundles).
	var systemSvc *ir.Service
	for _, svc := range spec.Services {
		if svc.FieldName == "System" {
			systemSvc = svc
			break
		}
	}
	if systemSvc == nil {
		t.Fatal("missing System top-level service")
	}
	if len(systemSvc.Subservices) != 13 {
		t.Fatalf("System subservices = %d, want 13", len(systemSvc.Subservices))
	}

	// Verify networking_bgp_announce_set_list (has page_token query param but returns inline array)
	// is NOT marked paginated.
	for _, op := range spec.Operations {
		if op.OperationID == "networking_bgp_announce_set_list" {
			if op.Paginated {
				t.Fatal("networking_bgp_announce_set_list must not be marked paginated (returns array, not ResultsPage)")
			}
		}
		if op.OperationID == "instance_list" {
			if !op.Paginated {
				t.Fatal("instance_list should be marked paginated")
			}
			if op.GoMethodName != "List" {
				t.Fatalf("instance_list GoMethodName = %q, want List", op.GoMethodName)
			}
		}
	}
}

func TestMethodCollisionDetection(t *testing.T) {
	cfg, err := config.Parse([]byte(`
package = "testpkg"
[services.items]
strip_prefixes = ["a_", "b_"]
`))
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}

	spec := &ir.Spec{
		Operations: []*ir.Operation{
			{OperationID: "a_list", Tag: "items", Method: "GET", Path: "/a"},
			{OperationID: "b_list", Tag: "items", Method: "GET", Path: "/b"},
		},
	}

	if err := transform.Apply(spec, cfg); err == nil {
		t.Fatal("expected method name collision error, got nil")
	}
}
