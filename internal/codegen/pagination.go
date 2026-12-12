package codegen

import (
	"bytes"
	"fmt"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitPaginator(buf *bytes.Buffer, svc *ir.Service, op *ir.Operation, imps *importSet, sig string) {
	imps.add("iter")
	item := g.clientType(op.Response.PageItem, imps)
	token := op.PageToken.GoName
	writeDoc(buf, "", fmt.Sprintf("%sAll iterates over the items returned by [%s.%s], starting at params.%s. It stops after yielding the first error.", op.GoMethodName, svc.GoTypeName, op.GoMethodName, token))
	// Each fetch gets a copy so the iterator can be run again from the original token.
	fmt.Fprintf(buf, "func (s *%s) %sAll(%s) iter.Seq2[%s, error] {\n", svc.GoTypeName, op.GoMethodName, sig, item)
	fmt.Fprintf(buf, "return paginate(ctx, params.%s, func(ctx context.Context, pageToken *string) (*Page[%s], error) {\n", token, item)
	buf.WriteString("p := params\n")
	fmt.Fprintf(buf, "p.%s = pageToken\n", token)
	fmt.Fprintf(buf, "return s.%s(ctx, p)\n", op.GoMethodName)
	buf.WriteString("})\n}\n\n")
}
