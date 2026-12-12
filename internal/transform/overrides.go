package transform

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/oxidecomputer/oxide.go/internal/config"
	"github.com/oxidecomputer/oxide.go/internal/ir"
)

// applyOverrides replaces schema definitions before resolving their references.
func applyOverrides(byRaw map[string]*ir.TypeDef, cfg *config.Config) error {
	for name, ov := range cfg.TypeOverrides {
		td, ok := byRaw[name]
		if !ok {
			return fmt.Errorf("type_overrides.%s: unknown schema", name)
		}
		switch ov.Kind {
		case "named_scalar":
			// Preserve the two allowed wire forms when collapsing UUID | Name.
			if u := td.Union; ov.GoType == "string" && u != nil && u.Encoding == ir.UnionUntagged && len(u.Variants) == 2 {
				for i, v := range u.Variants {
					other := u.Variants[1-i].ValueType
					if v.ValueType.Primitive == ir.PrimUUID && other.Named != "" && byRaw[other.Named] != nil && byRaw[other.Named].BaseType.Primitive == ir.PrimString {
						td.UUIDAlternative = other.Named
					}
				}
			}
			td.Kind = ir.TypeDefScalar
			td.GoName = ov.GoName
			td.Union = nil
			td.Fields = nil
			td.EnumValues = nil
			base := scalarFromOverride(ov.GoType, ov.Import)
			if base.Primitive == td.BaseType.Primitive {
				base.Constraints = td.BaseType.Constraints
			}
			td.BaseType = base
		case "external":
			td.Kind = ir.TypeDefExternal
			td.Union = nil
			td.Fields = nil
			td.EnumValues = nil
			td.ExternalGoType = ov.GoType
			td.ExternalImport = ov.Import
		default:
			return fmt.Errorf("type override %q: unsupported kind %q", td.RawName, ov.Kind)
		}
	}
	return nil
}

func scalarFromOverride(goType, imp string) ir.TypeRef {
	if imp != "" {
		return ir.TypeRef{
			Kind:         ir.TypeRefExternal,
			ExternalType: goType,
			Import:       imp,
		}
	}
	switch goType {
	case "string":
		return ir.TypeRef{Kind: ir.TypeRefPrimitive, Primitive: ir.PrimString}
	case "bool":
		return ir.TypeRef{Kind: ir.TypeRefPrimitive, Primitive: ir.PrimBool}
	case "int64":
		return ir.TypeRef{Kind: ir.TypeRefPrimitive, Primitive: ir.PrimInt64}
	case "uint64":
		return ir.TypeRef{Kind: ir.TypeRefPrimitive, Primitive: ir.PrimUint64}
	case "uint32":
		return ir.TypeRef{Kind: ir.TypeRefPrimitive, Primitive: ir.PrimUint32}
	default:
		return ir.TypeRef{Kind: ir.TypeRefExternal, ExternalType: goType}
	}
}

// Empty page tokens and Range headers mean omission in the SDK. For other
// strings only use that convention when the schema rules out an empty value.
func omitEmptyString(p *ir.Param, def *ir.TypeDef) bool {
	if p.Required || p.Type.Primitive != ir.PrimString {
		return false
	}
	c := p.Type.Constraints
	if def != nil {
		if def.Kind == ir.TypeDefEnum {
			return !slices.ContainsFunc(def.EnumValues, func(v *ir.EnumValue) bool { return v.RawValue == "" })
		}
		if def.UUIDAlternative != "" {
			return true
		}
		c = def.BaseType.Constraints
	}
	if len(c.Enum) > 0 {
		return !slices.Contains(c.Enum, "")
	}
	if p.Location == ir.ParamQuery && p.RawName == "page_token" || p.Location == ir.ParamHeader && p.RawName == "range" {
		return true
	}
	return c.MinLength != nil && *c.MinLength > 0 || c.Pattern != "" && !regexp.MustCompile(c.Pattern).MatchString("")
}

