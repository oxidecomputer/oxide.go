package codegen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitUnionJSON(buf *bytes.Buffer, td *ir.TypeDef, imps *importSet) {
	u := td.Union
	fmt.Fprintf(buf, `// MarshalJSONTo encodes [%[1]s] as JSON.
func (u %[1]s) MarshalJSONTo(enc *jsontext.Encoder) error {
	switch v := u.value.(type) {
	case nil:
		return fmt.Errorf("oxide: cannot marshal zero-value %[1]s")
`, td.GoName)
	for _, v := range u.Variants {
		fmt.Fprintf(buf, "\tcase %s:\n", v.GoName)
		switch u.Encoding {
		case ir.UnionTagged:
			g.emitTaggedMarshal(buf, u, v, imps)
		case ir.UnionExternal:
			fmt.Fprintf(buf, `		return jsonv2.MarshalEncode(enc, struct {
			Value %s %s
		}{Value: v.Value})
`, g.variantValueGoType(v, imps), g.jsonTag(&ir.Field{JSONName: v.TagValue, OmitZero: v.ValueOmitZero}))
		case ir.UnionUntagged:
			buf.WriteString("\t\treturn jsonv2.MarshalEncode(enc, v.Value)\n")
		}
	}
	fmt.Fprintf(buf, `	case %[1]s:
		if len(v.Raw) == 0 {
			return fmt.Errorf("oxide: cannot marshal empty unrecognized %[2]s")
		}
		return enc.WriteValue(v.Raw)
	default:
		return fmt.Errorf("oxide: unexpected %[2]s variant %%T", u.value)
	}
}

// UnmarshalJSONFrom decodes [%[2]s] from JSON.
func (u *%[2]s) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	raw, err := dec.ReadValue()
	if err != nil {
		return err
	}
	if raw.Kind() == 'n' {
		u.value = nil
		return nil
	}
`, u.UnknownGoName, td.GoName)
	switch u.Encoding {
	case ir.UnionTagged:
		g.emitTaggedUnmarshal(buf, u, imps)
	case ir.UnionExternal:
		emitExternalUnmarshal(buf, u)
	case ir.UnionUntagged:
		g.emitUntaggedUnmarshal(buf, u)
	}
	buf.WriteString("\treturn nil\n}\n\n")
}

// Adjacent objects use the variant itself as payload; adjacent values use its Value field.
func (g *generator) adjacentField(v *ir.UnionVariant, imps *importSet) string {
	typ := v.GoName
	if v.Shape == ir.VariantAdjacentValue {
		typ = g.variantValueGoType(v, imps)
	} else if v.ValuePointer {
		typ = "*" + typ
	}
	tag := g.jsonTag(&ir.Field{JSONName: v.ValueKey, OmitZero: v.ValueOmitZero})
	return "Value " + typ + " " + tag
}

func (g *generator) emitTaggedMarshal(buf *bytes.Buffer, u *ir.UnionDef, v *ir.UnionVariant, imps *importSet) {
	buf.WriteString("\t\treturn jsonv2.MarshalEncode(enc, struct {\n")
	fmt.Fprintf(buf, "\t\t\tOxideTag string `json:%q`\n", u.TagField)
	switch v.Shape {
	case ir.VariantUnit:
		fmt.Fprintf(buf, "\t\t}{OxideTag: %q})\n", v.TagValue)
	case ir.VariantStruct:
		fmt.Fprintf(buf, `			%[1]s
		}{OxideTag: %[2]q, %[1]s: v})
`, v.GoName, v.TagValue)
	case ir.VariantAdjacentValue, ir.VariantAdjacentObject:
		value := "v"
		if v.Shape == ir.VariantAdjacentValue {
			value = "v.Value"
		} else if v.ValuePointer {
			value = "&v"
		}
		fmt.Fprintf(buf, `			%s
		}{OxideTag: %q, Value: %s})
`, g.adjacentField(v, imps), v.TagValue, value)
	}
}

