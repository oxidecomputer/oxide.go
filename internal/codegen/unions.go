package codegen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitUnions() (GeneratedFile, error) {
	var buf bytes.Buffer
	imps := newImportSet()

	for _, td := range g.spec.Types {
		if td.Kind != ir.TypeDefUnion || td.Union == nil {
			continue
		}
		g.emitUnion(&buf, td, imps)
	}

	return g.formatTypesFile("unions_gen.go", imps, buf.Bytes())
}

func (g *generator) emitUnion(buf *bytes.Buffer, td *ir.TypeDef, imps *importSet) {
	u := td.Union
	imps.add("encoding/json/jsontext")
	imps.addAlias("jsonv2", "encoding/json/v2")
	imps.add("fmt")

	// Wrapper struct.
	writeDoc(buf, "", td.Description)
	fmt.Fprintf(buf, "type %s struct {\n", td.GoName)
	fmt.Fprintf(buf, "\tvalue %s\n", u.InterfaceName)
	buf.WriteString("}\n\n")

	// Unexported sealed interface.
	fmt.Fprintf(buf, "type %s interface {\n", u.InterfaceName)
	fmt.Fprintf(buf, "\t%s()\n", u.InterfaceName)
	buf.WriteString("}\n\n")

	// Constructor, Value accessor, IsZero (for omitzero), and Kind (for tagged/external unions).
	writeDoc(buf, "", fmt.Sprintf("New%s constructs a %s wrapping a concrete variant value.", td.GoName, td.GoName))
	fmt.Fprintf(buf, "func New%s(v %s) %s {\n", td.GoName, u.InterfaceName, td.GoName)
	fmt.Fprintf(buf, "\treturn %s{value: v}\n", td.GoName)
	buf.WriteString("}\n\n")

	writeDoc(buf, "", fmt.Sprintf("Value returns the concrete variant stored inside %s for use in a type switch.", td.GoName))
	fmt.Fprintf(buf, "func (u %s) Value() %s {\n", td.GoName, u.InterfaceName)
	buf.WriteString("\treturn u.value\n")
	buf.WriteString("}\n\n")

	writeDoc(buf, "", fmt.Sprintf("IsZero reports whether %s holds no variant value.", td.GoName))
	fmt.Fprintf(buf, "func (u %s) IsZero() bool {\n", td.GoName)
	buf.WriteString("\treturn u.value == nil\n")
	buf.WriteString("}\n\n")

	// Concrete variant types.
	for _, v := range u.Variants {
		writeDoc(buf, "", v.Description)
		switch v.Shape {
		case ir.VariantUnit:
			fmt.Fprintf(buf, "type %s struct{}\n", v.GoName)
		case ir.VariantStruct, ir.VariantAdjacentObject:
			fmt.Fprintf(buf, "type %s struct {\n", v.GoName)
			for _, f := range v.Fields {
				writeDoc(buf, "\t", f.Description)
				fmt.Fprintf(buf, "\t%s %s %s\n", f.GoName, g.fieldGoType(f, imps), g.jsonTag(f))
			}
			buf.WriteString("}\n")
		case ir.VariantAdjacentValue, ir.VariantExternal, ir.VariantUntagged:
			valType := g.variantValueGoType(v, imps)
			fmt.Fprintf(buf, "type %s struct {\n", v.GoName)
			fmt.Fprintf(buf, "\tValue %s\n", valType)
			buf.WriteString("}\n")
		}
		fmt.Fprintf(buf, "func (%s) %s() {}\n\n", v.GoName, u.InterfaceName)
	}

	// Forward-compatibility fallback variant.
	writeDoc(buf, "", fmt.Sprintf("%s represents a %s variant not known to this SDK version.", u.UnknownGoName, td.GoName))
	fmt.Fprintf(buf, "type %s struct {\n", u.UnknownGoName)
	if u.Encoding == ir.UnionTagged || u.Encoding == ir.UnionExternal {
		buf.WriteString("\tDiscriminator string\n")
	}
	buf.WriteString("\tRaw jsontext.Value\n")
	buf.WriteString("}\n")
	fmt.Fprintf(buf, "func (%s) %s() {}\n\n", u.UnknownGoName, u.InterfaceName)

	// JSON v2 MarshalerTo and UnmarshalerFrom.
	switch u.Encoding {
	case ir.UnionTagged:
		g.emitTaggedJSON(buf, td, imps)
	case ir.UnionExternal:
		g.emitExternalJSON(buf, td, imps)
	case ir.UnionUntagged:
		g.emitUntaggedJSON(buf, td, imps)
	}
}

