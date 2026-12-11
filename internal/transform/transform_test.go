package transform_test

import (
	"path/filepath"
	"strings"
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

	if len(spec.Types) != len(doc.Components.Schemas) {
		t.Fatalf("types = %d, want %d (matching doc schemas)", len(spec.Types), len(doc.Components.Schemas))
	}
	if len(spec.Operations) == 0 {
		t.Fatal("expected non-empty operations")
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
			if page := op.Response.Type; page.Kind != ir.TypeRefPage || page.Elem == nil || page.Elem.GoName != "Instance" {
				t.Fatalf("instance_list response = %+v, want Page[Instance]", page)
			}
			if op.GoMethodName != "List" {
				t.Fatalf("instance_list GoMethodName = %q, want List", op.GoMethodName)
			}
		}
		if op.OperationID == "login_saml" {
			if len(op.PathParams) != 2 || op.PathParams[0].ArgName != "siloName" || op.PathParams[1].ArgName != "providerName" {
				t.Fatalf("login_saml PathParams = %+v, want [siloName, providerName]", op.PathParams)
			}
		}
		if op.OperationID == "networking_loopback_address_delete" {
			want := []string{"rackID", "switchSlot", "address", "subnetMask"}
			if len(op.PathParams) != len(want) {
				t.Fatalf("loopback_address_delete path params = %d, want %d", len(op.PathParams), len(want))
			}
			for i, w := range want {
				if op.PathParams[i].ArgName != w {
					t.Fatalf("loopback_address_delete PathParams[%d] = %q, want %q", i, op.PathParams[i].ArgName, w)
				}
			}
			if op.HasParams {
				t.Fatal("loopback_address_delete has only path params and should not emit a Params struct")
			}
		}
		if op.OperationID == "instance_network_interface_view" {
			if len(op.PathParams) != 1 || op.PathParams[0].ArgName != "interfaceParam" {
				t.Fatalf("instance_network_interface_view PathParams = %+v, want [interfaceParam]", op.PathParams)
			}
		}
		if op.OperationID == "sled_expunge" {
			if op.ParamsTypeName != "SledExpungeParams" || !op.HasParams {
				t.Fatalf("sled_expunge params = (%q, %v), want (SledExpungeParams, true)", op.ParamsTypeName, op.HasParams)
			}
		}
	}
}

func TestMethodCollisionDetection(t *testing.T) {
	cfg, err := config.Parse([]byte(`
package = "testpkg"
types_package = "types"
types_import = "example/types"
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

func TestStaleConfigKeys(t *testing.T) {
	for key, cfg := range map[string]*config.Config{
		"Gone":        {TypeOverrides: map[string]config.TypeOverride{"Gone": {Kind: "external", GoType: "string"}}},
		"missing/tag": {Services: map[string]config.ServiceRule{"missing/tag": {Name: "Missing"}}},
	} {
		if err := transform.Apply(&ir.Spec{}, cfg); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("expected stale key %q in error, got %v", key, err)
		}
	}
}

func TestUnionInterfaceSymbol(t *testing.T) {
	u := &ir.UnionDef{}
	spec := &ir.Spec{Types: []*ir.TypeDef{
		{RawName: "Choice", Kind: ir.TypeDefUnion, Union: u},
		{RawName: "ChoiceVariant", Kind: ir.TypeDefStruct},
	}}
	err := transform.Apply(spec, &config.Config{})
	if err == nil || !strings.Contains(err.Error(), `duplicate Go symbol "ChoiceVariant"`) {
		t.Fatalf("expected interface name collision, got %v", err)
	}
	if u.InterfaceName != "ChoiceVariant" || u.UnknownGoName != "ChoiceUnrecognized" {
		t.Fatalf("unexpected union names: %+v", u)
	}
}

func TestResolvedOptionality(t *testing.T) {
	str := ir.TypeRef{Kind: ir.TypeRefPrimitive, Primitive: ir.PrimString}
	for _, tc := range []struct {
		name                        string
		typ                         ir.TypeRef
		required, nullable          bool
		pointer, omit, paramPointer bool
	}{
		{name: "optional scalar", typ: str, pointer: true, omit: true, paramPointer: true},
		{name: "required nullable", typ: str, required: true, nullable: true, pointer: true},
		{name: "required scalar", typ: str, required: true},
		{name: "named slice", typ: ir.TypeRef{Kind: ir.TypeRefNamed, Named: "List"}, omit: true},
		{name: "raw JSON", typ: ir.TypeRef{Kind: ir.TypeRefNamed, Named: "Raw"}, omit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			field := &ir.Field{JSONName: "item", Type: tc.typ, Required: tc.required, Nullable: tc.nullable}
			param := &ir.Param{RawName: "item", Location: ir.ParamQuery, Type: tc.typ, Required: tc.required, Nullable: tc.nullable}
			v := &ir.UnionVariant{TagValue: "item", Shape: ir.VariantAdjacentValue, ValueType: &tc.typ, ValueRequired: tc.required, ValueNullable: tc.nullable}
			spec := &ir.Spec{
				Types: []*ir.TypeDef{
					{RawName: "Record", Kind: ir.TypeDefStruct, Fields: []*ir.Field{field}},
					{RawName: "Choice", Kind: ir.TypeDefUnion, Union: &ir.UnionDef{Variants: []*ir.UnionVariant{v}}},
					{RawName: "List", Kind: ir.TypeDefScalar, BaseType: ir.TypeRef{Kind: ir.TypeRefArray, Elem: &str}},
					{RawName: "Raw", Kind: ir.TypeDefRawJSON},
				},
				Operations: []*ir.Operation{{OperationID: "list", Tag: "records", Params: []*ir.Param{param}}},
			}
			if err := transform.Apply(spec, &config.Config{}); err != nil {
				t.Fatal(err)
			}
			if field.Pointer != tc.pointer || field.OmitZero != tc.omit {
				t.Errorf("field (pointer, omitzero) = (%v, %v), want (%v, %v)", field.Pointer, field.OmitZero, tc.pointer, tc.omit)
			}
			if v.ValuePointer != tc.pointer || v.ValueOmitZero != tc.omit {
				t.Errorf("payload (pointer, omitzero) = (%v, %v), want (%v, %v)", v.ValuePointer, v.ValueOmitZero, tc.pointer, tc.omit)
			}
			if param.Pointer != tc.paramPointer {
				t.Errorf("param pointer = %v, want %v", param.Pointer, tc.paramPointer)
			}
		})
	}
}
