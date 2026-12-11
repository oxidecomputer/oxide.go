package ir

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/openapi"
)

// Build converts a parsed OpenAPI 3.0.3 document into a normalized IR Spec.
func Build(doc *openapi.Document) (*Spec, error) {
	b := &builder{
		doc:          doc,
		resultsPages: make(map[string]TypeRef),
	}
	return b.build()
}

type builder struct {
	doc          *openapi.Document
	resultsPages map[string]TypeRef // schema name -> item TypeRef
}

func (b *builder) build() (*Spec, error) {
	spec := &Spec{
		Title:       docTitle(b.doc),
		Version:     b.doc.Info.Version,
		Description: b.doc.Info.Description,
	}

	// Sort schema names for deterministic IR output.
	schemaNames := make([]string, 0, len(b.doc.Components.Schemas))
	for name := range b.doc.Components.Schemas {
		schemaNames = append(schemaNames, name)
	}
	slices.Sort(schemaNames)

	// First pass: detect standard *ResultsPage schemas ({items: []T, next_page: *string}).
	for _, name := range schemaNames {
		s := b.doc.Components.Schemas[name]
		if item, ok := b.detectResultsPage(name, s); ok {
			b.resultsPages[name] = item
		}
	}

	// Second pass: convert every schema into a TypeDef.
	for _, name := range schemaNames {
		s := b.doc.Components.Schemas[name]
		td, err := b.buildTypeDef(name, s)
		if err != nil {
			return nil, fmt.Errorf("schema %q: %w", name, err)
		}
		spec.Types = append(spec.Types, td)
	}

	// Third pass: convert every path + HTTP method into an Operation.
	paths := make([]string, 0, len(b.doc.Paths))
	for p := range b.doc.Paths {
		paths = append(paths, p)
	}
	slices.Sort(paths)

	for _, p := range paths {
		pi := b.doc.Paths[p]
		for _, mo := range pi.Operations() {
			op, err := b.buildOperation(p, mo.Method, pi.Parameters, mo.Operation)
			if err != nil {
				return nil, fmt.Errorf("operation %s %s (%s): %w", mo.Method, p, mo.Operation.OperationID, err)
			}
			spec.Operations = append(spec.Operations, op)
		}
	}

	return spec, nil
}

func docTitle(doc *openapi.Document) string {
	if doc.Info.Title != "" {
		return doc.Info.Title
	}
	return "API"
}

func (b *builder) detectResultsPage(name string, s *openapi.Schema) (TypeRef, bool) {
	if !strings.HasSuffix(name, "ResultsPage") || s.Type != "object" || len(s.Properties) != 2 {
		return TypeRef{}, false
	}
	itemsProp, hasItems := s.Properties["items"]
	nextProp, hasNext := s.Properties["next_page"]
	if !hasItems || !hasNext || itemsProp.Type != "array" || itemsProp.Items == nil || nextProp.Type != "string" {
		return TypeRef{}, false
	}
	elem, err := b.buildTypeRef(itemsProp.Items)
	if err != nil {
		return TypeRef{}, false
	}
	return elem, true
}

