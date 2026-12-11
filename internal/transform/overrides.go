package transform

import (
	"fmt"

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
			td.Kind = ir.TypeDefScalar
			td.GoName = ov.GoName
			td.Union = nil
			td.Fields = nil
			td.EnumValues = nil
			td.BaseType = scalarFromOverride(ov.GoType, ov.Import)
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

	for _, op := range spec.Operations {
		for _, p := range op.Params {
			if err := resolve(&p.Type); err != nil {
				return fmt.Errorf("op %q param %q: %w", op.OperationID, p.RawName, err)
			}
			if p.Type.Kind == ir.TypeRefNamed && byRaw[p.Type.Named].Kind == ir.TypeDefUnion {
				return fmt.Errorf("op %q param %q: union %q needs a scalar type override", op.OperationID, p.RawName, p.Type.Named)
			}
			// URL and header parameters have no JSON null representation.
			p.Pointer = needsPointer(p.Type, p.Required, false)
		}
		if op.Body.Kind == ir.BodyJSON || op.Body.Kind == ir.BodyForm {
			if err := resolve(&op.Body.Type); err != nil {
				return fmt.Errorf("op %q body: %w", op.OperationID, err)
			}
		}
		switch op.Response.Kind {
		case ir.ResponseJSON:
			if err := resolve(&op.Response.Type); err != nil {
				return fmt.Errorf("op %q response: %w", op.OperationID, err)
			}
		case ir.ResponsePage:
			if err := resolve(&op.Response.PageItem); err != nil {
				return fmt.Errorf("op %q page item: %w", op.OperationID, err)
			}
			op.Response.Type = ir.TypeRef{Kind: ir.TypeRefPage, Elem: &op.Response.PageItem}
		}
	}

	return nil
}
