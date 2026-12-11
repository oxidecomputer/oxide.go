package ir

import (
	"fmt"
	"maps"
	"slices"

	"github.com/oxidecomputer/oxide.go/internal/openapi"
)

// Build converts a parsed OpenAPI 3.0.3 document into a normalized IR Spec.
func Build(doc *openapi.Document) (*Spec, error) {
	b := &builder{
		doc:   doc,
		types: make(map[string]*TypeDef),
	}
	return b.build()
}

type builder struct {
	doc   *openapi.Document
	types map[string]*TypeDef
}

func (b *builder) build() (*Spec, error) {
	spec := &Spec{
		Title:       docTitle(b.doc),
		Version:     b.doc.Info.Version,
		Description: b.doc.Info.Description,
	}

	for _, name := range mapKeys(b.doc.Components.Schemas) {
		s := b.doc.Components.Schemas[name]
		td, err := b.buildTypeDef(name, s)
		if err != nil {
			return nil, fmt.Errorf("schema %q: %w", name, err)
		}
		b.types[name] = td
		spec.Types = append(spec.Types, td)
	}

	for _, p := range mapKeys(b.doc.Paths) {
		pi := b.doc.Paths[p]
		if pi == nil {
			return nil, fmt.Errorf("path %q: missing path definition", p)
		}
		if pi.Ref != "" {
			return nil, fmt.Errorf("path %q: unsupported $ref %q", p, pi.Ref)
		}
		for _, mo := range pi.Operations() {
			op, err := b.buildOperation(p, mo.Method, pi.Parameters, mo.Operation)
			if err != nil {
				return nil, fmt.Errorf("operation %s %s (%s): %w", mo.Method, p, mo.Operation.OperationID, err)
			}
			spec.Operations = append(spec.Operations, op)
		}
	}

	return spec, nil
}

func docTitle(doc *openapi.Document) string {
	if doc.Info.Title != "" {
		return doc.Info.Title
	}
	return "API"
}

func mapKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}
