package transform

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/config"
	"github.com/oxidecomputer/oxide.go/internal/ir"
)

// Apply runs the full ordered transformation pipeline on an ir.Spec.
func Apply(spec *ir.Spec, cfg *config.Config) error {
	namer := NewNamer(cfg)
	byRaw := make(map[string]*ir.TypeDef, len(spec.Types))
	for _, td := range spec.Types {
		byRaw[td.RawName] = td
	}

	if err := applyOverrides(byRaw, cfg); err != nil {
		return fmt.Errorf("apply overrides: %w", err)
	}
	assignNames(spec, namer)
	if err := resolveRefs(spec, byRaw); err != nil {
		return fmt.Errorf("resolve refs: %w", err)
	}
	if err := buildServices(spec, cfg, namer); err != nil {
		return fmt.Errorf("build services: %w", err)
	}
	if err := validateSpec(spec); err != nil {
		return fmt.Errorf("validate spec: %w", err)
	}
	return nil
}

func assignNames(spec *ir.Spec, namer *Namer) {
	for _, td := range spec.Types {
		if td.GoName == "" {
			td.GoName = namer.Exported(td.RawName)
		}
		for _, f := range td.Fields {
			f.GoName = namer.Exported(f.JSONName)
		}
		for _, ev := range td.EnumValues {
			ev.GoName = td.GoName + enumValueSuffix(ev, namer)
		}
		if td.Union != nil {
			td.Union.InterfaceName = td.GoName + "Variant"
			td.Union.UnknownGoName = td.GoName + "Unrecognized"
			for _, v := range td.Union.Variants {
				v.ShortName = namer.Exported(v.TagValue)
				v.GoName = td.GoName + v.ShortName
				for _, f := range v.Fields {
					f.GoName = namer.Exported(f.JSONName)
				}
			}
		}
	}
}

func enumValueSuffix(ev *ir.EnumValue, namer *Namer) string {
	if ev.RawValue == "" {
		return "Empty"
	}
	if ev.IsInt {
		// Negative numbers get "Neg" prefix if ever encountered.
		if strings.HasPrefix(ev.RawValue, "-") {
			return "Neg" + strings.TrimPrefix(ev.RawValue, "-")
		}
		return ev.RawValue
	}
	return namer.Exported(ev.RawValue)
}

// validateSpec checks global naming uniqueness across types, union variants,
// enum constants, service structs, and params structs so codegen never emits
// duplicate symbols within any generated Go package.
func validateSpec(spec *ir.Spec) error {
	typeSymbols := make(map[string]string)
	clientSymbols := make(map[string]string)
	claim := func(table map[string]string, name, owner string) error {
		if !token.IsIdentifier(name) || !ast.IsExported(name) {
			return fmt.Errorf("invalid exported Go name %q for %s", name, owner)
		}
		if prev, exists := table[name]; exists {
			return fmt.Errorf("duplicate Go symbol %q claimed by %s and %s", name, prev, owner)
		}
		table[name] = owner
		return nil
	}

	checkFields := func(owner string, fields []*ir.Field) error {
		seen := make(map[string]string)
		for _, f := range fields {
			if err := claim(seen, f.GoName, owner+"."+f.JSONName); err != nil {
				return err
			}
		}
		return nil
	}
	for _, td := range spec.Types {
		if td.Kind == ir.TypeDefExternal || td.Kind == ir.TypeDefResultsPage {
			continue
		}
		if err := claim(typeSymbols, td.GoName, "type "+td.RawName); err != nil {
			return err
		}
		if err := checkFields(td.RawName, td.Fields); err != nil {
			return err
		}
		for _, ev := range td.EnumValues {
			if err := claim(typeSymbols, ev.GoName, fmt.Sprintf("enum %s.%s", td.RawName, ev.RawValue)); err != nil {
				return err
			}
		}
		if td.Union != nil {
			if err := claim(typeSymbols, td.Union.InterfaceName, "union interface "+td.RawName); err != nil {
				return err
			}
			for _, v := range td.Union.Variants {
				if err := checkFields(v.GoName, v.Fields); err != nil {
					return err
				}
				if err := claim(typeSymbols, v.GoName, fmt.Sprintf("union %s.%s", td.RawName, v.TagValue)); err != nil {
					return err
				}
			}
			if err := claim(typeSymbols, td.Union.UnknownGoName, fmt.Sprintf("union %s unknown fallback", td.RawName)); err != nil {
				return err
			}
		}
	}

	var claimServices func(svcs []*ir.Service) error
	claimServices = func(svcs []*ir.Service) error {
		fields := make(map[string]string)
		for _, svc := range svcs {
			if err := claim(fields, svc.FieldName, svc.GoTypeName); err != nil {
				return err
			}
			if err := claim(clientSymbols, svc.GoTypeName, "service "+svc.GoTypeName); err != nil {
				return err
			}
			if err := claimServices(svc.Subservices); err != nil {
				return err
			}
		}
		return nil
	}
	if err := claimServices(spec.Services); err != nil {
		return err
	}

	for _, op := range spec.Operations {
		if op.HasParams {
			fields := map[string]string{"Validate": op.OperationID + " validation method"}
			if op.Body.Kind != ir.BodyNone && op.Body.Kind != "" {
				fields["Body"] = op.OperationID + " request body"
			}
			for _, p := range op.Params {
				if err := claim(fields, p.GoName, op.OperationID+"."+p.RawName); err != nil {
					return err
				}
			}
			if err := claim(clientSymbols, op.ParamsTypeName, "params for "+op.OperationID); err != nil {
				return err
			}
		}
	}

	return nil
}
