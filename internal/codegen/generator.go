// Package codegen emits formatted Go 1.27 SDK source files from a transformed ir.Spec.
package codegen

import (
	"fmt"

	"github.com/oxidecomputer/oxide.go/internal/config"
	"github.com/oxidecomputer/oxide.go/internal/ir"
)

// GeneratedFile represents one formatted Go source file ready to write to disk.
type GeneratedFile struct {
	Name    string
	Content []byte
}

// Generate renders all Go SDK source files in memory and formats them with go/format.
func Generate(spec *ir.Spec, cfg *config.Config) ([]GeneratedFile, error) {
	g := &generator{
		spec:       spec,
		cfg:        cfg,
		defs:       make(map[string]*ir.TypeDef),
		validators: make(map[string]bool),
	}
	for _, td := range spec.Types {
		g.defs[td.RawName] = td
	}

	var files []GeneratedFile

	typesFile, err := g.emitTypes()
	if err != nil {
		return nil, fmt.Errorf("emit types: %w", err)
	}
	files = append(files, typesFile)

	unionsFile, err := g.emitUnions()
	if err != nil {
		return nil, fmt.Errorf("emit unions: %w", err)
	}
	files = append(files, unionsFile)
	validation, err := g.emitValidation()
	if err != nil {
		return nil, fmt.Errorf("emit validation: %w", err)
	}
	files = append(files, validation)

	versionFile, err := g.emitVersion()
	if err != nil {
		return nil, fmt.Errorf("emit version: %w", err)
	}
	files = append(files, versionFile)

	wireFile, err := g.emitClientServices()
	if err != nil {
		return nil, fmt.Errorf("emit client services: %w", err)
	}
	files = append(files, wireFile)

	serviceFiles, err := g.emitServices()
	if err != nil {
		return nil, fmt.Errorf("emit services: %w", err)
	}
	files = append(files, serviceFiles...)

	return files, nil
}

type generator struct {
	spec       *ir.Spec
	cfg        *config.Config
	defs       map[string]*ir.TypeDef
	validators map[string]bool
}
