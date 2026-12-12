package codegen

import (
	"fmt"
	"path"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

// goType renders an ir.TypeRef within the types package (unqualified named types).
func (g *generator) goType(tr ir.TypeRef, imps *importSet) string {
	return g.goTypeIn(tr, imps, false)
}

// clientType qualifies schema types for use in the client package.
func (g *generator) clientType(tr ir.TypeRef, imps *importSet) string {
	return g.goTypeIn(tr, imps, true)
}

func (g *generator) goTypeIn(tr ir.TypeRef, imps *importSet, qualifyTypes bool) string {
	switch tr.Kind {
	case ir.TypeRefPrimitive:
		switch tr.Primitive {
		case ir.PrimString:
			return "string"
		case ir.PrimBool:
			return "bool"
		case ir.PrimInt8:
			return "int8"
		case ir.PrimInt16:
			return "int16"
		case ir.PrimInt32:
			return "int32"
		case ir.PrimInt64:
			return "int64"
		case ir.PrimUint:
			return "uint"
		case ir.PrimUint8:
			return "uint8"
		case ir.PrimUint16:
			return "uint16"
		case ir.PrimUint32:
			return "uint32"
		case ir.PrimUint64:
			return "uint64"
		case ir.PrimFloat32:
			return "float32"
		case ir.PrimFloat64:
			return "float64"
		case ir.PrimBytes:
			return "[]byte"
		case ir.PrimUUID:
			imps.add("uuid")
			return "uuid.UUID"
		case ir.PrimDateTime:
			imps.add("time")
			return "time.Time"
		case ir.PrimIP, ir.PrimIPv4, ir.PrimIPv6:
			imps.add("net/netip")
			return "netip.Addr"
		case ir.PrimRawJSON:
			imps.add("encoding/json/jsontext")
			return "jsontext.Value"
		default:
			return "any"
		}
	case ir.TypeRefNamed:
		if qualifyTypes {
			imps.add(g.cfg.TypesImport)
			return g.cfg.TypesPackage + "." + tr.GoName
		}
		return tr.GoName
	case ir.TypeRefExternal:
		if qualifier, _, ok := strings.Cut(tr.ExternalType, "."); ok && qualifier != path.Base(tr.Import) {
			imps.addAlias(qualifier, tr.Import)
		} else {
			imps.add(tr.Import)
		}
		return tr.ExternalType
	case ir.TypeRefArray:
		if tr.IsSliceOfUint8() {
			if qualifyTypes {
				imps.add(g.cfg.TypesImport)
				return g.cfg.TypesPackage + ".ByteArray"
			}
			return "ByteArray"
		}
		elem := g.goTypeIn(*tr.Elem, imps, qualifyTypes)
		if tr.ElemNullable && !tr.Elem.IsReferenceType() {
			return "[]*" + elem
		}
		return "[]" + elem
	case ir.TypeRefMap:
		return "map[string]" + g.goTypeIn(*tr.Elem, imps, qualifyTypes)
	case ir.TypeRefPage:
		return "Page[" + g.goTypeIn(*tr.Elem, imps, qualifyTypes) + "]"
	default:
		return "any"
	}
}

func (g *generator) fieldGoType(f *ir.Field, imps *importSet) string {
	t := g.goType(f.Type, imps)
	if f.Pointer {
		return "*" + t
	}
	return t
}

func (g *generator) jsonTag(f *ir.Field) string {
	var parts []string
	parts = append(parts, f.JSONName)
	if f.OmitZero {
		parts = append(parts, "omitzero")
	}
	return fmt.Sprintf("`json:%q`", strings.Join(parts, ","))
}