func (g *generator) variantValueGoType(v *ir.UnionVariant, imps *importSet) string {
	t := g.goType(*v.ValueType, imps)
	if (v.ValueNullable || !v.ValueRequired) && !v.ValueType.IsReferenceType() {
		return "*" + t
	}
	return t
}

func (g *generator) variantValueJSONTag(key string, v *ir.UnionVariant) string {
	parts := []string{key}
	if !v.ValueRequired {
		parts = append(parts, "omitzero")
	}
	return fmt.Sprintf("`json:%q`", strings.Join(parts, ","))
}

func (g *generator) emitTaggedJSON(buf *bytes.Buffer, td *ir.TypeDef, imps *importSet) {
	u := td.Union

	// MarshalJSONTo
	writeDoc(buf, "", fmt.Sprintf("MarshalJSONTo encodes %s into JSON using its %q discriminator.", td.GoName, u.TagField))
	fmt.Fprintf(buf, "func (u %s) MarshalJSONTo(enc *jsontext.Encoder) error {\n", td.GoName)
	buf.WriteString("\tif u.value == nil {\n")
	fmt.Fprintf(buf, "\t\treturn fmt.Errorf(\"oxide: cannot marshal zero-value %s\")\n", td.GoName)
	buf.WriteString("\t}\n")
	buf.WriteString("\tswitch v := u.value.(type) {\n")
	for _, v := range u.Variants {
		fmt.Fprintf(buf, "\tcase %s:\n", v.GoName)
		switch v.Shape {
		case ir.VariantUnit:
			fmt.Fprintf(buf, "\t\treturn jsonv2.MarshalEncode(enc, struct {\n")
			fmt.Fprintf(buf, "\t\t\tOxideTag string `json:%q`\n", u.TagField)
			fmt.Fprintf(buf, "\t\t}{OxideTag: %q})\n", v.TagValue)
		case ir.VariantStruct:
			fmt.Fprintf(buf, "\t\treturn jsonv2.MarshalEncode(enc, struct {\n")
			fmt.Fprintf(buf, "\t\t\tOxideTag string `json:%q`\n", u.TagField)
			fmt.Fprintf(buf, "\t\t\t%s\n", v.GoName)
			fmt.Fprintf(buf, "\t\t}{OxideTag: %q, %s: v})\n", v.TagValue, v.GoName)
		case ir.VariantAdjacentValue:
			valType := g.variantValueGoType(v, imps)
			tag := g.variantValueJSONTag(v.ValueKey, v)
			fmt.Fprintf(buf, "\t\treturn jsonv2.MarshalEncode(enc, struct {\n")
			fmt.Fprintf(buf, "\t\t\tOxideTag string `json:%q`\n", u.TagField)
			fmt.Fprintf(buf, "\t\t\tValue %s %s\n", valType, tag)
			fmt.Fprintf(buf, "\t\t}{OxideTag: %q, Value: v.Value})\n", v.TagValue)
		case ir.VariantAdjacentObject:
			fmt.Fprintf(buf, "\t\treturn jsonv2.MarshalEncode(enc, struct {\n")
			fmt.Fprintf(buf, "\t\t\tOxideTag string `json:%q`\n", u.TagField)
			fmt.Fprintf(buf, "\t\t\tValue %s `json:%q`\n", v.GoName, v.ValueKey)
			fmt.Fprintf(buf, "\t\t}{OxideTag: %q, Value: v})\n", v.TagValue)
		}
	}
	fmt.Fprintf(buf, "\tcase %s:\n", u.UnknownGoName)
	buf.WriteString("\t\tif len(v.Raw) == 0 {\n")
	fmt.Fprintf(buf, "\t\t\treturn fmt.Errorf(\"oxide: cannot marshal empty unrecognized %s\")\n", td.GoName)
	buf.WriteString("\t\t}\n")
	buf.WriteString("\t\treturn enc.WriteValue(v.Raw)\n")
	buf.WriteString("\tdefault:\n")
	fmt.Fprintf(buf, "\t\treturn fmt.Errorf(\"oxide: unexpected %s variant %%T\", u.value)\n", td.GoName)
	buf.WriteString("\t}\n")
	buf.WriteString("}\n\n")

	// UnmarshalJSONFrom
	writeDoc(buf, "", fmt.Sprintf("UnmarshalJSONFrom decodes %s from JSON using its %q discriminator.", td.GoName, u.TagField))
	fmt.Fprintf(buf, "func (u *%s) UnmarshalJSONFrom(dec *jsontext.Decoder) error {\n", td.GoName)
	buf.WriteString("\traw, err := dec.ReadValue()\n")
	buf.WriteString("\tif err != nil {\n\t\treturn err\n\t}\n")
	buf.WriteString("\tif raw.Kind() == 'n' {\n")
	buf.WriteString("\t\tu.value = nil\n\t\treturn nil\n\t}\n")
	buf.WriteString("\tvar header struct {\n")
	fmt.Fprintf(buf, "\t\tTag string `json:%q`\n", u.TagField)
	buf.WriteString("\t}\n")
	buf.WriteString("\tif err := jsonv2.Unmarshal(raw, &header); err != nil {\n\t\treturn err\n\t}\n")
	buf.WriteString("\tswitch header.Tag {\n")
	for _, v := range u.Variants {
		fmt.Fprintf(buf, "\tcase %q:\n", v.TagValue)
		switch v.Shape {
		case ir.VariantUnit:
			fmt.Fprintf(buf, "\t\tu.value = %s{}\n", v.GoName)
		case ir.VariantStruct:
			fmt.Fprintf(buf, "\t\tvar val %s\n", v.GoName)
			buf.WriteString("\t\tif err := jsonv2.Unmarshal(raw, &val); err != nil {\n\t\t\treturn err\n\t\t}\n")
			buf.WriteString("\t\tu.value = val\n")
		case ir.VariantAdjacentValue:
			valType := g.variantValueGoType(v, imps)
			tag := g.variantValueJSONTag(v.ValueKey, v)
			buf.WriteString("\t\tvar wrap struct {\n")
			fmt.Fprintf(buf, "\t\t\tValue %s %s\n", valType, tag)
			buf.WriteString("\t\t}\n")
			buf.WriteString("\t\tif err := jsonv2.Unmarshal(raw, &wrap); err != nil {\n\t\t\treturn err\n\t\t}\n")
			fmt.Fprintf(buf, "\t\tu.value = %s{Value: wrap.Value}\n", v.GoName)
		case ir.VariantAdjacentObject:
			buf.WriteString("\t\tvar wrap struct {\n")
			fmt.Fprintf(buf, "\t\t\tValue %s `json:%q`\n", v.GoName, v.ValueKey)
			buf.WriteString("\t\t}\n")
			buf.WriteString("\t\tif err := jsonv2.Unmarshal(raw, &wrap); err != nil {\n\t\t\treturn err\n\t\t}\n")
			buf.WriteString("\t\tu.value = wrap.Value\n")
		}
	}
	buf.WriteString("\tdefault:\n")
	fmt.Fprintf(buf, "\t\tu.value = %s{Discriminator: header.Tag, Raw: raw.Clone()}\n", u.UnknownGoName)
	buf.WriteString("\t}\n")
	buf.WriteString("\treturn nil\n")
	buf.WriteString("}\n\n")
}

