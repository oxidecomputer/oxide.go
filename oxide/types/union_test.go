package types_test

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"net/netip"
	"reflect"
	"testing"

	"github.com/oxidecomputer/oxide.go/oxide/types"
)

func TestTaggedUnion(t *testing.T) {
	v := types.AddressAllocatorExplicit{IP: netip.MustParseAddr("192.0.2.1")}
	checkUnion[types.AddressAllocatorVariant](t, types.NewAddressAllocator, v, &v,
		`{"type":"explicit","ip":"192.0.2.1"}`)
	raw := `{"type":"future","option":true}`
	unknown := types.AddressAllocatorUnrecognized{Discriminator: "future", Raw: jsontext.Value(raw)}
	checkUnion[types.AddressAllocatorVariant](t, types.NewAddressAllocator, unknown, &unknown, raw)
}

func TestExternalUnion(t *testing.T) {
	v := types.InterfaceNumPortNumber{Value: 42}
	checkUnion[types.InterfaceNumVariant](t, types.NewInterfaceNum, v, &v, `{"port_number":42}`)
	raw := `{"future":42}`
	unknown := types.InterfaceNumUnrecognized{Discriminator: "future", Raw: jsontext.Value(raw)}
	checkUnion[types.InterfaceNumVariant](t, types.NewInterfaceNum, unknown, &unknown, raw)
}

func TestUntaggedUnion(t *testing.T) {
	v := types.IPRangeV6{Value: types.IPv6Range{
		First: netip.MustParseAddr("2001:db8::1"),
		Last:  netip.MustParseAddr("2001:db8::2"),
	}}
	checkUnion[types.IPRangeVariant](t, types.NewIPRange, v, &v,
		`{"first":"2001:db8::1","last":"2001:db8::2"}`)
	raw := `{"future":true}`
	unknown := types.IPRangeUnrecognized{Raw: jsontext.Value(raw)}
	checkUnion[types.IPRangeVariant](t, types.NewIPRange, unknown, &unknown, raw)
}

func checkUnion[V any, U interface {
	Value() V
	IsZero() bool
}](t *testing.T, wrap func(V) U, value, pointer V, wire string) {
	t.Helper()
	for _, input := range []V{value, pointer} {
		u := wrap(input)
		if u.IsZero() || !reflect.DeepEqual(u.Value(), value) {
			t.Fatalf("wrapping %T gave %#v, want %#v", input, u.Value(), value)
		}
		got, err := jsonv2.Marshal(u)
		if err != nil || string(got) != wire {
			t.Fatalf("marshaling %T gave %s, %v; want %s", input, got, err, wire)
		}
	}
	var decoded U
	if err := jsonv2.Unmarshal([]byte(wire), &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.Value(), value) {
		t.Fatalf("decoded %#v, want %#v", decoded.Value(), value)
	}
	if err := jsonv2.Unmarshal([]byte("null"), &decoded); err != nil || !decoded.IsZero() {
		t.Fatalf("decoding null gave %#v, %v", decoded, err)
	}
}

func TestUnionNil(t *testing.T) {
	for _, input := range []types.InterfaceNumVariant{
		nil, (*types.InterfaceNumPortNumber)(nil), (*types.InterfaceNumUnrecognized)(nil),
	} {
		u := types.NewInterfaceNum(input)
		if !u.IsZero() || u.Value() != nil {
			t.Fatalf("wrapping nil %T gave %#v, want zero union", input, u)
		}
		if _, err := jsonv2.Marshal(u); err == nil {
			t.Fatalf("marshaling nil %T unexpectedly succeeded", input)
		}
		got, err := jsonv2.Marshal(struct {
			Num types.InterfaceNum `json:"num,omitzero"`
		}{Num: u})
		if err != nil || string(got) != "{}" {
			t.Fatalf("omitzero with nil %T gave %s, %v", input, got, err)
		}
	}
}
