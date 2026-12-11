package codegen

import (
	"bytes"
	"fmt"
	"go/format"
	"maps"
	"slices"
	"strings"
)

type importSet struct {
	byPath map[string]string // path -> alias ("" for default)
}

func newImportSet() *importSet {
	return &importSet{byPath: make(map[string]string)}
}

func (s *importSet) add(path string) {
	if path == "" {
		return
	}
	if _, exists := s.byPath[path]; !exists {
		s.byPath[path] = ""
	}
}

func (s *importSet) addAlias(alias, path string) {
	if path == "" {
		return
	}
	s.byPath[path] = alias
}

func (s *importSet) writeTo(buf *bytes.Buffer) {
	if len(s.byPath) == 0 {
		return
	}
	var std, other []string
	for _, path := range slices.Sorted(maps.Keys(s.byPath)) {
		line := fmt.Sprintf("%q", path)
		if alias := s.byPath[path]; alias != "" {
			line = alias + " " + line
		}
		first, _, _ := strings.Cut(path, "/")
		if strings.Contains(first, ".") {
			other = append(other, line)
		} else {
			std = append(std, line)
		}
	}
	if len(std) > 0 && len(other) > 0 {
		std = append(std, "")
	}
	fmt.Fprintf(buf, "import (\n%s\n)\n\n", strings.Join(append(std, other...), "\n"))
}

func (g *generator) formatFile(name string, imports *importSet, body []byte) (GeneratedFile, error) {
	return g.formatPackageFile(g.cfg.Package, name, imports, body)
}

func (g *generator) formatTypesFile(name string, imports *importSet, body []byte) (GeneratedFile, error) {
	return g.formatPackageFile(g.cfg.TypesPackage, g.cfg.TypesPackage+"/"+name, imports, body)
}

func (g *generator) formatPackageFile(pkgName, name string, imports *importSet, body []byte) (GeneratedFile, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, generatedPrefix+"%s (%s). DO NOT EDIT.\n\n", g.spec.Title, g.spec.Version)
	fmt.Fprintf(&buf, "package %s\n\n", pkgName)

	imports.writeTo(&buf)
	buf.Write(body)

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return GeneratedFile{}, fmt.Errorf("gofmt %s: %w\n--- source ---\n%s", name, err, buf.String())
	}
	return GeneratedFile{Name: name, Content: formatted}, nil
}
