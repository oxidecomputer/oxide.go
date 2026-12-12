package codegen

import (
	"bytes"
	"fmt"
	"go/format"
	"maps"
	"path"
	"slices"
	"strings"
)

type importSet struct {
	byPath map[string]string // path -> alias ("" for default)
	err    error
}

func newImportSet() *importSet {
	return &importSet{byPath: make(map[string]string)}
}

func (s *importSet) add(pkg string) {
	s.addAlias("", pkg)
}

func (s *importSet) addAlias(alias, pkg string) {
	if pkg == "" || s.err != nil {
		return
	}
	if prev, exists := s.byPath[pkg]; exists && prev != alias {
		s.err = fmt.Errorf("conflicting aliases for %q: %q and %q", pkg, prev, alias)
	}
	s.byPath[pkg] = alias
}

func (s *importSet) writeTo(buf *bytes.Buffer) error {
	if s.err != nil {
		return s.err
	}
	if len(s.byPath) == 0 {
		return nil
	}
	var std, other []string
	seen := make(map[string]string)
	for _, pkg := range slices.Sorted(maps.Keys(s.byPath)) {
		line := fmt.Sprintf("%q", pkg)
		alias := s.byPath[pkg]
		if alias != "" {
			line = alias + " " + line
		} else {
			alias = path.Base(pkg)
		}
		if prev, exists := seen[alias]; exists {
			return fmt.Errorf("import name %q conflicts between %q and %q", alias, prev, pkg)
		}
		seen[alias] = pkg
		first, _, _ := strings.Cut(pkg, "/")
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
	return nil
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

	if err := imports.writeTo(&buf); err != nil {
		return GeneratedFile{}, fmt.Errorf("%s: %w", name, err)
	}
	buf.Write(body)

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return GeneratedFile{}, fmt.Errorf("gofmt %s: %w\n--- source ---\n%s", name, err, buf.String())
	}
	return GeneratedFile{Name: name, Content: formatted}, nil
}
