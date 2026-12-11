package openapi

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"os"
	"strings"
)

func unmarshalDecode(dec *jsontext.Decoder, dst any) error {
	return jsonv2.UnmarshalDecode(dec, dst)
}

// Load reads and parses an OpenAPI 3.0.3 JSON file from disk.
func Load(path string) (*Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read openapi document %q: %w", path, err)
	}
	return Parse(data)
}

// Parse decodes an OpenAPI 3.0.3 JSON document and performs basic validation.
func Parse(data []byte) (*Document, error) {
	var doc Document
	if err := jsonv2.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse openapi document: %w", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.0.") {
		return nil, fmt.Errorf("unsupported openapi version %q (expected 3.0.x)", doc.OpenAPI)
	}
	return &doc, nil
}

// RefName extracts the component name from a local $ref like "#/components/schemas/Instance".
func RefName(ref string) (string, bool) {
	const prefix = "#/components/schemas/"
	if strings.HasPrefix(ref, prefix) {
		return strings.TrimPrefix(ref, prefix), true
	}
	return "", false
}

// ResolveSchema resolves a local schema $ref
// against doc.Components.Schemas, returning the resolved schema and its ref name if any.
func (d *Document) ResolveSchema(s *Schema) (*Schema, string, error) {
	if s == nil {
		return nil, "", nil
	}
	if s.Ref != "" {
		name, ok := RefName(s.Ref)
		if !ok {
			return nil, "", fmt.Errorf("unsupported schema $ref %q", s.Ref)
		}
		target := d.Components.Schemas[name]
		if target == nil {
			return nil, "", fmt.Errorf("schema $ref %q not found", s.Ref)
		}
		return target, name, nil
	}
	return s, "", nil
}

// ResolveParameter resolves a local parameter $ref if present.
func (d *Document) ResolveParameter(p *Parameter) (*Parameter, error) {
	if p == nil {
		return nil, fmt.Errorf("missing parameter definition")
	}
	if p.Ref == "" {
		return p, nil
	}
	const prefix = "#/components/parameters/"
	if !strings.HasPrefix(p.Ref, prefix) {
		return nil, fmt.Errorf("unsupported parameter $ref %q", p.Ref)
	}
	name := strings.TrimPrefix(p.Ref, prefix)
	target := d.Components.Parameters[name]
	if target == nil {
		return nil, fmt.Errorf("parameter $ref %q not found", p.Ref)
	}
	if target.Ref != "" {
		return nil, fmt.Errorf("unsupported chained parameter $ref %q", p.Ref)
	}
	return target, nil
}

// ResolveResponse resolves a local response $ref if present.
func (d *Document) ResolveResponse(r *Response) (*Response, error) {
	if r == nil {
		return nil, fmt.Errorf("missing response definition")
	}
	if r.Ref == "" {
		return r, nil
	}
	const prefix = "#/components/responses/"
	if !strings.HasPrefix(r.Ref, prefix) {
		return nil, fmt.Errorf("unsupported response $ref %q", r.Ref)
	}
	name := strings.TrimPrefix(r.Ref, prefix)
	target := d.Components.Responses[name]
	if target == nil {
		return nil, fmt.Errorf("response $ref %q not found", r.Ref)
	}
	if target.Ref != "" {
		return nil, fmt.Errorf("unsupported chained response $ref %q", r.Ref)
	}
	return target, nil
}
