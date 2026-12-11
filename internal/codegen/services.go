package codegen

import (
	"bytes"
	"fmt"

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
		if err := g.emitOperation(&buf, svc, op, imps); err != nil {
			return GeneratedFile{}, fmt.Errorf("operation %s: %w", op.OperationID, err)
		}
	}

	return g.formatFile(svc.FileName, imps, buf.Bytes())
}