func (b *builder) buildTypeDef(name string, s *openapi.Schema) (*TypeDef, error) {
	td := &TypeDef{
		RawName:     name,
		Description: s.Description,
	}

	if item, ok := b.resultsPages[name]; ok {
		td.Kind = TypeDefResultsPage
		td.PageItem = item
		return td, nil
	}

	// 1. Plain enum (string or integer).
	if len(s.Enum) > 0 {
		td.Kind = TypeDefEnum
		td.BaseType = primitiveFromSchema(s)
		vals, err := parseEnumValues(s.Enum, s.Type == "integer", "")
		if err != nil {
			return nil, err
		}
		td.EnumValues = vals
		return td, nil
	}

	// 2. oneOf: either pure string enum (with per-variant descriptions) or sum-type union.
	if len(s.OneOf) > 0 {
		if isPureStringOneOfEnum(s.OneOf) {
			td.Kind = TypeDefEnum
			td.BaseType = TypeRef{Kind: TypeRefPrimitive, Primitive: PrimString}
			for _, v := range s.OneOf {
				vals, err := parseEnumValues(v.Enum, false, v.Description)
				if err != nil {
					return nil, err
				}
				td.EnumValues = append(td.EnumValues, vals...)
			}
			return td, nil
		}
		u, err := b.buildUnion(name, s)
		if err != nil {
			return nil, err
		}
		td.Kind = TypeDefUnion
		td.Union = u
		return td, nil
	}

	// 3. Object schema (struct or map).
	if s.Type == "object" {
		if len(s.Properties) == 0 && s.AdditionalProperties != nil && s.AdditionalProperties.Schema != nil {
			valType, err := b.buildTypeRef(s.AdditionalProperties.Schema)
			if err != nil {
				return nil, err
			}
			td.Kind = TypeDefScalar
			td.BaseType = TypeRef{Kind: TypeRefMap, Elem: &valType}
			return td, nil
		}
		fields, err := b.buildObjectFields(s)
		if err != nil {
			return nil, err
		}
		td.Kind = TypeDefStruct
		td.Fields = fields
		return td, nil
	}

	// 4. Empty / untyped schema (e.g. BgpMessageHistory, SwitchLinkState).
	if s.Type == "" && s.Ref == "" {
		td.Kind = TypeDefRawJSON
		td.BaseType = TypeRef{Kind: TypeRefPrimitive, Primitive: PrimRawJSON}
		return td, nil
	}

	// 5. Named primitive/scalar schema (Name, ByteCount, RackUuid, etc.).
	td.Kind = TypeDefScalar
	td.BaseType = primitiveFromSchema(s)
	return td, nil
}

func isPureStringOneOfEnum(variants []*openapi.Schema) bool {
	for _, v := range variants {
		if v.Type != "string" || len(v.Enum) == 0 {
			return false
		}
	}
	return true
}

func parseEnumValues(raw []jsontext.Value, isInt bool, desc string) ([]*EnumValue, error) {
	out := make([]*EnumValue, 0, len(raw))
	for _, r := range raw {
		if isInt {
			var n int64
			if err := jsonv2.Unmarshal(r, &n); err != nil {
				return nil, fmt.Errorf("parse int enum value %s: %w", string(r), err)
			}
			out = append(out, &EnumValue{
				RawValue:    strconv.FormatInt(n, 10),
				IsInt:       true,
				Description: desc,
			})
		} else {
			var str string
			if err := jsonv2.Unmarshal(r, &str); err != nil {
				return nil, fmt.Errorf("parse string enum value %s: %w", string(r), err)
			}
			out = append(out, &EnumValue{
				RawValue:    str,
				Description: desc,
			})
		}
	}
	return out, nil
}

func (b *builder) buildUnion(name string, s *openapi.Schema) (*UnionDef, error) {
	// Check if all variants are objects sharing a common single-value string enum tag field.
	if tagField, ok := findCommonTagField(s.OneOf); ok {
		u := &UnionDef{
			Encoding: UnionTagged,
			TagField: tagField,
		}
		for _, v := range s.OneOf {
			variant, err := b.buildTaggedVariant(tagField, v)
			if err != nil {
				return nil, fmt.Errorf("tagged variant in %q: %w", name, err)
			}
			u.Variants = append(u.Variants, variant)
		}
		return u, nil
	}

	// Check if all variants are externally tagged (single-property wrapper objects).
	if isExternallyTagged(s.OneOf) {
		u := &UnionDef{
			Encoding: UnionExternal,
		}
		for _, v := range s.OneOf {
			for k, prop := range v.Properties {
				valType, err := b.buildTypeRef(prop)
				if err != nil {
					return nil, fmt.Errorf("external variant %q in %q: %w", k, name, err)
				}
				u.Variants = append(u.Variants, &UnionVariant{
					TagValue:      k,
					Description:   firstNonEmpty(v.Description, prop.Description),
					Shape:         VariantExternal,
					ValueType:     &valType,
					ValueRequired: slices.Contains(v.Required, k),
					ValueNullable: prop.Nullable,
				})
			}
		}
		return u, nil
	}

	// Otherwise: untagged union (e.g. IpRange = v4 | v6, IpNet, NameOrId).
	u := &UnionDef{
		Encoding: UnionUntagged,
	}
	for i, v := range s.OneOf {
		valType, err := b.buildTypeRef(v)
		if err != nil {
			return nil, fmt.Errorf("untagged variant %d in %q: %w", i, name, err)
		}
		tag := v.Title
		if tag == "" {
			if valType.Kind == TypeRefNamed {
				tag = valType.Named
			} else {
				tag = fmt.Sprintf("variant_%d", i)
			}
		}
		u.Variants = append(u.Variants, &UnionVariant{
			TagValue:      tag,
			Description:   v.Description,
			Shape:         VariantUntagged,
			ValueType:     &valType,
			ValueRequired: true,
			ValueNullable: v.Nullable,
		})
	}
	return u, nil
}