func (g *generator) emitExternalJSON(buf *bytes.Buffer, td *ir.TypeDef, imps *importSet) {
	u := td.Union

	// MarshalJSONTo
	writeDoc(buf, "", fmt.Sprintf("MarshalJSONTo encodes externally-tagged %s into JSON.", td.GoName))
	fmt.Fprintf(buf, "func (u %s) MarshalJSONTo(enc *jsontext.Encoder) error {\n", td.GoName)
	buf.WriteString("\tif u.value == nil {\n")
	fmt.Fprintf(buf, "\t\treturn fmt.Errorf(\"oxide: cannot marshal zero-value %s\")\n", td.GoName)
	buf.WriteString("\t}\n")
	buf.WriteString("\tswitch v := u.value.(type) {\n")
	for _, v := range u.Variants {
		valType := g.variantValueGoType(v, imps)
		tag := g.variantValueJSONTag(v.TagValue, v)
		fmt.Fprintf(buf, "\tcase %s:\n", v.GoName)
		fmt.Fprintf(buf, "\t\treturn jsonv2.MarshalEncode(enc, struct {\n")
		fmt.Fprintf(buf, "\t\t\tValue %s %s\n", valType, tag)
		fmt.Fprintf(buf, "\t\t}{Value: v.Value})\n")
	}
	fmt.Fprintf(buf, "\tcase %s:\n", u.UnknownGoName)
	buf.WriteString("\t\tif len(v.Raw) == 0 {\n")
	fmt.Fprintf(buf, "\t\t\treturn fmt.Errorf(\"oxide: cannot marshal empty unrecognized %s\")\n", td.GoName)
	buf.WriteString("\t\t}\n")
	buf.WriteString("\t\treturn enc.WriteValue(v.Raw)\n")
	buf.WriteString("\tdefault:\n")
	fmt.Fprintf(buf, "\t\treturn fmt.Errorf(\"oxide: unexpected %s variant %%T\", u.value)\n", td.GoName)
	buf.WriteString("\t}\n")
	buf.WriteString("}\n\n")

	// UnmarshalJSONFrom
	writeDoc(buf, "", fmt.Sprintf("UnmarshalJSONFrom decodes externally-tagged %s from JSON.", td.GoName))
	fmt.Fprintf(buf, "func (u *%s) UnmarshalJSONFrom(dec *jsontext.Decoder) error {\n", td.GoName)
	buf.WriteString("\traw, err := dec.ReadValue()\n")
	buf.WriteString("\tif err != nil {\n\t\treturn err\n\t}\n")
	buf.WriteString("\tif raw.Kind() == 'n' {\n\t\tu.value = nil\n\t\treturn nil\n\t}\n")
	buf.WriteString("\tvar obj map[string]jsontext.Value\n")
	buf.WriteString("\tif err := jsonv2.Unmarshal(raw, &obj); err != nil {\n\t\treturn err\n\t}\n")
	buf.WriteString("\tif len(obj) != 1 {\n")
	fmt.Fprintf(buf, "\t\tu.value = %s{Raw: raw.Clone()}\n", u.UnknownGoName)
	buf.WriteString("\t\treturn nil\n\t}\n")
	buf.WriteString("\tfor key := range obj {\n")
	buf.WriteString("\t\tswitch key {\n")
	for _, v := range u.Variants {
		valType := g.variantValueGoType(v, imps)
		tag := g.variantValueJSONTag(v.TagValue, v)
		fmt.Fprintf(buf, "\t\tcase %q:\n", v.TagValue)
		buf.WriteString("\t\t\tvar wrap struct {\n")
		fmt.Fprintf(buf, "\t\t\t\tValue %s %s\n", valType, tag)
		buf.WriteString("\t\t\t}\n")
		buf.WriteString("\t\t\tif err := jsonv2.Unmarshal(raw, &wrap); err != nil {\n\t\t\t\treturn err\n\t\t\t}\n")
		fmt.Fprintf(buf, "\t\t\tu.value = %s{Value: wrap.Value}\n", v.GoName)
	}
	buf.WriteString("\t\tdefault:\n")
	fmt.Fprintf(buf, "\t\t\tu.value = %s{Discriminator: key, Raw: raw.Clone()}\n", u.UnknownGoName)
	buf.WriteString("\t\t}\n")
	buf.WriteString("\t}\n")
	buf.WriteString("\treturn nil\n")
	buf.WriteString("}\n\n")
}

