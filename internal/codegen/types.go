package codegen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitTypes() (GeneratedFile, error) {
	var buf bytes.Buffer
	imps := newImportSet()

	for _, td := range g.spec.Types {
		switch td.Kind {
		case ir.TypeDefExternal, ir.TypeDefUnion, ir.TypeDefResultsPage:
			continue

		case ir.TypeDefRawJSON:
			writeDoc(&buf, "", td.Description)
			imps.add("encoding/json/jsontext")
			fmt.Fprintf(&buf, "type %s = jsontext.Value\n\n", td.GoName)

		case ir.TypeDefScalar:
			writeDoc(&buf, "", td.Description)
			if needsTypeAlias(td.BaseType) {
				fmt.Fprintf(&buf, "type %s = %s\n\n", td.GoName, g.goType(td.BaseType, imps))
			} else {
				fmt.Fprintf(&buf, "type %s %s\n\n", td.GoName, g.goType(td.BaseType, imps))
			}

		case ir.TypeDefEnum:
			writeDoc(&buf, "", td.Description)
			base := g.goType(td.BaseType, imps)
			fmt.Fprintf(&buf, "type %s %s\n\n", td.GoName, base)
			if len(td.EnumValues) > 0 {
				buf.WriteString("const (\n")
				for _, ev := range td.EnumValues {
					writeDoc(&buf, "\t", ev.Description)
					if ev.IsInt {
						fmt.Fprintf(&buf, "\t%s %s = %s\n", ev.GoName, td.GoName, ev.RawValue)
					} else {
						fmt.Fprintf(&buf, "\t%s %s = %q\n", ev.GoName, td.GoName, ev.RawValue)
					}
				}
				buf.WriteString(")\n\n")
			}

		case ir.TypeDefStruct:
			writeDoc(&buf, "", td.Description)
			g.emitStruct(&buf, td.GoName, td.Fields, imps)
			buf.WriteByte('\n')
		}
	}

	return g.formatTypesFile("types_gen.go", imps, buf.Bytes())
}

func (g *generator) emitStruct(buf *bytes.Buffer, name string, fields []*ir.Field, imps *importSet) {
	fmt.Fprintf(buf, "type %s struct {", name)
	if len(fields) > 0 {
		buf.WriteByte('\n')
	}
	for _, f := range fields {
		writeDoc(buf, "\t", f.Description)
		if f.OmitZero && f.DefaultJSON != "" && !strings.Contains(f.Description, f.DefaultJSON+" by default") {
			writeDoc(buf, "\t", "If omitted, the server defaults to "+f.DefaultJSON+".")
		}
		fmt.Fprintf(buf, "\t%s %s %s\n", f.GoName, g.fieldGoType(f, imps), g.jsonTag(f))
	}
	buf.WriteString("}\n")
}

// needsTypeAlias reports whether a scalar base type carries stdlib marshaling
// methods (such as uuid.UUID, time.Time, netip.Addr) that would be lost if
// wrapped in a new defined type.
func needsTypeAlias(tr ir.TypeRef) bool {
	switch tr.Kind {
	case ir.TypeRefExternal:
		return true
	case ir.TypeRefPrimitive:
		switch tr.Primitive {
		case ir.PrimUUID, ir.PrimDateTime, ir.PrimIP, ir.PrimIPv4, ir.PrimIPv6, ir.PrimRawJSON:
			return true
		}
	}
	return false
}
