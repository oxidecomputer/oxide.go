package ir

import (
	"strings"
	"testing"

	"github.com/oxidecomputer/oxide.go/internal/openapi"
)

func buildFixture(t *testing.T, fragment string) (*Spec, error) {
	t.Helper()
	doc, err := openapi.Parse([]byte(`{"openapi":"3.0.3",` + fragment + `}`))
	if err != nil {
		t.Fatal(err)
	}
	return Build(doc)
}

func TestUnsupportedProperties(t *testing.T) {
	for _, tc := range []struct{ schema, want string }{
		{`{"anyOf":[{}]}`, "anyOf"},
		{`{"allOf":[{},{}]}`, "allOf"},
		{`{"oneOf":[{},{}]}`, "inline oneOf"},
		{`{"type":"object","properties":{"id":{"type":"string"}}}`, "inline object"},
		{`{"type":"array"}`, "array items"},
		{`{"type":"unknown"}`, "unknown"},
		{`{"$ref":"#/components/schemas/Missing"}`, "Missing"},
	} {
		_, err := buildFixture(t, `"components":{"schemas":{"Thing":{"type":"object","properties":{"data":`+tc.schema+`}}}}`)
		if err == nil || !strings.Contains(err.Error(), `schema "Thing": property "data"`) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: expected contextual error containing %q, got %v", tc.schema, tc.want, err)
		}
	}
}

func TestUnsupportedOperations(t *testing.T) {
	for _, tc := range []struct{ path, operation, want string }{
		{"/{id}", `"responses":{"204":{}}`, "missing path parameter"},
		{"/", `"parameters":[{"in":"cookie","name":"key"}]`, "cookie"},
		{"/", `"parameters":[{"in":"query","name":"ids","schema":{"type":"array","items":{"type":"integer"}}}]`, `parameter "ids"`},
		{"/", `"requestBody":{"$ref":"#/components/requestBodies/Create"}`, "request body"},
		{"/", `"requestBody":{"content":{"application/json":{}}}`, "missing schema"},
		{"/", `"responses":{"200":{"content":{"text/plain":{}}}}`, "text/plain"},
		{"/", `"responses":{"200":{"content":{"application/json":{}}}}`, "response 200"},
		{"/", `"responses":{"200":{"content":{"application/json":{"schema":{}}}},"204":{}}`, "incompatible"},
	} {
		_, err := buildFixture(t, `"paths":{"`+tc.path+`":{"post":{"operationId":"create",`+tc.operation+`}}}`)
		if err == nil || !strings.Contains(err.Error(), "operation POST "+tc.path+" (create)") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: expected contextual error containing %q, got %v", tc.operation, tc.want, err)
		}
	}
}

func TestUntypedAndStreaming(t *testing.T) {
	spec, err := buildFixture(t, `"components":{"schemas":{"Anything":{},"Thing":{"type":"object","properties":{
		"data":{},"name":{"nullable":true,"allOf":[{"type":"string"}]}
	}}}},"paths":{"/file":{"get":{"operationId":"download","parameters":[{"in":"query","name":"id","schema":{"type":"string"}}],
		"responses":{"200":{"content":{"application/octet-stream":{"schema":{"type":"string","format":"binary"}}}}}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	fields := spec.Types[1].Fields
	if spec.Types[0].Kind != TypeDefRawJSON || fields[0].Type.Primitive != PrimRawJSON {
		t.Fatal("untyped schemas must remain raw JSON")
	}
	op := spec.Operations[0]
	if !fields[1].Nullable || fields[1].Pointer || fields[1].OmitZero || op.Params[0].Pointer {
		t.Fatal("expected schema nullability without Go pointer or tag policy")
	}
	if op.Response.Kind != ResponseRaw || len(op.Response.StatusCodes) != 1 || op.Response.StatusCodes[0] != 200 {
		t.Fatalf("unexpected response: %+v", op.Response)
	}
}

func TestPathParts(t *testing.T) {
	spec, err := buildFixture(t, `"paths":{"/{z}/{a}/{z}":{"get":{"operationId":"view","parameters":[
		{"in":"path","name":"a","schema":{"type":"string"}},
		{"in":"path","name":"z","schema":{"type":"string"}}
	],"responses":{"204":{}}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	op := spec.Operations[0]
	if len(op.PathParams) != 2 || op.PathParams[0].RawName != "z" || op.PathParams[1].RawName != "a" {
		t.Fatalf("expected arguments z, a in URL order, got %+v", op.PathParams)
	}
	if len(op.PathParts) != 6 || op.PathParts[1].Param != op.PathParams[0] || op.PathParts[5].Param != op.PathParams[0] {
		t.Fatal("repeated placeholders must reference the same argument")
	}
}

func TestNexus(t *testing.T) {
	doc, err := openapi.Load("../../spec/nexus.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Build(doc); err != nil {
		t.Fatal(err)
	}
}
