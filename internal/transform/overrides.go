package transform

import (
	"fmt"

	"github.com/oxidecomputer/oxide.go/internal/config"
	"github.com/oxidecomputer/oxide.go/internal/ir"
)

// applyOverrides transforms IR TypeDefs according to cfg.TypeOverrides and
// collapses *ResultsPage definitions when cfg.CollapseResultsPages is enabled.
func applyOverrides(spec *ir.Spec, cfg *config.Config) error {
	for _, td := range spec.Types {
		ov, ok := cfg.TypeOverrides[td.RawName]
		if !ok {
			continue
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
func resolveRefs(spec *ir.Spec, cfg *config.Config) error {
	byRaw := make(map[string]*ir.TypeDef, len(spec.Types))
	for _, td := range spec.Types {
		byRaw[td.RawName] = td
	}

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
				if cfg.CollapseResultsPages {
					item := td.PageItem
					if err := resolve(&item); err != nil {
						return err
					}
					tr.Kind = ir.TypeRefPage
					tr.Elem = &item
					tr.GoName = ""
				} else {
					tr.GoName = td.GoName
				}
			default:
				tr.GoName = td.GoName
			}
		case ir.TypeRefArray, ir.TypeRefMap, ir.TypeRefPage:
			return resolve(tr.Elem)
		}
		return nil
	}

	resolveFields := func(fields []*ir.Field) error {
		for _, f := range fields {
			if err := resolve(&f.Type); err != nil {
				return err
			}
			// Recompute Pointer if a named ref resolved to a raw JSON or map/slice type.
			if f.Type.Kind == ir.TypeRefNamed {
				if td := byRaw[f.Type.Named]; td != nil && (td.Kind == ir.TypeDefRawJSON || (td.Kind == ir.TypeDefScalar && td.BaseType.IsReferenceType())) {
					f.Pointer = false
				}
			}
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
			}
		}
	}

	for _, op := range spec.Operations {
		for _, p := range op.Params {
			if err := resolve(&p.Type); err != nil {
				return fmt.Errorf("op %q param %q: %w", op.OperationID, p.RawName, err)
			}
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
			if cfg.CollapseResultsPages {
				item := op.Response.PageItem
				op.Response.Type = ir.TypeRef{
					Kind: ir.TypeRefPage,
					Elem: &item,
				}
			} else if err := resolve(&op.Response.Type); err != nil {
				return fmt.Errorf("op %q response: %w", op.OperationID, err)
			}
		}
	}

	return nil
}
