package oxide_test

import (
	jsonv1 "encoding/json"
	jsonv2 "encoding/json/v2"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/oxidecomputer/oxide.go/oxide/types"
)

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