func findCommonTagField(variants []*openapi.Schema) (string, bool) {
	if len(variants) == 0 {
		return "", false
	}
	var candidates []string
	for i, v := range variants {
		if v.Type != "object" || len(v.Properties) == 0 {
			return "", false
		}
		constKeys := make(map[string]bool)
		for k, p := range v.Properties {
			if isSingleStringConst(p) {
				constKeys[k] = true
			}
		}
		if i == 0 {
			for k := range constKeys {
				candidates = append(candidates, k)
			}
			slices.Sort(candidates)
		} else {
			filtered := candidates[:0]
			for _, k := range candidates {
				if constKeys[k] {
					filtered = append(filtered, k)
				}
			}
			candidates = filtered
		}
		if len(candidates) == 0 {
			return "", false
		}
	}
	// Prefer conventional discriminant names if more than one candidate exists.
	for _, pref := range []string{"type", "kind", "state", "status", "mode", "allow", "resource_type"} {
		if slices.Contains(candidates, pref) {
			return pref, true
		}
	}
	return candidates[0], true
}

func isSingleStringConst(s *openapi.Schema) bool {
	return s != nil && s.Type == "string" && len(s.Enum) == 1
}

func isExternallyTagged(variants []*openapi.Schema) bool {
	if len(variants) == 0 {
		return false
	}
	for _, v := range variants {
		if v.Type != "object" || len(v.Properties) != 1 {
			return false
		}
	}
	return true
}

func (b *builder) buildTaggedVariant(tagField string, v *openapi.Schema) (*UnionVariant, error) {
	var tagVal string
	if err := jsonv2.Unmarshal(v.Properties[tagField].Enum[0], &tagVal); err != nil {
		return nil, fmt.Errorf("parse tag value: %w", err)
	}
	uv := &UnionVariant{
		TagValue:    tagVal,
		Description: v.Description,
	}

	// Collect non-tag properties in deterministic order.
	otherKeys := make([]string, 0, len(v.Properties))
	for k := range v.Properties {
		if k != tagField {
			otherKeys = append(otherKeys, k)
		}
	}
	slices.Sort(otherKeys)

	if len(otherKeys) == 0 {
		uv.Shape = VariantUnit
		return uv, nil
	}

	// Check for adjacent tagging: single "value" property alongside the discriminant.
	if len(otherKeys) == 1 && otherKeys[0] == "value" {
		valSchema := v.Properties["value"]
		uv.ValueKey = "value"
		uv.ValueRequired = slices.Contains(v.Required, "value")
		uv.ValueNullable = valSchema.Nullable
		if valSchema.Type == "object" && len(valSchema.Properties) > 0 && valSchema.Ref == "" && len(valSchema.AllOf) == 0 {
			fields, err := b.buildObjectFields(valSchema)
			if err != nil {
				return nil, err
			}
			uv.Shape = VariantAdjacentObject
			uv.Fields = fields
			return uv, nil
		}
		valType, err := b.buildTypeRef(valSchema)
		if err != nil {
			return nil, err
		}
		uv.Shape = VariantAdjacentValue
		uv.ValueType = &valType
		return uv, nil
	}

	// Internal struct variant: tag + sibling fields in same JSON object.
	reqSet := make(map[string]bool, len(v.Required))
	for _, r := range v.Required {
		reqSet[r] = true
	}
	uv.Shape = VariantStruct
	for _, k := range otherKeys {
		f, err := b.buildField(k, v.Properties[k], reqSet[k])
		if err != nil {
			return nil, err
		}
		uv.Fields = append(uv.Fields, f)
	}
	return uv, nil
}