func (g *generator) emitTaggedUnmarshal(buf *bytes.Buffer, u *ir.UnionDef, imps *importSet) {
	fmt.Fprintf(buf, `	var header struct {
		Tag string %s
	}
	if err := jsonv2.Unmarshal(raw, &header); err != nil {
		return err
	}
	switch header.Tag {
`, g.jsonTag(&ir.Field{JSONName: u.TagField}))
	for _, v := range u.Variants {
		fmt.Fprintf(buf, "\tcase %q:\n", v.TagValue)
		if v.Shape == ir.VariantUnit {
			fmt.Fprintf(buf, "\t\tu.value = %s{}\n", v.GoName)
			continue
		}
		if v.Shape == ir.VariantStruct {
			fmt.Fprintf(buf, "\t\tvar val %s\n", v.GoName)
		} else {
			fmt.Fprintf(buf, `		var val struct {
			%s
		}
`, g.adjacentField(v, imps))
		}
		buf.WriteString(`		if err := jsonv2.Unmarshal(raw, &val); err != nil {
			return err
		}
`)
		switch v.Shape {
		case ir.VariantStruct:
			buf.WriteString("\t\tu.value = val\n")
		case ir.VariantAdjacentValue:
			fmt.Fprintf(buf, "\t\tu.value = %s{Value: val.Value}\n", v.GoName)
		case ir.VariantAdjacentObject:
			if v.ValuePointer {
				fmt.Fprintf(buf, `		if val.Value == nil {
			val.Value = &%s{}
		}
		u.value = *val.Value
`, v.GoName)
			} else {
				buf.WriteString("\t\tu.value = val.Value\n")
			}
		}
	}
	fmt.Fprintf(buf, `	default:
		u.value = %s{Discriminator: header.Tag, Raw: raw.Clone()}
	}
`, u.UnknownGoName)
}

func emitExternalUnmarshal(buf *bytes.Buffer, u *ir.UnionDef) {
	fmt.Fprintf(buf, `	var obj map[string]jsontext.Value
	if err := jsonv2.Unmarshal(raw, &obj); err != nil {
		return err
	}
	if len(obj) != 1 {
		u.value = %s{Raw: raw.Clone()}
		return nil
	}
	for key, payload := range obj {
		switch key {
`, u.UnknownGoName)
	for _, v := range u.Variants {
		fmt.Fprintf(buf, `		case %q:
			var val %s
			if err := jsonv2.Unmarshal(payload, &val.Value); err != nil {
				return err
			}
			u.value = val
`, v.TagValue, v.GoName)
	}
	fmt.Fprintf(buf, `		default:
			u.value = %s{Discriminator: key, Raw: raw.Clone()}
		}
	}
`, u.UnknownGoName)
}

func (g *generator) emitUntaggedUnmarshal(buf *bytes.Buffer, u *ir.UnionDef) {
	for _, v := range u.Variants {
		fmt.Fprintf(buf, `	{
		var val %s
		if err := jsonv2.Unmarshal(raw, &val.Value, jsonv2.RejectUnknownMembers(true)); err == nil%s {
			u.value = val
			return nil
		}
	}
`, v.GoName, g.untaggedGuard(v.ValueType))
	}
	fmt.Fprintf(buf, "\tu.value = %s{Raw: raw.Clone()}\n", u.UnknownGoName)
}

// IPv4 and IPv6 ranges share a JSON shape, so check the address family too.
func (g *generator) untaggedGuard(tr *ir.TypeRef) string {
	if tr.Kind != ir.TypeRefNamed {
		return ""
	}
	td, ok := g.types[tr.Named]
	if !ok || td.Kind != ir.TypeDefStruct {
		return ""
	}
	var checks strings.Builder
	for _, f := range td.Fields {
		if f.Pointer || f.Type.Kind != ir.TypeRefPrimitive {
			continue
		}
		switch f.Type.Primitive {
		case ir.PrimIPv4:
			fmt.Fprintf(&checks, " && val.Value.%s.Is4()", f.GoName)
		case ir.PrimIPv6:
			fmt.Fprintf(&checks, " && val.Value.%s.Is6()", f.GoName)
		}
	}
	return checks.String()
}
