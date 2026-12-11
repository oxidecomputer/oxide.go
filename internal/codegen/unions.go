package codegen

import (
	"bytes"
	"fmt"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitUnions() (GeneratedFile, error) {
	var buf bytes.Buffer
	imps := newImportSet()
	for _, td := range g.spec.Types {
		if td.Kind != ir.TypeDefUnion || td.Union == nil {
			continue
		}
		imps.add("encoding/json/jsontext")
		imps.addAlias("jsonv2", "encoding/json/v2")
		imps.add("fmt")
		emitUnionWrapper(&buf, td)
		g.emitVariants(&buf, td, imps)
		g.emitUnionJSON(&buf, td, imps)
	}
	return g.formatTypesFile("unions_gen.go", imps, buf.Bytes())
}

func emitUnionWrapper(buf *bytes.Buffer, td *ir.TypeDef) {
	u := td.Union
	writeDoc(buf, "", fmt.Sprintf("%s holds one [%s]. Use [New%s] to construct it.", td.GoName, u.InterfaceName, td.GoName))
	writeDoc(buf, "", td.Description)
	fmt.Fprintf(buf, `type %s struct {
	value %s
}

`, td.GoName, u.InterfaceName)

	writeDoc(buf, "", fmt.Sprintf("%s is the sealed set of variants for [%s]:", u.InterfaceName, td.GoName))
	buf.WriteString("//\n")
	var names []string
	for _, v := range u.Variants {
		names = append(names, v.GoName)
	}
	names = append(names, u.UnknownGoName)
	for _, name := range names {
		fmt.Fprintf(buf, "//   - [%s]\n", name)
	}
	fmt.Fprintf(buf, `type %[1]s interface {
	is%[1]s()
}

`, u.InterfaceName)

	writeDoc(buf, "", fmt.Sprintf("New%s stores v by value. A nil argument or nil variant pointer produces the zero value.", td.GoName))
	fmt.Fprintf(buf, `func New%[1]s(v %[2]s) %[1]s {
	switch p := v.(type) {
`, td.GoName, u.InterfaceName)
	for _, name := range names {
		fmt.Fprintf(buf, `	case *%s:
		if p == nil {
			return %s{}
		}
		v = *p
`, name, td.GoName)
	}
	fmt.Fprintf(buf, `	}
	return %s{value: v}
}

`, td.GoName)
	writeDoc(buf, "", fmt.Sprintf("Value returns the concrete [%s] value, never a pointer, or nil if unset.", u.InterfaceName))
	fmt.Fprintf(buf, `func (u %[1]s) Value() %[2]s {
	return u.value
}

// IsZero reports whether the union holds no variant.
func (u %[1]s) IsZero() bool {
	return u.value == nil
}

`, td.GoName, u.InterfaceName)
}

func (g *generator) emitVariants(buf *bytes.Buffer, td *ir.TypeDef, imps *importSet) {
	u := td.Union
	for _, v := range u.Variants {
		writeDoc(buf, "", fmt.Sprintf("%s is a variant of [%s].", v.GoName, td.GoName))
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
			fmt.Fprintf(buf, "type %s struct {\n\tValue %s\n}\n", v.GoName, g.variantValueGoType(v, imps))
		}
		fmt.Fprintf(buf, "func (%s) is%s() {}\n\n", v.GoName, u.InterfaceName)
	}

	writeDoc(buf, "", fmt.Sprintf("%s preserves the raw JSON of an unknown [%s] variant.", u.UnknownGoName, td.GoName))
	fmt.Fprintf(buf, "type %s struct {\n", u.UnknownGoName)
	if u.Encoding != ir.UnionUntagged {
		buf.WriteString("\tDiscriminator string\n")
	}
	buf.WriteString("\tRaw jsontext.Value\n}\n")
	fmt.Fprintf(buf, "func (%s) is%s() {}\n\n", u.UnknownGoName, u.InterfaceName)
}

func (g *generator) variantValueGoType(v *ir.UnionVariant, imps *importSet) string {
	return g.fieldGoType(&ir.Field{Type: *v.ValueType, Pointer: v.ValuePointer}, imps)
}
