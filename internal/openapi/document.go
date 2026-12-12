// Package openapi parses OpenAPI 3.0.3 documents into a strongly-typed AST
// with reference resolution.
package openapi

import (
	"encoding/json/jsontext"
)

// Document is the root of an OpenAPI 3.0.3 specification.
type Document struct {
	OpenAPI    string               `json:"openapi"`
	Info       Info                 `json:"info"`
	Tags       []Tag                `json:"tags"`
	Paths      map[string]*PathItem `json:"paths"`
	Components Components           `json:"components"`
}

// Info describes API metadata.
type Info struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Version     string `json:"version"`
}

// Tag describes a logical operation group.
type Tag struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// PathItem holds the HTTP methods available on a single path.
type PathItem struct {
	Ref        string       `json:"$ref"`
	Parameters []*Parameter `json:"parameters"`
	Get        *Operation   `json:"get"`
	Post       *Operation   `json:"post"`
	Put        *Operation   `json:"put"`
	Patch      *Operation   `json:"patch"`
	Delete     *Operation   `json:"delete"`
	Head       *Operation   `json:"head"`
}

// Operations returns the non-nil HTTP operations on this path in canonical order.
func (p *PathItem) Operations() []MethodOperation {
	if p == nil {
		return nil
	}
	candidates := []struct {
		method string
		op     *Operation
	}{
		{"GET", p.Get},
		{"POST", p.Post},
		{"PUT", p.Put},
		{"PATCH", p.Patch},
		{"DELETE", p.Delete},
		{"HEAD", p.Head},
	}
	out := make([]MethodOperation, 0, len(candidates))
	for _, c := range candidates {
		if c.op != nil {
			out = append(out, MethodOperation{Method: c.method, Operation: c.op})
		}
	}
	return out
}

// MethodOperation pairs an HTTP method verb with its OpenAPI Operation.
type MethodOperation struct {
	Method    string
	Operation *Operation
}

// Operation describes a single API endpoint.
type Operation struct {
	OperationID        string               `json:"operationId"`
	Summary            string               `json:"summary"`
	Description        string               `json:"description"`
	Tags               []string             `json:"tags"`
	Parameters         []*Parameter         `json:"parameters"`
	RequestBody        *RequestBody         `json:"requestBody"`
	Responses          map[string]*Response `json:"responses"`
	Deprecated         bool                 `json:"deprecated"`
	XDropshotWebSocket jsontext.Value       `json:"x-dropshot-websocket"`
}

// IsWebSocket reports whether this operation upgrades to a WebSocket connection.
func (o *Operation) IsWebSocket() bool {
	if len(o.XDropshotWebSocket) > 0 {
		return true
	}
	_, has101 := o.Responses["101"]
	return has101
}

// Parameter describes a path, query, header, or cookie parameter.
type Parameter struct {
	Ref         string                `json:"$ref"`
	Style       string                `json:"style"`
	Content     map[string]*MediaType `json:"content"`
	Name        string                `json:"name"`
	In          string                `json:"in"`
	Description string                `json:"description"`
	Required    bool                  `json:"required"`
	Schema      *Schema               `json:"schema"`
}

// RequestBody describes the HTTP request payload.
type RequestBody struct {
	Ref         string                `json:"$ref"`
	Description string                `json:"description"`
	Required    bool                  `json:"required"`
	Content     map[string]*MediaType `json:"content"`
}

// Response describes an HTTP response for a status code.
type Response struct {
	Ref         string                `json:"$ref"`
	Description string                `json:"description"`
	Headers     map[string]*Header    `json:"headers"`
	Content     map[string]*MediaType `json:"content"`
}

// Header describes a response header.
type Header struct {
	Description string  `json:"description"`
	Required    bool    `json:"required"`
	Schema      *Schema `json:"schema"`
}

// MediaType associates a content type with a schema.
type MediaType struct {
	Schema *Schema `json:"schema"`
}

// Components holds reusable OpenAPI definitions.
type Components struct {
	Schemas    map[string]*Schema    `json:"schemas"`
	Responses  map[string]*Response  `json:"responses"`
	Parameters map[string]*Parameter `json:"parameters"`
}

// Schema models an OpenAPI 3.0.3 JSON Schema object.
type Schema struct {
	Ref                  string             `json:"$ref"`
	Title                string             `json:"title"`
	Description          string             `json:"description"`
	Type                 string             `json:"type"`
	Format               string             `json:"format"`
	Nullable             bool               `json:"nullable"`
	Enum                 []jsontext.Value   `json:"enum"`
	Default              jsontext.Value     `json:"default"`
	Properties           map[string]*Schema `json:"properties"`
	Required             []string           `json:"required"`
	Items                *Schema            `json:"items"`
	AdditionalProperties *AdditionalProps   `json:"additionalProperties"`
	OneOf                []*Schema          `json:"oneOf"`
	Not                  *Schema            `json:"not"`
	AnyOf                []*Schema          `json:"anyOf"`
	AllOf                []*Schema          `json:"allOf"`
	Pattern              string             `json:"pattern"`
	MinLength            *int               `json:"minLength"`
	MaxLength            *int               `json:"maxLength"`
	Minimum              *float64           `json:"minimum"`
	Maximum              *float64           `json:"maximum"`
	MinItems             *int               `json:"minItems"`
	MaxItems             *int               `json:"maxItems"`
	UniqueItems          bool               `json:"uniqueItems"`
}

// AdditionalProps handles JSON Schema's polymorphic additionalProperties
// field, which may be a boolean or a Schema object.
type AdditionalProps struct {
	Allowed *bool
	Schema  *Schema
}

// UnmarshalJSONFrom decodes either a JSON boolean or a Schema object.
func (a *AdditionalProps) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	switch dec.PeekKind() {
	case 't', 'f':
		tok, err := dec.ReadToken()
		if err != nil {
			return err
		}
		v := tok.Bool()
		a.Allowed = &v
		return nil
	default:
		var s Schema
		if err := unmarshalDecode(dec, &s); err != nil {
			return err
		}
		a.Schema = &s
		return nil
	}
}
