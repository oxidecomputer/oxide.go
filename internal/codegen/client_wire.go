package codegen

import (
	"bytes"
	"fmt"

	"github.com/oxidecomputer/oxide.go/internal/ir"
)

func (g *generator) emitVersion() (GeneratedFile, error) {
	var buf bytes.Buffer
	imps := newImportSet()

	buf.WriteString("// APIVersion is the OpenAPI specification version that this SDK was generated\n")
	buf.WriteString("// from. Client sends it in the API-Version header on every request.\n")
	fmt.Fprintf(&buf, "const APIVersion = %q\n", g.spec.Version)

	return g.formatFile("version_gen.go", imps, buf.Bytes())
}

func (g *generator) emitClientServices() (GeneratedFile, error) {
	var buf bytes.Buffer
	imps := newImportSet()

	// Embedded field group on Client so hand-written client.go stays clean.
	writeDoc(&buf, "", "clientServices holds the generated top-level API service fields embedded in Client.")
	buf.WriteString("type clientServices struct {\n")
	for _, svc := range g.spec.Services {
		fmt.Fprintf(&buf, "\t%s *%s\n", svc.FieldName, svc.GoTypeName)
	}
	buf.WriteString("}\n\n")

	// Emit parent container structs (e.g. SystemService) that hold subservices.
	for _, svc := range g.spec.Services {
		g.emitParentServiceStructs(&buf, svc)
	}

	// Wire every service and subservice onto Client.
	buf.WriteString("func (c *Client) initServices() {\n")
	for _, svc := range g.spec.Services {
		g.emitServiceInit(&buf, "c."+svc.FieldName, svc, "\t")
	}
	buf.WriteString("}\n")

	return g.formatFile("client_services_gen.go", imps, buf.Bytes())
}

func (g *generator) emitParentServiceStructs(buf *bytes.Buffer, svc *ir.Service) {
	if len(svc.Subservices) == 0 {
		return
	}
	// If a parent service has subservices (like SystemService), define its struct here.
	// If it also had direct operations, they would attach to the same struct.
	writeDoc(buf, "", fmt.Sprintf("%s groups nested %s API services.", svc.GoTypeName, svc.Segment))
	fmt.Fprintf(buf, "type %s struct {\n", svc.GoTypeName)
	if len(svc.Operations) > 0 {
		buf.WriteString("\tclient *Client\n")
	}
	for _, sub := range svc.Subservices {
		fmt.Fprintf(buf, "\t%s *%s\n", sub.FieldName, sub.GoTypeName)
	}
	buf.WriteString("}\n\n")

	for _, sub := range svc.Subservices {
		g.emitParentServiceStructs(buf, sub)
	}
}

func (g *generator) emitServiceInit(buf *bytes.Buffer, target string, svc *ir.Service, indent string) {
	if len(svc.Subservices) == 0 {
		fmt.Fprintf(buf, "%s%s = &%s{client: c}\n", indent, target, svc.GoTypeName)
		return
	}
	fmt.Fprintf(buf, "%s%s = &%s{\n", indent, target, svc.GoTypeName)
	if len(svc.Operations) > 0 {
		fmt.Fprintf(buf, "%s\tclient: c,\n", indent)
	}
	for _, sub := range svc.Subservices {
		g.emitServiceInitField(buf, sub, indent+"\t")
	}
	fmt.Fprintf(buf, "%s}\n", indent)
}

func (g *generator) emitServiceInitField(buf *bytes.Buffer, svc *ir.Service, indent string) {
	if len(svc.Subservices) == 0 {
		fmt.Fprintf(buf, "%s%s: &%s{client: c},\n", indent, svc.FieldName, svc.GoTypeName)
		return
	}
	fmt.Fprintf(buf, "%s%s: &%s{\n", indent, svc.FieldName, svc.GoTypeName)
	if len(svc.Operations) > 0 {
		fmt.Fprintf(buf, "%s\tclient: c,\n", indent)
	}
	for _, sub := range svc.Subservices {
		g.emitServiceInitField(buf, sub, indent+"\t")
	}
	fmt.Fprintf(buf, "%s},\n", indent)
}
