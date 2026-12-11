package codegen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitOperation(buf *bytes.Buffer, svc *ir.Service, op *ir.Operation, imps *importSet) error {
	imps.add("context")
	var args, names []string
	for _, p := range op.PathParams {
		args = append(args, p.ArgName+" "+g.clientType(p.Type, imps))
		names = append(names, p.ArgName)
	}
	if op.HasParams {
		g.emitParams(buf, svc, op, imps)
		args = append(args, "params "+op.ParamsTypeName)
		names = append(names, "params")
	}
	if op.Response.Kind == ir.ResponseWebSocket {
		return g.emitWebSocket(buf, svc, op, imps, args, names)
	}

	imps.add("net/http")
	sig := strings.Join(append([]string{"ctx context.Context"}, args...), ", ")
	var notes []string
	if op.Paginated {
		notes = append(notes, fmt.Sprintf("To iterate over all items, use [%s.%sAll].", svc.GoTypeName, op.GoMethodName))
	}
	if op.Response.Kind == ir.ResponseRaw {
		notes = append(notes, "The caller must close the response body.")
	}
	g.writeOpDoc(buf, op, notes...)
	fmt.Fprintf(buf, "func (s *%s) %s(%s) %s {\n", svc.GoTypeName, op.GoMethodName, sig, g.opReturnSig(op, imps))
	req, err := g.emitRequest(buf, op, imps)
	if err != nil {
		return err
	}
	switch op.Response.Kind {
	case ir.ResponseEmpty:
		fmt.Fprintf(buf, "return s.client.doEmpty(ctx, %s)\n", req)
	case ir.ResponseRaw:
		fmt.Fprintf(buf, "return s.client.doRaw(ctx, %s)\n", req)
	case ir.ResponseRedirect:
		fmt.Fprintf(buf, "return s.client.doRedirect(ctx, %s)\n", req)
	case ir.ResponseJSON, ir.ResponsePage:
		result := "&out"
		if op.Response.Type.IsReferenceType() {
			result = "out"
		}
		fmt.Fprintf(buf, `var out %s
if err := s.client.doJSON(ctx, %s, &out); err != nil {
    return nil, err
}
return %s, nil
`, g.clientType(op.Response.Type, imps), req, result)
	default:
		return fmt.Errorf("unsupported response kind %q", op.Response.Kind)
	}
	buf.WriteString("}\n\n")
	if op.Paginated {
		g.emitPaginator(buf, svc, op, imps, sig, names)
	}
	return nil
}

func (g *generator) emitParams(buf *bytes.Buffer, svc *ir.Service, op *ir.Operation, imps *importSet) {
	writeDoc(buf, "", fmt.Sprintf("%s holds the parameters for [%s.%s].", op.ParamsTypeName, svc.GoTypeName, op.GoMethodName))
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
