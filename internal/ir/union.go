package ir

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"

	"github.com/oxidecomputer/oxide.go/internal/openapi"
)

func (b *builder) buildUnion(name string, s *openapi.Schema) (*UnionDef, error) {
	// Check if all variants are objects sharing a common single-value string enum tag field.
	if tagField, ok := findCommonTagField(s.OneOf); ok {
		u := &UnionDef{
			Encoding: UnionTagged,
			TagField: tagField,
		}
		for i, v := range s.OneOf {
			variant, err := b.buildTaggedVariant(tagField, v)
			if err != nil {
				return nil, fmt.Errorf("oneOf[%d]: %w", i, err)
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
	if err := checkShape(v.Properties[tagField]); err != nil {
		return nil, fmt.Errorf("property %q: %w", tagField, err)
	}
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
		if err := checkShape(valSchema); err != nil {
			return nil, fmt.Errorf("property value: %w", err)
		}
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
			return nil, fmt.Errorf("property value: %w", err)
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
			return nil, fmt.Errorf("property %q: %w", k, err)
		}
		uv.Fields = append(uv.Fields, f)
	}
	return uv, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