func (b *builder) buildObjectFields(s *openapi.Schema) ([]*Field, error) {
	keys := make([]string, 0, len(s.Properties))
	for k := range s.Properties {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	reqSet := make(map[string]bool, len(s.Required))
	for _, r := range s.Required {
		reqSet[r] = true
	}

	fields := make([]*Field, 0, len(keys))
	for _, k := range keys {
		f, err := b.buildField(k, s.Properties[k], reqSet[k])
		if err != nil {
			return nil, fmt.Errorf("property %q: %w", k, err)
		}
		fields = append(fields, f)
	}
	return fields, nil
}

func (b *builder) buildField(jsonName string, prop *openapi.Schema, required bool) (*Field, error) {
	tr, err := b.buildTypeRef(prop)
	if err != nil {
		return nil, err
	}
	nullable := prop.Nullable
	pointer := !tr.IsReferenceType() && (!required || nullable)
	omitzero := !required
	return &Field{
		JSONName:    jsonName,
		Description: prop.Description,
		Type:        tr,
		Required:    required,
		Nullable:    nullable,
		Pointer:     pointer,
		OmitZero:    omitzero,
	}, nil
}

func (b *builder) buildTypeRef(s *openapi.Schema) (TypeRef, error) {
	if s == nil {
		return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimRawJSON}, nil
	}
	if s.Ref != "" {
		name, ok := openapi.RefName(s.Ref)
		if !ok {
			return TypeRef{}, fmt.Errorf("unsupported $ref %q", s.Ref)
		}
		return TypeRef{Kind: TypeRefNamed, Named: name}, nil
	}
	// Single-element allOf wrapper (used by Schemars to attach description/nullable to a $ref).
	if len(s.AllOf) == 1 {
		return b.buildTypeRef(s.AllOf[0])
	}
	switch s.Type {
	case "array":
		if s.Items == nil {
			return TypeRef{Kind: TypeRefArray, Elem: &TypeRef{Kind: TypeRefPrimitive, Primitive: PrimRawJSON}}, nil
		}
		elem, err := b.buildTypeRef(s.Items)
		if err != nil {
			return TypeRef{}, err
		}
		return TypeRef{
			Kind:         TypeRefArray,
			Elem:         &elem,
			ElemNullable: s.Items.Nullable,
		}, nil
	case "object":
		if s.AdditionalProperties != nil && s.AdditionalProperties.Schema != nil {
			val, err := b.buildTypeRef(s.AdditionalProperties.Schema)
			if err != nil {
				return TypeRef{}, err
			}
			return TypeRef{Kind: TypeRefMap, Elem: &val}, nil
		}
		return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimRawJSON}, nil
	case "":
		return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimRawJSON}, nil
	default:
		return primitiveFromSchema(s), nil
	}
}

