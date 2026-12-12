package ir

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/openapi"
)

func (b *builder) buildOperation(path, method string, pathParams []*openapi.Parameter, op *openapi.Operation) (*Operation, error) {
	tag := "default"
	if len(op.Tags) > 0 {
		tag = op.Tags[0]
	}
	res := &Operation{
		OperationID: op.OperationID,
		Method:      method,
		Path:        path,
		Tag:         tag,
		Summary:     op.Summary,
		Description: op.Description,
		Deprecated:  op.Deprecated,
	}

	// Merge path-level and operation-level parameters (operation-level wins).
	allParams := make([]*openapi.Parameter, 0, len(pathParams)+len(op.Parameters))
	seen := make(map[string]int)
	for level, params := range [][]*openapi.Parameter{op.Parameters, pathParams} {
		for _, raw := range params {
			p, err := b.doc.ResolveParameter(raw)
			if err != nil {
				return nil, err
			}
			key := p.In + ":" + p.Name
			previous, exists := seen[key]
			if exists && previous == level {
				return nil, fmt.Errorf("duplicate %s parameter %q", p.In, p.Name)
			}
			seen[key] = level
			if !exists {
				allParams = append(allParams, p)
			}
		}
	}

	var pageToken *Param
	pathNames := make(map[string]*Param)
	for _, p := range allParams {
		if p.Name == "" || p.Content != nil {
			return nil, fmt.Errorf("unsupported parameter %q: expected name and schema, not content", p.Name)
		}
		var loc ParamLocation
		style := "simple"
		switch p.In {
		case "path":
			loc = ParamPath
			if !strings.Contains(path, "{"+p.Name+"}") {
				return nil, fmt.Errorf("path parameter %q has no placeholder", p.Name)
			}
		case "query":
			loc = ParamQuery
			style = "form"
		case "header":
			loc = ParamHeader
		default:
			return nil, fmt.Errorf("parameter %q: unsupported location %q", p.Name, p.In)
		}
		if p.Style != "" && p.Style != style {
			return nil, fmt.Errorf("parameter %q: unsupported style %q", p.Name, p.Style)
		}
		tr, err := b.buildTypeRef(p.Schema)
		if err != nil {
			return nil, fmt.Errorf("parameter %q: %w", p.Name, err)
		}
		if !b.scalarParam(tr) {
			return nil, fmt.Errorf("parameter %q: unsupported non-scalar type %s %s", p.Name, tr.Kind, tr.Named)
		}
		param := &Param{
			RawName:     p.Name,
			Location:    loc,
			Description: p.Description,
			Type:        tr,
			Required:    p.Required || loc == ParamPath,
			Nullable:    p.Schema.Nullable,
		}
		res.Params = append(res.Params, param)
		if loc == ParamPath {
			pathNames[p.Name] = param
		} else if loc == ParamQuery && p.Name == "page_token" {
			pageToken = param
		}
	}
	// Split the template before substituting values: a slash in a parameter
	// belongs to that segment, not to the route.
	for segment := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
		var parts []PathPart
		for rest := segment; ; {
			literal, after, found := strings.Cut(rest, "{")
			if strings.Contains(literal, "}") {
				return nil, fmt.Errorf("unmatched } in path")
			}
			if literal != "" || segment == "" {
				raw, err := url.PathUnescape(literal)
				if err != nil {
					return nil, fmt.Errorf("invalid path literal: %w", err)
				}
				parts = append(parts, PathPart{Literal: raw})
			}
			if !found {
				break
			}
			name, tail, closed := strings.Cut(after, "}")
			param := pathNames[name]
			if !closed || param == nil {
				return nil, fmt.Errorf("missing path parameter definition for %q", name)
			}
			parts = append(parts, PathPart{Param: param})
			rest = tail
		}
		res.PathSegments = append(res.PathSegments, parts)
	}
	// Deterministic param order: path, then required query, then optional query, then header.
	slices.SortStableFunc(res.Params, func(a, b *Param) int {
		if r := paramRank(a) - paramRank(b); r != 0 {
			return r
		}
		return strings.Compare(a.RawName, b.RawName)
	})

	// Request body.
	body, err := b.buildRequestBody(op.RequestBody)
	if err != nil {
		return nil, fmt.Errorf("request body: %w", err)
	}
	res.Body = body

	// Response.
	resp, err := b.buildResponse(op)
	if err != nil {
		return nil, err
	}
	res.Response = resp
	if resp.Kind == ResponsePage && pageToken != nil {
		if pageToken.Required || pageToken.Type.Primitive != PrimString {
			return nil, fmt.Errorf("pagination requires an optional string page_token")
		}
		res.PageToken = pageToken
	}
	return res, nil
}

// Path, query, header and form encoders all write a single string per key.
func (b *builder) scalarParam(tr TypeRef) bool {
	isScalar := func(value TypeRef) bool {
		if value.Kind == TypeRefNamed {
			value = b.types[value.Named].BaseType
		}
		return value.Kind == TypeRefPrimitive && !value.IsReferenceType()
	}
	// Scalar alternatives such as NameOrId can be mapped by type overrides.
	td := b.types[tr.Named]
	if td == nil || td.Kind != TypeDefUnion || td.Union.Encoding != UnionUntagged {
		return isScalar(tr)
	}
	for _, v := range td.Union.Variants {
		if !isScalar(*v.ValueType) {
			return false
		}
	}
	return true
}

func paramRank(p *Param) int {
	switch p.Location {
	case ParamPath:
		return 0
	case ParamQuery:
		if p.Required {
			return 1
		}
		return 2
	default:
		return 3
	}
}

func (b *builder) buildRequestBody(rb *openapi.RequestBody) (RequestBody, error) {
	if rb == nil {
		return RequestBody{Kind: BodyNone}, nil
	}
	if rb.Ref != "" {
		return RequestBody{}, fmt.Errorf("unsupported request body $ref %q", rb.Ref)
	}
	if len(rb.Content) != 1 {
		return RequestBody{}, fmt.Errorf("expected one content type, got %v", mapKeys(rb.Content))
	}
	body := RequestBody{Description: rb.Description, Required: rb.Required}
	media := mapKeys(rb.Content)[0]
	mt := rb.Content[media]
	if mt == nil {
		return RequestBody{}, fmt.Errorf("missing media definition for %s", media)
	}
	switch media {
	case "application/octet-stream":
		if err := checkBinary(mt.Schema); err != nil {
			return RequestBody{}, err
		}
		body.Kind = BodyBinary
		return body, nil
	case "application/json":
		body.Kind = BodyJSON
	case "application/x-www-form-urlencoded":
		body.Kind = BodyForm
	default:
		return RequestBody{}, fmt.Errorf("unsupported content type %q", media)
	}
	tr, err := b.buildTypeRef(mt.Schema)
	if err != nil {
		return RequestBody{}, fmt.Errorf("%s: %w", media, err)
	}
	if body.Kind == BodyForm {
		td := b.types[tr.Named]
		if td == nil || td.Kind != TypeDefStruct {
			return RequestBody{}, fmt.Errorf("form requires a named object schema")
		}
		for _, f := range td.Fields {
			if !b.scalarParam(f.Type) {
				return RequestBody{}, fmt.Errorf("form schema %q property %q: expected scalar", tr.Named, f.JSONName)
			}
		}
	}
	body.Type = tr
	return body, nil
}
