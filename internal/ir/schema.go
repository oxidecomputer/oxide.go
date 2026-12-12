package ir

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/openapi"
)

// Check shape before dispatch so a supported keyword cannot mask unsupported composition.
func checkShape(s *openapi.Schema) error {
	switch {
	case s == nil:
		return fmt.Errorf("missing schema")
	case s.AnyOf != nil:
		return fmt.Errorf("unsupported anyOf")
	case s.Not != nil:
		return fmt.Errorf("unsupported not schema")
	case s.AllOf != nil && (len(s.AllOf) != 1 || s.Type != "" || s.OneOf != nil || s.Ref != ""):
		return fmt.Errorf("unsupported allOf: expected a single schema wrapper")
	case s.OneOf != nil && (len(s.OneOf) == 0 || s.Properties != nil || s.Items != nil || s.Enum != nil || s.AdditionalProperties != nil):
		return fmt.Errorf("unsupported oneOf shape")
	case s.Ref != "" && (s.Type != "" || s.OneOf != nil):
		return fmt.Errorf("unsupported siblings of $ref %q", s.Ref)
	case s.Type != "object" && (s.Properties != nil || s.AdditionalProperties != nil || len(s.Required) > 0):
		return fmt.Errorf("properties, required or additionalProperties without type object")
	case len(s.Properties) > 0 && s.AdditionalProperties != nil && (s.AdditionalProperties.Schema != nil || s.AdditionalProperties.Allowed != nil && *s.AdditionalProperties.Allowed):
		return fmt.Errorf("unsupported mixed properties and additionalProperties")
	case s.Type != "array" && s.Items != nil:
		return fmt.Errorf("items without type array")
	case s.Enum != nil && (len(s.Enum) == 0 || s.Type != "string" && s.Type != "integer"):
		return fmt.Errorf("unsupported enum for type %q", s.Type)
	}
	for _, k := range s.Required {
		if s.Properties[k] == nil {
			return fmt.Errorf("missing required property %q", k)
		}
	}
	return nil
}

