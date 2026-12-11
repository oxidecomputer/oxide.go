package codegen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitServices() ([]GeneratedFile, error) {
	var files []GeneratedFile
	var walk func(svc *ir.Service) error
	walk = func(svc *ir.Service) error {
		if len(svc.Operations) > 0 {
			f, err := g.emitServiceFile(svc)
			if err != nil {
				return err
			}
			files = append(files, f)
		}
		for _, sub := range svc.Subservices {
			if err := walk(sub); err != nil {
				return err
			}
		}
		return nil
	}
	for _, root := range g.spec.Services {
		if err := walk(root); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func (g *generator) emitServiceFile(svc *ir.Service) (GeneratedFile, error) {
	var buf bytes.Buffer
	imps := newImportSet()

	// Only emit the service struct declaration here if it wasn't emitted as a parent container.
	if len(svc.Subservices) == 0 {
		writeDoc(&buf, "", fmt.Sprintf("%s provides access to the %q Oxide API endpoints.", svc.GoTypeName, svc.Tag))
		fmt.Fprintf(&buf, "type %s struct {\n", svc.GoTypeName)
		buf.WriteString("\tclient *Client\n")
		buf.WriteString("}\n\n")
	}

	for _, op := range svc.Operations {
		g.emitOperation(&buf, svc, op, imps)
	}

	return g.formatFile(svc.FileName, imps, buf.Bytes())
}

func (g *generator) emitOperation(buf *bytes.Buffer, svc *ir.Service, op *ir.Operation, imps *importSet) {
	// 1. Emit Params struct for non-path (query, header, and body) parameters if needed.
	if op.HasParams {
		writeDoc(buf, "", fmt.Sprintf("%s holds query, header, and body parameters for %s.%s.", op.ParamsTypeName, svc.GoTypeName, op.GoMethodName))
		fmt.Fprintf(buf, "type %s struct {\n", op.ParamsTypeName)
		for _, p := range op.Params {
			if p.Location == ir.ParamPath {
				continue
			}
			writeDoc(buf, "\t", p.Description)
			t := g.clientType(p.Type, imps)
			if p.Pointer {
				t = "*" + t
			}
			fmt.Fprintf(buf, "\t%s %s\n", p.GoName, t)
		}
		switch op.Body.Kind {
		case ir.BodyJSON, ir.BodyForm:
			writeDoc(buf, "\t", op.Body.Description)
			fmt.Fprintf(buf, "\tBody %s\n", g.clientType(op.Body.Type, imps))
		case ir.BodyBinary:
			writeDoc(buf, "\t", op.Body.Description)
			imps.add("io")
			buf.WriteString("\tBody io.Reader\n")
		}
		buf.WriteString("}\n\n")
	}

	// 2. WebSocket operations emit both a request builder and a Go 1.27 generic dial hook method.
	if op.Response.Kind == ir.ResponseWebSocket {
		g.emitWebSocketOp(buf, svc, op, imps)
		return
	}

	// 3. Emit primary operation method.
	imps.add("context")
	imps.add("net/http")

	g.writeOpDoc(buf, op)
	sigParts := []string{"ctx context.Context"}
	for _, p := range op.PathParams {
		sigParts = append(sigParts, p.ArgName+" "+g.clientType(p.Type, imps))
	}
	if op.HasParams {
		sigParts = append(sigParts, "params "+op.ParamsTypeName)
	}
	paramSig := strings.Join(sigParts, ", ")

	retSig := g.opReturnSig(op, imps)
	fmt.Fprintf(buf, "func (s *%s) %s(%s) %s {\n", svc.GoTypeName, op.GoMethodName, paramSig, retSig)

	g.emitPathAndQuery(buf, op, imps)

	switch op.Body.Kind {
	case ir.BodyNone:
		g.emitDoCall(buf, op, "nil", "", imps)
	case ir.BodyJSON:
		g.emitDoCall(buf, op, "params.Body", "json", imps)
	case ir.BodyForm:
		g.emitFormEncoding(buf, op, imps)
		g.emitDoCall(buf, op, "formValues", "form", imps)
	case ir.BodyBinary:
		g.emitDoCall(buf, op, "params.Body", "binary", imps)
	}

	buf.WriteString("}\n\n")

	// 4. For paginated endpoints, emit a native Go iter.Seq2[T, error] iterator method.
	if op.Paginated {
		g.emitPaginatorOp(buf, svc, op, imps)
	}
}

func (g *generator) emitWebSocketOp(buf *bytes.Buffer, svc *ir.Service, op *ir.Operation, imps *importSet) {
	imps.add("context")

	reqMethod := op.GoMethodName + "Request"
	var reqSigParts []string
	var reqCallArgs []string
	for _, p := range op.PathParams {
		reqSigParts = append(reqSigParts, p.ArgName+" "+g.clientType(p.Type, imps))
		reqCallArgs = append(reqCallArgs, p.ArgName)
	}
	if op.HasParams {
		reqSigParts = append(reqSigParts, "params "+op.ParamsTypeName)
		reqCallArgs = append(reqCallArgs, "params")
	}

	writeDoc(buf, "", fmt.Sprintf("%s builds an authenticated WebSocket upgrade request for %s.", reqMethod, op.Path))
	fmt.Fprintf(buf, "func (s *%s) %s(%s) (WebSocketRequest, error) {\n", svc.GoTypeName, reqMethod, strings.Join(reqSigParts, ", "))
	g.emitPathAndQuery(buf, op, imps)
	buf.WriteString("\treturn s.client.buildWebSocketRequest(reqPath, query, headers)\n")
	buf.WriteString("}\n\n")

	g.writeOpDoc(buf, op, "Provide a dial callback using any WebSocket library (such as coder/websocket or gorilla/websocket).")
	sigParts := []string{"ctx context.Context"}
	sigParts = append(sigParts, reqSigParts...)
	sigParts = append(sigParts, "dial func(ctx context.Context, req WebSocketRequest) (Conn, error)")
	fmt.Fprintf(buf, "func (s *%s) %s[Conn any](%s) (Conn, error) {\n", svc.GoTypeName, op.GoMethodName, strings.Join(sigParts, ", "))
	buf.WriteString("\tvar zero Conn\n")
	fmt.Fprintf(buf, "\treq, err := s.%s(%s)\n", reqMethod, strings.Join(reqCallArgs, ", "))
	buf.WriteString("\tif err != nil {\n\t\treturn zero, err\n\t}\n")
	buf.WriteString("\treturn dial(ctx, req)\n")
	buf.WriteString("}\n\n")
}

func (g *generator) emitPaginatorOp(buf *bytes.Buffer, svc *ir.Service, op *ir.Operation, imps *importSet) {
	imps.add("iter")
	itemType := g.clientType(op.Response.PageItem, imps)

	sigParts := []string{"ctx context.Context"}
	callArgs := []string{"ctx"}
	for _, p := range op.PathParams {
		sigParts = append(sigParts, p.ArgName+" "+g.clientType(p.Type, imps))
		callArgs = append(callArgs, p.ArgName)
	}
	sigParts = append(sigParts, "params "+op.ParamsTypeName)
	callArgs = append(callArgs, "p")

	writeDoc(buf, "", fmt.Sprintf("%sAll returns an iterator over all pages of %s.", op.GoMethodName, op.GoMethodName))
	fmt.Fprintf(buf, "func (s *%s) %sAll(%s) iter.Seq2[%s, error] {\n",
		svc.GoTypeName, op.GoMethodName, strings.Join(sigParts, ", "), itemType)
	buf.WriteString("\treturn paginate(ctx, func(ctx context.Context, pageToken *string) (*Page[" + itemType + "], error) {\n")
	buf.WriteString("\t\tp := params\n")
	buf.WriteString("\t\tif pageToken != nil {\n")
	buf.WriteString("\t\t\tp.PageToken = pageToken\n")
	buf.WriteString("\t\t}\n")
	fmt.Fprintf(buf, "\t\treturn s.%s(%s)\n", op.GoMethodName, strings.Join(callArgs, ", "))
	buf.WriteString("\t})\n")
	buf.WriteString("}\n\n")
}

func (g *generator) opReturnSig(op *ir.Operation, imps *importSet) string {
	switch op.Response.Kind {
	case ir.ResponseEmpty:
		return "error"
	case ir.ResponseJSON:
		t := g.clientType(op.Response.Type, imps)
		if op.Response.Type.IsReferenceType() {
			return "(" + t + ", error)"
		}
		return "(*" + t + ", error)"
	case ir.ResponsePage:
		return "(*" + g.clientType(op.Response.Type, imps) + ", error)"
	case ir.ResponseRaw:
		return "(*RawResponse, error)"
	case ir.ResponseRedirect:
		return "(*RedirectResponse, error)"
	default:
		return "error"
	}
}

func (g *generator) emitPathAndQuery(buf *bytes.Buffer, op *ir.Operation, imps *importSet) {
	// Path construction.
	pathParams := make(map[string]*ir.Param, len(op.PathParams))
	for _, p := range op.PathParams {
		pathParams[p.RawName] = p
	}
	var queryParams []*ir.Param
	var headerParams []*ir.Param
	for _, p := range op.Params {
		switch p.Location {
		case ir.ParamQuery:
			queryParams = append(queryParams, p)
		case ir.ParamHeader:
			headerParams = append(headerParams, p)
		}
	}

	if len(pathParams) == 0 {
		fmt.Fprintf(buf, "\treqPath := %q\n", op.Path)
	} else {
		imps.add("net/url")
		expr := buildPathExpr(op.Path, pathParams, imps)
		fmt.Fprintf(buf, "\treqPath := %s\n", expr)
	}

	// Query construction.
	if len(queryParams) == 0 {
		buf.WriteString("\tvar query url.Values\n")
		imps.add("net/url")
	} else {
		imps.add("net/url")
		buf.WriteString("\tquery := make(url.Values)\n")
		for _, p := range queryParams {
			if p.Pointer {
				fmt.Fprintf(buf, "\tif params.%s != nil {\n", p.GoName)
				fmt.Fprintf(buf, "\t\tquery.Set(%q, %s)\n", p.RawName, formatParamValue("*params."+p.GoName, p.Type, imps))
				buf.WriteString("\t}\n")
			} else {
				fmt.Fprintf(buf, "\tquery.Set(%q, %s)\n", p.RawName, formatParamValue("params."+p.GoName, p.Type, imps))
			}
		}
	}

	// Header construction.
	if len(headerParams) == 0 {
		buf.WriteString("\tvar headers http.Header\n")
		imps.add("net/http")
	} else {
		imps.add("net/http")
		buf.WriteString("\theaders := make(http.Header)\n")
		for _, p := range headerParams {
			if p.Pointer {
				fmt.Fprintf(buf, "\tif params.%s != nil {\n", p.GoName)
				fmt.Fprintf(buf, "\t\theaders.Set(%q, %s)\n", p.RawName, formatParamValue("*params."+p.GoName, p.Type, imps))
				buf.WriteString("\t}\n")
			} else {
				fmt.Fprintf(buf, "\theaders.Set(%q, %s)\n", p.RawName, formatParamValue("params."+p.GoName, p.Type, imps))
			}
		}
	}
}

func (g *generator) emitFormEncoding(buf *bytes.Buffer, op *ir.Operation, imps *importSet) {
	imps.add("net/url")
	buf.WriteString("\tformValues := make(url.Values)\n")
	if op.Body.Type.Kind == ir.TypeRefNamed {
		if td, ok := g.types[op.Body.Type.Named]; ok && td.Kind == ir.TypeDefStruct {
			for _, f := range td.Fields {
				if f.Pointer {
					fmt.Fprintf(buf, "\tif params.Body.%s != nil {\n", f.GoName)
					fmt.Fprintf(buf, "\t\tformValues.Set(%q, %s)\n", f.JSONName, formatParamValue("*params.Body."+f.GoName, f.Type, imps))
					buf.WriteString("\t}\n")
				} else {
					fmt.Fprintf(buf, "\tformValues.Set(%q, %s)\n", f.JSONName, formatParamValue("params.Body."+f.GoName, f.Type, imps))
				}
			}
		}
	}
}

func (g *generator) emitDoCall(buf *bytes.Buffer, op *ir.Operation, bodyExpr, bodyMode string, imps *importSet) {
	methodConst := httpMethodConst(op.Method)
	reqCall := fmt.Sprintf("requestSpec{method: %s, path: reqPath, query: query, headers: headers", methodConst)
	switch bodyMode {
	case "json":
		reqCall += ", jsonBody: " + bodyExpr
	case "form":
		reqCall += ", formBody: " + bodyExpr
	case "binary":
		reqCall += ", rawBody: " + bodyExpr
	}
	reqCall += "}"

	switch op.Response.Kind {
	case ir.ResponseEmpty:
		fmt.Fprintf(buf, "\treturn s.client.doEmpty(ctx, %s)\n", reqCall)
	case ir.ResponseJSON:
		t := g.clientType(op.Response.Type, imps)
		if op.Response.Type.IsReferenceType() {
			fmt.Fprintf(buf, "\tvar out %s\n", t)
			fmt.Fprintf(buf, "\tif err := s.client.doJSON(ctx, %s, &out); err != nil {\n\t\treturn nil, err\n\t}\n", reqCall)
			buf.WriteString("\treturn out, nil\n")
		} else {
			fmt.Fprintf(buf, "\tvar out %s\n", t)
			fmt.Fprintf(buf, "\tif err := s.client.doJSON(ctx, %s, &out); err != nil {\n\t\treturn nil, err\n\t}\n", reqCall)
			buf.WriteString("\treturn &out, nil\n")
		}
	case ir.ResponsePage:
		t := g.clientType(op.Response.Type, imps)
		fmt.Fprintf(buf, "\tvar out %s\n", t)
		fmt.Fprintf(buf, "\tif err := s.client.doJSON(ctx, %s, &out); err != nil {\n\t\treturn nil, err\n\t}\n", reqCall)
		buf.WriteString("\treturn &out, nil\n")
	case ir.ResponseRaw:
		fmt.Fprintf(buf, "\treturn s.client.doRaw(ctx, %s)\n", reqCall)
	case ir.ResponseRedirect:
		fmt.Fprintf(buf, "\treturn s.client.doRedirect(ctx, %s)\n", reqCall)
	}
}

// writeOpDoc writes an operation's doc comment. The first sentence starts with
// the method name and turns the imperative OpenAPI summary ("Create instance")
// into a description ("Create creates instance."), as Go doc comments expect.
// The OpenAPI description, extra notes, and any deprecation notice follow as
// separate paragraphs.
func (g *generator) writeOpDoc(buf *bytes.Buffer, op *ir.Operation, extra ...string) {
	paragraphs := []string{opDocSentence(op)}
	if op.Description != "" && op.Description != op.Summary {
		paragraphs = append(paragraphs, op.Description)
	}
	paragraphs = append(paragraphs, extra...)
	if op.Deprecated {
		paragraphs = append(paragraphs, "Deprecated: this endpoint is marked deprecated in the OpenAPI specification.")
	}
	writeDoc(buf, "", strings.Join(paragraphs, "\n\n"))
}

func opDocSentence(op *ir.Operation) string {
	summary := strings.TrimSpace(op.Summary)
	verb, rest, _ := strings.Cut(summary, " ")
	if verb == "" {
		return fmt.Sprintf("%s calls %s %s.", op.GoMethodName, op.Method, op.Path)
	}
	sentence := op.GoMethodName + " " + thirdPerson(strings.ToLower(verb))
	if rest != "" {
		sentence += " " + rest
	}
	if !strings.HasSuffix(sentence, ".") {
		sentence += "."
	}
	return sentence
}

// thirdPerson conjugates an imperative English verb ("fetch") into its
// third-person singular form ("fetches").
func thirdPerson(verb string) string {
	switch {
	case strings.HasSuffix(verb, "s"), strings.HasSuffix(verb, "sh"), strings.HasSuffix(verb, "ch"),
		strings.HasSuffix(verb, "x"), strings.HasSuffix(verb, "z"):
		return verb + "es"
	case len(verb) > 1 && strings.HasSuffix(verb, "y") && !strings.ContainsRune("aeiou", rune(verb[len(verb)-2])):
		return verb[:len(verb)-1] + "ies"
	default:
		return verb + "s"
	}
}

func buildPathExpr(tmpl string, pathParams map[string]*ir.Param, imps *importSet) string {
	var parts []string
	rest := tmpl
	for {
		open := strings.IndexByte(rest, '{')
		if open == -1 {
			if rest != "" {
				parts = append(parts, fmt.Sprintf("%q", rest))
			}
			break
		}
		if open > 0 {
			parts = append(parts, fmt.Sprintf("%q", rest[:open]))
		}
		closeIdx := strings.IndexByte(rest[open:], '}')
		if closeIdx == -1 {
			parts = append(parts, fmt.Sprintf("%q", rest[open:]))
			break
		}
		paramName := rest[open+1 : open+closeIdx]
		if p, ok := pathParams[paramName]; ok {
			val := formatParamValue(p.ArgName, p.Type, imps)
			parts = append(parts, fmt.Sprintf("url.PathEscape(%s)", val))
		} else {
			parts = append(parts, fmt.Sprintf("%q", rest[open:open+closeIdx+1]))
		}
		rest = rest[open+closeIdx+1:]
	}
	return strings.Join(parts, " + ")
}

func formatParamValue(expr string, tr ir.TypeRef, imps *importSet) string {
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
			return fmt.Sprintf("(%s).String()", expr)
		case ir.PrimDateTime:
			imps.add("time")
			return fmt.Sprintf("(%s).Format(time.RFC3339Nano)", expr)
		default:
			imps.add("fmt")
			return fmt.Sprintf("fmt.Sprint(%s)", expr)
		}
	case ir.TypeRefExternal:
		return fmt.Sprintf("(%s).String()", expr)
	case ir.TypeRefNamed:
		// Named scalars & string enums convert cleanly via formatParamValue on underlying type or fmt.Sprint.
		// Using formatValue helper keeps generated code concise for any string/int/uuid named scalar.
		return fmt.Sprintf("formatValue(%s)", expr)
	default:
		return fmt.Sprintf("formatValue(%s)", expr)
	}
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
