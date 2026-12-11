package codegen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

// emitRequest writes only the parameter collections the operation uses.
func (g *generator) emitRequest(buf *bytes.Buffer, op *ir.Operation, imps *importSet) (string, error) {
	failure := "nil, "
	switch op.Response.Kind {
	case ir.ResponseEmpty:
		failure = ""
	case ir.ResponseWebSocket:
		failure = "WebSocketRequest{}, "
	}
	require := func(condition, name string) {
		imps.add("errors")
		fmt.Fprintf(buf, "if %s {\nreturn %serrors.New(%q)\n}\n", condition, failure, "oxide: "+name+" is required")
	}
	for _, p := range op.PathParams {
		if g.scalarType(p.Type).Primitive == ir.PrimString {
			require(p.ArgName+` == ""`, p.RawName)
		}
	}
	if op.Body.Kind == ir.BodyBinary && op.Body.Required {
		require("params.Body == nil", "request body")
	}
	query, headers := "nil", "nil"
	for _, p := range op.Params {
		var target string
		switch p.Location {
		case ir.ParamQuery:
			if query == "nil" {
				imps.add("net/url")
				buf.WriteString("query := make(url.Values)\n")
				query = "query"
			}
			target = query
		case ir.ParamHeader:
			if headers == "nil" {
				imps.add("net/http")
				buf.WriteString("headers := make(http.Header)\n")
				headers = "headers"
			}
			target = headers
		default:
			continue
		}
		g.emitSet(buf, imps, target, p.RawName, "params."+p.GoName, p.Type, p.Pointer)
	}
	var path []string
	for _, part := range op.PathParts {
		if p := part.Param; p != nil {
			imps.add("net/url")
			path = append(path, "url.PathEscape("+g.formatParamValue(p.ArgName, p.Type, imps)+")")
		} else {
			path = append(path, fmt.Sprintf("%q", part.Literal))
		}
	}
	pathExpr := strings.Join(path, " + ")
	if op.Response.Kind == ir.ResponseWebSocket {
		return strings.Join([]string{pathExpr, query, headers}, ", "), nil
	}
	fields := []string{"method: " + httpMethodConst(op.Method), "path: " + pathExpr}
	if query != "nil" {
		fields = append(fields, "query: query")
	}
	if headers != "nil" {
		fields = append(fields, "headers: headers")
	}
	switch op.Body.Kind {
	case ir.BodyJSON:
		fields = append(fields, "jsonBody: params.Body")
	case ir.BodyBinary:
		fields = append(fields, "rawBody: params.Body")
	case ir.BodyForm:
		td := g.types[op.Body.Type.Named]
		if td == nil || td.Kind != ir.TypeDefStruct {
			return "", fmt.Errorf("form requires a named object schema")
		}
		imps.add("net/url")
		buf.WriteString("formValues := make(url.Values)\n")
		for _, f := range td.Fields {
			g.emitSet(buf, imps, "formValues", f.JSONName, "params.Body."+f.GoName, f.Type, f.Pointer)
		}
		fields = append(fields, "formBody: formValues")
	}
	return "requestSpec{\n" + strings.Join(fields, ",\n") + ",\n}", nil
}

func (g *generator) emitSet(buf *bytes.Buffer, imps *importSet, target, name, expr string, tr ir.TypeRef, pointer bool) {
	if pointer {
		fmt.Fprintf(buf, "if %s != nil {\n", expr)
		expr = "*" + expr
	}
	fmt.Fprintf(buf, "%s.Set(%q, %s)\n", target, name, g.formatParamValue(expr, tr, imps))
	if pointer {
		buf.WriteString("}\n")
	}
}

func (g *generator) scalarType(tr ir.TypeRef) ir.TypeRef {
	if tr.Kind == ir.TypeRefNamed {
		return g.types[tr.Named].BaseType
	}
	return tr
}

func (g *generator) formatParamValue(expr string, tr ir.TypeRef, imps *importSet) string {
	if tr.Kind == ir.TypeRefNamed {
		tr = g.scalarType(tr)
		switch tr.Primitive {
		case ir.PrimString:
			return "string(" + expr + ")"
		case ir.PrimBool:
			expr = "bool(" + expr + ")"
		case ir.PrimFloat64:
			expr = "float64(" + expr + ")"
		}
	}
	switch tr.Kind {
	case ir.TypeRefPrimitive:
		switch tr.Primitive {
		case ir.PrimString:
			return expr
		case ir.PrimBool:
			imps.add("strconv")
			return fmt.Sprintf("strconv.FormatBool(%s)", expr)
		case ir.PrimInt8, ir.PrimInt16, ir.PrimInt32, ir.PrimInt64:
			imps.add("strconv")
			return fmt.Sprintf("strconv.FormatInt(int64(%s), 10)", expr)
		case ir.PrimUint, ir.PrimUint8, ir.PrimUint16, ir.PrimUint32, ir.PrimUint64:
			imps.add("strconv")
			return fmt.Sprintf("strconv.FormatUint(uint64(%s), 10)", expr)
		case ir.PrimFloat32:
			imps.add("strconv")
			return fmt.Sprintf("strconv.FormatFloat(float64(%s), 'f', -1, 32)", expr)
		case ir.PrimFloat64:
			imps.add("strconv")
			return fmt.Sprintf("strconv.FormatFloat(%s, 'f', -1, 64)", expr)
		case ir.PrimUUID, ir.PrimIP, ir.PrimIPv4, ir.PrimIPv6:
			return strings.TrimPrefix(expr, "*") + ".String()"
		case ir.PrimDateTime:
			imps.add("time")
			return strings.TrimPrefix(expr, "*") + ".Format(time.RFC3339Nano)"
		}
	case ir.TypeRefExternal:
		return strings.TrimPrefix(expr, "*") + ".String()"
	}
	imps.add("fmt")
	return fmt.Sprintf("fmt.Sprint(%s)", expr)
}

func httpMethodConst(method string) string {
	switch method {
	case "GET":
		return "http.MethodGet"
	case "POST":
		return "http.MethodPost"
	case "PUT":
		return "http.MethodPut"
	case "PATCH":
		return "http.MethodPatch"
	case "DELETE":
		return "http.MethodDelete"
	case "HEAD":
		return "http.MethodHead"
	default:
		return fmt.Sprintf("%q", method)
	}
}
