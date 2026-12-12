package codegen

import (
	"bytes"
	"fmt"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitOperation(buf *bytes.Buffer, svc *ir.Service, op *ir.Operation, imps *importSet) error {
	imps.add("context")
	sig := "ctx context.Context"
	if op.HasParams {
		g.emitParams(buf, svc, op, imps)
		g.emitParamsValidation(buf, op, imps)
		sig += ", params " + op.ParamsTypeName
	}
	if op.Response.Kind == ir.ResponseWebSocket {
		g.emitWebSocket(buf, svc, op, imps, sig)
		return nil
	}

	imps.add("net/http")
	var notes []string
	if op.PageToken != nil {
		notes = append(notes, fmt.Sprintf("To iterate over all items, use [%s.%sAll].", svc.GoTypeName, op.GoMethodName))
	}
	if op.Response.Kind == ir.ResponseRaw {
		notes = append(notes, "The caller must close the response body.")
	}
	g.writeOpDoc(buf, op, notes...)
	fmt.Fprintf(buf, "func (s *%s) %s(%s) %s {\n", svc.GoTypeName, op.GoMethodName, sig, g.opReturnSig(op, imps))
	req := emitRequest(buf, op, imps)
	switch op.Response.Kind {
	case ir.ResponseEmpty:
		fmt.Fprintf(buf, "return s.client.doEmpty(ctx, %s)\n", req)
	case ir.ResponseRaw:
		fmt.Fprintf(buf, "return s.client.doRaw(ctx, %s)\n", req)
	case ir.ResponseRedirect:
		fmt.Fprintf(buf, "return s.client.doRedirect(ctx, %s)\n", req)
	case ir.ResponseJSON, ir.ResponsePage:
		result := "&out"
		if !op.Response.Pointer {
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
	if op.PageToken != nil {
		g.emitPaginator(buf, svc, op, imps, sig)
	}
	return nil
}

func (g *generator) emitParams(buf *bytes.Buffer, svc *ir.Service, op *ir.Operation, imps *importSet) {
	writeDoc(buf, "", fmt.Sprintf("%s holds the parameters for [%s.%s].", op.ParamsTypeName, svc.GoTypeName, op.GoMethodName))
	fmt.Fprintf(buf, "type %s struct {\n", op.ParamsTypeName)
	for _, p := range op.Params {
		doc := p.Description
		if p.Required {
			doc = "Required. " + doc
		} else if p.OmitEmpty {
			doc = "Omitted when empty. " + doc
		}
		writeDoc(buf, "\t", doc)
		t := g.clientType(p.Type, imps)
		if p.Pointer {
			t = "*" + t
		}
		fmt.Fprintf(buf, "\t%s %s\n", p.GoName, t)
	}
	switch op.Body.Kind {
	case ir.BodyJSON, ir.BodyForm:
		writeDoc(buf, "\t", op.Body.Description)
		t := g.clientType(op.Body.Type, imps)
		if op.Body.Pointer {
			t = "*" + t
		}
		fmt.Fprintf(buf, "\tBody %s\n", t)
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
	case ir.ResponseJSON, ir.ResponsePage:
		t := g.clientType(op.Response.Type, imps)
		if op.Response.Pointer {
			t = "*" + t
		}
		return "(" + t + ", error)"
	case ir.ResponseRaw:
		return "(*RawResponse, error)"
	case ir.ResponseRedirect:
		return "(*RedirectResponse, error)"
	default:
		return "error"
	}
}
