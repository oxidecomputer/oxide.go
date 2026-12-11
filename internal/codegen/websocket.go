package codegen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitWebSocket(buf *bytes.Buffer, svc *ir.Service, op *ir.Operation, imps *importSet, args, names []string) error {
	method := op.GoMethodName + "Request"
	writeDoc(buf, "", fmt.Sprintf("%s builds a WebSocket upgrade request for %s.", method, op.Path))
	fmt.Fprintf(buf, "func (s *%s) %s(%s) (WebSocketRequest, error) {\n", svc.GoTypeName, method, strings.Join(args, ", "))
	req, err := g.emitRequest(buf, op, imps)
	if err != nil {
		return err
	}
	fmt.Fprintf(buf, "return s.client.buildWebSocketRequest(%s)\n}\n\n", req)

	g.writeOpDoc(buf, op, "Provide a dial callback using any WebSocket library (such as coder/websocket or gorilla/websocket).")
	sig := append([]string{"ctx context.Context"}, args...)
	sig = append(sig, "dial func(ctx context.Context, req WebSocketRequest) (Conn, error)")
	fmt.Fprintf(buf, `func (s *%s) %s[Conn any](%s) (Conn, error) {
    req, err := s.%s(%s)
    if err != nil {
        var zero Conn
        return zero, err
    }
    return dial(ctx, req)
}

`, svc.GoTypeName, op.GoMethodName, strings.Join(sig, ", "), method, strings.Join(names, ", "))
	return nil
}