// resolveRefs updates every TypeRef in the Spec to carry its resolved GoName,
// external Go type, or collapsed Page[T] reference.
func resolveRefs(spec *ir.Spec, byRaw map[string]*ir.TypeDef) error {
	var resolve func(tr *ir.TypeRef) error
	resolve = func(tr *ir.TypeRef) error {
		if tr == nil {
			return nil
		}
		switch tr.Kind {
		case ir.TypeRefNamed:
			td, ok := byRaw[tr.Named]
			if !ok {
				return fmt.Errorf("unresolved type reference %q", tr.Named)
			}
			switch td.Kind {
			case ir.TypeDefExternal:
				tr.Kind = ir.TypeRefExternal
				tr.Constraints = td.BaseType.Constraints
				tr.ExternalType = td.ExternalGoType
				tr.Import = td.ExternalImport
				tr.GoName = td.ExternalGoType
			case ir.TypeDefResultsPage:
				item := td.PageItem
				if err := resolve(&item); err != nil {
					return err
				}
				*tr = ir.TypeRef{Kind: ir.TypeRefPage, Elem: &item}
			default:
				tr.GoName = td.GoName
				tr.Primitive = td.BaseType.Primitive
			}
		case ir.TypeRefArray, ir.TypeRefMap, ir.TypeRefPage:
			return resolve(tr.Elem)
		}
		return nil
	}

	// A named slice, map or raw JSON value already distinguishes nil from empty.
	needsPointer := func(tr ir.TypeRef, required, nullable bool) bool {
		if required && !nullable {
			return false
		}
		if tr.Kind == ir.TypeRefNamed {
			td := byRaw[tr.Named]
			switch td.Kind {
			case ir.TypeDefRawJSON:
				return false
			case ir.TypeDefScalar:
				return !td.BaseType.IsReferenceType()
			}
		}
		return !tr.IsReferenceType()
	}

	resolveFields := func(fields []*ir.Field) error {
		for _, f := range fields {
			if err := resolve(&f.Type); err != nil {
				return err
			}
			f.Pointer = needsPointer(f.Type, f.Required, f.Nullable)
			f.OmitZero = !f.Required
		}
		return nil
	}

	for _, td := range spec.Types {
		if err := resolve(&td.BaseType); err != nil {
			return fmt.Errorf("type %q base: %w", td.RawName, err)
		}
		if err := resolveFields(td.Fields); err != nil {
			return fmt.Errorf("type %q fields: %w", td.RawName, err)
		}
		if td.Kind == ir.TypeDefResultsPage {
			if err := resolve(&td.PageItem); err != nil {
				return fmt.Errorf("type %q page item: %w", td.RawName, err)
			}
		}
		if td.Union != nil {
			for _, v := range td.Union.Variants {
				if err := resolveFields(v.Fields); err != nil {
					return fmt.Errorf("union %q variant %q: %w", td.RawName, v.TagValue, err)
				}
				if err := resolve(v.ValueType); err != nil {
					return fmt.Errorf("union %q variant %q value: %w", td.RawName, v.TagValue, err)
				}
				if v.ValueType != nil {
					v.ValuePointer = needsPointer(*v.ValueType, v.ValueRequired, v.ValueNullable)
					v.ValueOmitZero = !v.ValueRequired
				} else if v.Shape == ir.VariantAdjacentObject {
					v.ValuePointer = !v.ValueRequired || v.ValueNullable
					v.ValueOmitZero = !v.ValueRequired
				}
			}
		}
	}

	// All referenced structs now have their final field names and pointer shapes.
	for _, td := range spec.Types {
		if td.Union == nil || td.Union.Encoding != ir.UnionUntagged {
			continue
		}
		for _, v := range td.Union.Variants {
			if v.ValueType.Kind != ir.TypeRefNamed {
				continue
			}
			for _, f := range byRaw[v.ValueType.Named].Fields {
				if !f.Pointer && (f.Type.Primitive == ir.PrimIPv4 || f.Type.Primitive == ir.PrimIPv6) {
					v.FamilyFields = append(v.FamilyFields, f)
				}
			}
		}
	}

	for _, op := range spec.Operations {
		for _, p := range op.Params {
			if err := resolve(&p.Type); err != nil {
				return fmt.Errorf("op %q param %q: %w", op.OperationID, p.RawName, err)
			}
			if p.Type.Kind == ir.TypeRefNamed && byRaw[p.Type.Named].Kind == ir.TypeDefUnion {
				return fmt.Errorf("op %q param %q: union %q needs a scalar type override", op.OperationID, p.RawName, p.Type.Named)
			}
			// URL and header parameters have no JSON null representation.
			p.OmitEmpty = omitEmptyString(p, byRaw[p.Type.Named])
			p.Pointer = !p.OmitEmpty && needsPointer(p.Type, p.Required, false)
		}
		if op.Body.Kind == ir.BodyJSON || op.Body.Kind == ir.BodyForm {
			if err := resolve(&op.Body.Type); err != nil {
				return fmt.Errorf("op %q body: %w", op.OperationID, err)
			}
			op.Body.Pointer = needsPointer(op.Body.Type, false, false)
		}
		if op.Body.Kind == ir.BodyForm {
			td := byRaw[op.Body.Type.Named]
			if td == nil || td.Kind != ir.TypeDefStruct {
				return fmt.Errorf("op %q: form requires a named object schema", op.OperationID)
			}
			op.Body.FormFields = td.Fields
		}
		switch op.Response.Kind {
		case ir.ResponseJSON:
			if err := resolve(&op.Response.Type); err != nil {
				return fmt.Errorf("op %q response: %w", op.OperationID, err)
			}
			// Preserve the public *T return for named response schemas, including aliases.
			op.Response.Pointer = !op.Response.Type.IsReferenceType()
		case ir.ResponsePage:
			op.Response.Pointer = true
			if err := resolve(&op.Response.PageItem); err != nil {
				return fmt.Errorf("op %q page item: %w", op.OperationID, err)
			}
			op.Response.Type = ir.TypeRef{Kind: ir.TypeRefPage, Elem: &op.Response.PageItem}
		}
	}

	return nil
}
