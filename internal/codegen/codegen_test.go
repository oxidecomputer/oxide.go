package codegen_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/oxidecomputer/oxide.go/internal/codegen"
	"github.com/oxidecomputer/oxide.go/internal/config"
	"github.com/oxidecomputer/oxide.go/internal/ir"
	"github.com/oxidecomputer/oxide.go/internal/openapi"
	"github.com/oxidecomputer/oxide.go/internal/transform"
)

func TestGenerateIsDeterministicAndMatchesDisk(t *testing.T) {
	cfg, err := config.Load("../../generator.toml")
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	doc, err := openapi.Load(filepath.Join("../..", cfg.Spec))
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}

	runOnce := func() []codegen.GeneratedFile {
		t.Helper()
		spec, err := ir.Build(doc)
		if err != nil {
			t.Fatalf("build ir: %v", err)
		}
		if err := transform.Apply(spec, cfg); err != nil {
			t.Fatalf("transform: %v", err)
		}
		files, err := codegen.Generate(spec, cfg)
		if err != nil {
			t.Fatalf("generate: %v", err)
		}
		return files
	}

	first := runOnce()
	second := runOnce()
	if len(first) != len(second) {
		t.Fatalf("file count mismatch: %d vs %d", len(first), len(second))
	}
	var sawVersionFile bool
	for i := range first {
		if first[i].Name != second[i].Name {
			t.Fatalf("file[%d] name mismatch: %q vs %q", i, first[i].Name, second[i].Name)
		}
		if !bytes.Equal(first[i].Content, second[i].Content) {
			t.Fatalf("non-deterministic output in %s", first[i].Name)
		}
		if first[i].Name == "version_gen.go" {
			sawVersionFile = true
			wantConst := []byte(`const APIVersion = "` + doc.Info.Version + `"`)
			if !bytes.Contains(first[i].Content, wantConst) {
				t.Fatalf("version_gen.go missing %q", wantConst)
			}
		}

		// Confirm checked-in oxide/*_gen.go and oxide/types/*_gen.go stay in sync with generator.
		diskPath := filepath.Join("../../oxide", filepath.FromSlash(first[i].Name))
		diskBytes, err := os.ReadFile(diskPath)
		if err != nil {
			t.Fatalf("read %s: %v", diskPath, err)
		}
		if !bytes.Equal(first[i].Content, diskBytes) {
			t.Fatalf("%s is out of date with generator; run `go generate ./...`", diskPath)
		}
	}
	if !sawVersionFile {
		t.Fatal("expected generator to emit version_gen.go")
	}
	var sawTypesFile, sawUnionsFile bool
	for _, f := range first {
		switch f.Name {
		case "types/types_gen.go":
			sawTypesFile = true
		case "types/unions_gen.go":
			sawUnionsFile = true
		}
	}
	if !sawTypesFile || !sawUnionsFile {
		t.Fatalf("expected types/types_gen.go and types/unions_gen.go, got types=%v unions=%v", sawTypesFile, sawUnionsFile)
	}
}