func (g *generator) emitUntaggedJSON(buf *bytes.Buffer, td *ir.TypeDef, imps *importSet) {
	u := td.Union

	// MarshalJSONTo
	writeDoc(buf, "", fmt.Sprintf("MarshalJSONTo encodes untagged %s into JSON.", td.GoName))
	fmt.Fprintf(buf, "func (u %s) MarshalJSONTo(enc *jsontext.Encoder) error {\n", td.GoName)
	buf.WriteString("\tif u.value == nil {\n")
	fmt.Fprintf(buf, "\t\treturn fmt.Errorf(\"oxide: cannot marshal zero-value %s\")\n", td.GoName)
	buf.WriteString("\t}\n")
	buf.WriteString("\tswitch v := u.value.(type) {\n")
	for _, v := range u.Variants {
		fmt.Fprintf(buf, "\tcase %s:\n", v.GoName)
		buf.WriteString("\t\treturn jsonv2.MarshalEncode(enc, v.Value)\n")
	}
	fmt.Fprintf(buf, "\tcase %s:\n", u.UnknownGoName)
	buf.WriteString("\t\tif len(v.Raw) == 0 {\n")
	fmt.Fprintf(buf, "\t\t\treturn fmt.Errorf(\"oxide: cannot marshal empty unrecognized %s\")\n", td.GoName)
	buf.WriteString("\t\t}\n")
	buf.WriteString("\t\treturn enc.WriteValue(v.Raw)\n")
	buf.WriteString("\tdefault:\n")
	fmt.Fprintf(buf, "\t\treturn fmt.Errorf(\"oxide: unexpected %s variant %%T\", u.value)\n", td.GoName)
	buf.WriteString("\t}\n")
	buf.WriteString("}\n\n")

	// UnmarshalJSONFrom
	writeDoc(buf, "", fmt.Sprintf("UnmarshalJSONFrom decodes untagged %s from JSON by matching variant structure.", td.GoName))
	fmt.Fprintf(buf, "func (u *%s) UnmarshalJSONFrom(dec *jsontext.Decoder) error {\n", td.GoName)
	buf.WriteString("\traw, err := dec.ReadValue()\n")
	buf.WriteString("\tif err != nil {\n\t\treturn err\n\t}\n")
	buf.WriteString("\tif raw.Kind() == 'n' {\n\t\tu.value = nil\n\t\treturn nil\n\t}\n")
	for _, v := range u.Variants {
		valType := g.variantValueGoType(v, imps)
		buf.WriteString("\t{\n")
		fmt.Fprintf(buf, "\t\tvar val %s\n", valType)
		buf.WriteString("\t\tif err := jsonv2.Unmarshal(raw, &val, jsonv2.RejectUnknownMembers(true)); err == nil")
		if cond := g.untaggedGuard("val", v.ValueType); cond != "" {
			fmt.Fprintf(buf, " && (%s)", cond)
		}
		buf.WriteString(" {\n")
		fmt.Fprintf(buf, "\t\t\tu.value = %s{Value: val}\n", v.GoName)
		buf.WriteString("\t\t\treturn nil\n")
		buf.WriteString("\t\t}\n")
		buf.WriteString("\t}\n")
	}
	fmt.Fprintf(buf, "\tu.value = %s{Raw: raw.Clone()}\n", u.UnknownGoName)
	buf.WriteString("\treturn nil\n")
	buf.WriteString("}\n\n")
}

// untaggedGuard returns an extra Go boolean expression verifying format-specific
// constraints (such as IPv4 vs IPv6 on Ipv4Range/Ipv6Range) when structurally
// discriminating untagged union variants.
func (g *generator) untaggedGuard(varName string, tr *ir.TypeRef) string {
	if tr == nil || tr.Kind != ir.TypeRefNamed {
		return ""
	}
	td, ok := g.types[tr.Named]
	if !ok || td.Kind != ir.TypeDefStruct {
		return ""
	}
	var checks []string
	for _, f := range td.Fields {
		if f.Pointer || f.Type.Kind != ir.TypeRefPrimitive {
			continue
		}
		switch f.Type.Primitive {
		case ir.PrimIPv4:
			checks = append(checks, fmt.Sprintf("%s.%s.Is4()", varName, f.GoName))
		case ir.PrimIPv6:
			checks = append(checks, fmt.Sprintf("%s.%s.Is6()", varName, f.GoName))
		}
	}
	return strings.Join(checks, " && ")
}
