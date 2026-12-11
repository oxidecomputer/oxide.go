package codegen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitPaginator(buf *bytes.Buffer, svc *ir.Service, op *ir.Operation, imps *importSet, sig string, names []string) {
	imps.add("iter")
	item := g.clientType(op.Response.PageItem, imps)
	writeDoc(buf, "", fmt.Sprintf("%sAll iterates over the items returned by [%s.%s], starting at params.PageToken. It stops after yielding the first error.", op.GoMethodName, svc.GoTypeName, op.GoMethodName))
	// Each fetch gets a copy so the iterator can be run again from the original token.
	args := append([]string{"ctx"}, names[:len(names)-1]...)
	args = append(args, "p")
	fmt.Fprintf(buf, `func (s *%s) %sAll(%s) iter.Seq2[%s, error] {
    return paginate(ctx, params.PageToken, func(ctx context.Context, pageToken *string) (*Page[%s], error) {
        p := params
        p.PageToken = pageToken
        return s.%s(%s)
    })
}

`, svc.GoTypeName, op.GoMethodName, sig, item, item, op.GoMethodName, strings.Join(args, ", "))
}
