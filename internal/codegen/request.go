package codegen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

// emitRequest writes only the parameter collections the operation uses.
func emitRequest(buf *bytes.Buffer, op *ir.Operation, imps *importSet) string {
	failure := "nil, "
	switch op.Response.Kind {
	case ir.ResponseEmpty:
		failure = ""
	case ir.ResponseWebSocket:
		failure = "WebSocketRequest{}, "
	}
	if op.HasParams {
		fmt.Fprintf(buf, "if err := params.Validate(); err != nil {\nreturn %serr\n}\n", failure)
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
		if p.OmitEmpty {
			fmt.Fprintf(buf, "if params.%s != \"\" {\n", p.GoName)
		}
		emitSet(buf, imps, target, p.RawName, "params."+p.GoName, p.Type, p.Pointer)
		if p.OmitEmpty {
			buf.WriteString("}\n")
		}
	}
	var path []string
	for _, segment := range op.PathSegments {
		var parts []string
		for _, part := range segment {
			if p := part.Param; p != nil {
				parts = append(parts, formatParamValue("params."+p.GoName, p.Type, false, imps))
			} else {
				parts = append(parts, fmt.Sprintf("%q", part.Literal))
			}
		}
		path = append(path, strings.Join(parts, " + "))
	}
	pathExpr := "[]string{" + strings.Join(path, ", ") + "}"
	if op.Response.Kind == ir.ResponseWebSocket {
		return strings.Join([]string{pathExpr, query, headers}, ", ")
	}
	fields := []string{"method: " + httpMethodConst(op.Method), "path: " + pathExpr}
	if len(op.Response.StatusCodes) > 0 {
		fields = append(fields, fmt.Sprintf("statusCodes: %#v", op.Response.StatusCodes))
	}
	if query != "nil" {
		fields = append(fields, "query: query")
	}
	if headers != "nil" {
		fields = append(fields, "headers: headers")
	}
	switch op.Body.Kind {
	case ir.BodyJSON:
		if op.Body.Required {
			fields = append(fields, "jsonBody: params.Body")
		} else {
			// A typed nil in requestSpec.jsonBody would send JSON null.
			buf.WriteString("var body any\nif params.Body != nil {body = params.Body}\n")
			fields = append(fields, "jsonBody: body")
		}
	case ir.BodyBinary:
		fields = append(fields, "rawBody: params.Body")
	case ir.BodyForm:
		imps.add("net/url")
		if op.Body.Required {
			buf.WriteString("formValues := make(url.Values)\n")
		} else {
			buf.WriteString("var formValues url.Values\nif params.Body != nil {\nformValues = make(url.Values)\n")
		}
		for _, f := range op.Body.FormFields {
			emitSet(buf, imps, "formValues", f.JSONName, "params.Body."+f.GoName, f.Type, f.Pointer)
		}
		if !op.Body.Required {
			buf.WriteString("}\n")
		}
		fields = append(fields, "formBody: formValues")
	}
	return "requestSpec{\n" + strings.Join(fields, ",\n") + ",\n}"
}

func emitSet(buf *bytes.Buffer, imps *importSet, target, name, expr string, tr ir.TypeRef, pointer bool) {
	if pointer {
		fmt.Fprintf(buf, "if %s != nil {\n", expr)
	}
	fmt.Fprintf(buf, "%s.Set(%q, %s)\n", target, name, formatParamValue(expr, tr, pointer, imps))
	if pointer {
		buf.WriteString("}\n")
	}
}

func formatParamValue(expr string, tr ir.TypeRef, pointer bool, imps *importSet) string {
	// Method calls work on both pointers and values.
	switch tr.Primitive {
	case ir.PrimUUID, ir.PrimIP, ir.PrimIPv4, ir.PrimIPv6:
		return expr + ".String()"
	case ir.PrimDateTime:
		imps.add("time")
		return expr + ".Format(time.RFC3339Nano)"
	}
	if pointer {
		expr = "*" + expr
	}
	if tr.Kind == ir.TypeRefNamed {
		switch tr.Primitive {
		case ir.PrimString:
			return "string(" + expr + ")"
		case ir.PrimBool:
			expr = "bool(" + expr + ")"
		case ir.PrimFloat64:
			expr = "float64(" + expr + ")"
		}
	}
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