func (b *builder) buildTypeDef(name string, s *openapi.Schema) (*TypeDef, error) {
	if err := checkShape(s); err != nil {
		return nil, err
	}
	td := &TypeDef{
		RawName:     name,
		Description: s.Description,
	}

	if s.Ref != "" || s.AllOf != nil {
		return nil, fmt.Errorf("unsupported top-level $ref or allOf alias")
	}

	// 1. Plain enum (string or integer).
	if len(s.Enum) > 0 {
		td.Kind = TypeDefEnum
		base, err := b.buildTypeRef(s)
		if err != nil {
			return nil, err
		}
		td.BaseType = base
		td.BaseType.Constraints.Enum = nil // Use the generated constants instead.
		vals, err := parseEnumValues(s.Enum, s.Type == "integer", "")
		if err != nil {
			return nil, err
		}
		td.EnumValues = vals
		return td, nil
	}

	// 2. oneOf: either pure string enum (with per-variant descriptions) or sum-type union.
	if len(s.OneOf) > 0 {
		for i, variant := range s.OneOf {
			if err := checkShape(variant); err != nil {
				return nil, fmt.Errorf("oneOf[%d]: %w", i, err)
			}
		}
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

	// Closed empty objects are structs; free-form objects are not.
	if s.Type == "object" && isStruct(s) {
		fields, err := b.buildObjectFields(s)
		if err != nil {
			return nil, err
		}
		// Fields are sorted by wire name. Recognize pages only after checking both fields.
		if strings.HasSuffix(name, "ResultsPage") && len(fields) == 2 &&
			fields[0].JSONName == "items" && fields[0].Type.Kind == TypeRefArray && !fields[0].Type.ElemNullable &&
			fields[1].JSONName == "next_page" && fields[1].Type.Primitive == PrimString {
			td.Kind = TypeDefResultsPage
			td.PageItem = *fields[0].Type.Elem
			return td, nil
		}
		td.Kind = TypeDefStruct
		td.Fields = fields
		return td, nil
	}

	base, err := b.buildTypeRef(s)
	if err != nil {
		return nil, err
	}
	td.Kind = TypeDefScalar
	td.BaseType = base
	if base.Primitive == PrimRawJSON {
		td.Kind = TypeDefRawJSON
	}
	return td, nil
}

func isStruct(s *openapi.Schema) bool {
	a := s.AdditionalProperties
	return len(s.Properties) > 0 || a != nil && a.Allowed != nil && !*a.Allowed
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

func (b *builder) buildObjectFields(s *openapi.Schema) ([]*Field, error) {
	keys := mapKeys(s.Properties)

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
	def := prop.Default.Clone()
	if len(def) > 0 {
		if err := def.Compact(); err != nil {
			return nil, fmt.Errorf("default: %w", err)
		}
	}
	return &Field{
		JSONName:    jsonName,
		DefaultJSON: string(def),
		Description: prop.Description,
		Type:        tr,
		Required:    required,
		Nullable:    prop.Nullable,
	}, nil
}

func (b *builder) buildTypeRef(s *openapi.Schema) (TypeRef, error) {
	if err := checkShape(s); err != nil {
		return TypeRef{}, err
	}
	if s.OneOf != nil {
		return TypeRef{}, fmt.Errorf("unsupported inline oneOf; use a named schema")
	}
	if s.Ref != "" {
		_, name, err := b.doc.ResolveSchema(s)
		if err != nil {
			return TypeRef{}, err
		}
		return TypeRef{Kind: TypeRefNamed, Named: name}, nil
	}
	// Single-element allOf wrapper (used by Schemars to attach description/nullable to a $ref).
	if len(s.AllOf) == 1 {
		return b.buildTypeRef(s.AllOf[0])
	}
	switch s.Type {
	case "array":
		elem, err := b.buildTypeRef(s.Items)
		if err != nil {
			return TypeRef{}, fmt.Errorf("array items: %w", err)
		}
		return TypeRef{
			Constraints:  Constraints{MinItems: s.MinItems, MaxItems: s.MaxItems, UniqueItems: s.UniqueItems},
			Kind:         TypeRefArray,
			Elem:         &elem,
			ElemNullable: s.Items.Nullable,
		}, nil
	case "object":
		if isStruct(s) {
			return TypeRef{}, fmt.Errorf("unsupported inline object with properties %v; use a named schema", mapKeys(s.Properties))
		}
		if s.AdditionalProperties != nil && s.AdditionalProperties.Schema != nil {
			val, err := b.buildTypeRef(s.AdditionalProperties.Schema)
			if err != nil {
				return TypeRef{}, fmt.Errorf("additionalProperties: %w", err)
			}
			return TypeRef{Kind: TypeRefMap, Elem: &val}, nil
		}
		return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimRawJSON}, nil
	case "":
		return TypeRef{Kind: TypeRefPrimitive, Primitive: PrimRawJSON}, nil
	default:
		primitive := primitiveFromSchema(s)
		if primitive.Kind == "" {
			return TypeRef{}, fmt.Errorf("unsupported schema type %q", s.Type)
		}
		c := &primitive.Constraints
		c.Minimum, c.Maximum = s.Minimum, s.Maximum
		c.MinLength, c.MaxLength = s.MinLength, s.MaxLength
		c.URI = s.Format == "uri"
		if len(s.Enum) > 0 {
			values, err := parseEnumValues(s.Enum, s.Type == "integer", "")
			if err != nil {
				return TypeRef{}, err
			}
			for _, v := range values {
				c.Enum = append(c.Enum, v.RawValue)
			}
		}
		// Nexus uses two lookarounds that Go's regexp engine doesn't support.
		// Rewrite the hostname label and split the name's UUID exclusion.
		c.Pattern = strings.ReplaceAll(s.Pattern, `[a-zA-Z0-9]+[a-zA-Z0-9\-]*(?<!-)`, `[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?`)
		if rest, ok := strings.CutPrefix(c.Pattern, "^(?!"); ok {
			if exclude, positive, ok := strings.Cut(rest, "$)^"); ok {
				c.ExcludePattern = "^" + exclude + "$"
				c.Pattern = "^" + positive
			}
		}
		for _, p := range []string{c.Pattern, c.ExcludePattern} {
			if p != "" {
				if _, err := regexp.Compile(p); err != nil {
					return TypeRef{}, fmt.Errorf("unsupported pattern: %w", err)
				}
			}
		}
		return primitive, nil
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
		return TypeRef{}
	}
}