func primitiveFromSchema(s *openapi.Schema) TypeRef {
	switch s.Type {
	case "string":
		switch s.Format {
		case "uuid":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimUUID}
		case "date-time":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimDateTime}
		case "ip":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimIP}
		case "ipv4":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimIPv4}
		case "ipv6":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimIPv6}
		case "byte":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimBytes}
		default:
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimString}
		}
	case "boolean":
		return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimBool}
	case "integer":
		switch s.Format {
		case "int8":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimInt8}
		case "int16":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimInt16}
		case "int32":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimInt32}
		case "int64":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimInt64}
		case "uint":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimUint}
		case "uint8":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimUint8}
		case "uint16":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimUint16}
		case "uint32":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimUint32}
		case "uint64":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimUint64}
		default:
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimInt64}
		}
	case "number":
		switch s.Format {
		case "float":
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimFloat32}
		default:
			return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimFloat64}
		}
	default:
		return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimRawJSON}
	}
}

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
	seen := make(map[string]bool)
	for _, raw := range op.Parameters {
		p, err := b.doc.ResolveParameter(raw)
		if err != nil {
			return nil, err
		}
		key := p.In + ":" + p.Name
		seen[key] = true
		allParams = append(allParams, p)
	}
	for _, raw := range pathParams {
		p, err := b.doc.ResolveParameter(raw)
		if err != nil {
			return nil, err
		}
		key := p.In + ":" + p.Name
		if !seen[key] {
			allParams = append(allParams, p)
		}
	}

	hasPageToken := false
	for _, p := range allParams {
		var loc ParamLocation
		switch p.In {
		case "path":
			loc = ParamPath
		case "query":
			loc = ParamQuery
			if p.Name == "page_token" {
				hasPageToken = true
			}
		case "header":
			loc = ParamHeader
		default:
			continue
		}
		tr, err := b.buildTypeRef(p.Schema)
		if err != nil {
			return nil, fmt.Errorf("param %q: %w", p.Name, err)
		}
		required := p.Required || loc == ParamPath
		nullable := p.Schema != nil && p.Schema.Nullable
		pointer := !required && !tr.IsReferenceType()
		res.Params = append(res.Params, &Param{
			RawName:     p.Name,
			Location:    loc,
			Description: p.Description,
			Type:        tr,
			Required:    required,
			Nullable:    nullable,
			Pointer:     pointer,
		})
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
		return nil, err
	}
	res.Body = body

	// Response.
	resp, err := b.buildResponse(op)
	if err != nil {
		return nil, err
	}
	res.Response = resp
	res.Paginated = resp.Kind == ResponsePage && hasPageToken
	return res, nil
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
	if rb == nil || len(rb.Content) == 0 {
		return RequestBody{Kind: BodyNone}, nil
	}
	if mt, ok := rb.Content["application/json"]; ok {
		tr, err := b.buildTypeRef(mt.Schema)
		if err != nil {
			return RequestBody{}, err
		}
		return RequestBody{
			Kind:        BodyJSON,
			Description: rb.Description,
			Required:    rb.Required,
			Type:        tr,
		}, nil
	}
	if mt, ok := rb.Content["application/x-www-form-urlencoded"]; ok {
		tr, err := b.buildTypeRef(mt.Schema)
		if err != nil {
			return RequestBody{}, err
		}
		return RequestBody{
			Kind:        BodyForm,
			Description: rb.Description,
			Required:    rb.Required,
			Type:        tr,
		}, nil
	}
	if _, ok := rb.Content["application/octet-stream"]; ok {
		return RequestBody{
			Kind:        BodyBinary,
			Description: rb.Description,
			Required:    rb.Required,
		}, nil
	}
	return RequestBody{}, fmt.Errorf("unsupported request body content types: %v", mapKeys(rb.Content))
}

func (b *builder) buildResponse(op *openapi.Operation) (ResponseDef, error) {
	if op.IsWebSocket() {
		return ResponseDef{
			Kind:        ResponseWebSocket,
			StatusCodes: []int{101},
		}, nil
	}

	// Collect non-error response keys deterministically.
	keys := make([]string, 0, len(op.Responses))
	for k := range op.Responses {
		if k == "4XX" || k == "5XX" {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)

	// Check 303 redirect.
	if _, ok := op.Responses["303"]; ok {
		return ResponseDef{
			Kind:        ResponseRedirect,
			StatusCodes: []int{303},
		}, nil
	}

	// Check 2xx JSON or empty responses.
	var statusCodes []int
	for _, k := range keys {
		if len(k) == 3 && k[0] == '2' {
			code, err := strconv.Atoi(k)
			if err != nil {
				continue
			}
			statusCodes = append(statusCodes, code)
		}
	}

	for _, code := range statusCodes {
		r, err := b.doc.ResolveResponse(op.Responses[strconv.Itoa(code)])
		if err != nil {
			return ResponseDef{}, err
		}
		if r == nil || len(r.Content) == 0 {
			continue
		}
		if mt, ok := r.Content["application/json"]; ok && mt.Schema != nil {
			tr, err := b.buildTypeRef(mt.Schema)
			if err != nil {
				return ResponseDef{}, err
			}
			if tr.Kind == TypeRefNamed {
				if item, isPage := b.resultsPages[tr.Named]; isPage {
					return ResponseDef{
						Kind:        ResponsePage,
						StatusCodes: statusCodes,
						Type:        tr,
						PageItem:    item,
					}, nil
				}
			}
			return ResponseDef{
				Kind:        ResponseJSON,
				StatusCodes: statusCodes,
				Type:        tr,
			}, nil
		}
	}

	if len(statusCodes) > 0 {
		return ResponseDef{
			Kind:        ResponseEmpty,
			StatusCodes: statusCodes,
		}, nil
	}

	// Fallback: "default" response (e.g. */* binary/streaming downloads, HEAD, device auth).
	if _, ok := op.Responses["default"]; ok {
		return ResponseDef{
			Kind: ResponseRaw,
		}, nil
	}

	return ResponseDef{Kind: ResponseEmpty}, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func mapKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}
