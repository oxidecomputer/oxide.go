// Command oxidegen manages the Oxide OpenAPI specification and generates the
// idiomatic Go SDK in package oxide from generator.toml.
//
// Usage:
//
//	oxidegen generate [-config generator.toml] [-spec path] [-out dir]
//	oxidegen fetch    [-config generator.toml] [-rev ref] [-spec path] [-generate]
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/oxidecomputer/oxide.go/internal/atomicfile"
	"github.com/oxidecomputer/oxide.go/internal/codegen"
	"github.com/oxidecomputer/oxide.go/internal/config"
	"github.com/oxidecomputer/oxide.go/internal/ir"
	"github.com/oxidecomputer/oxide.go/internal/openapi"
	"github.com/oxidecomputer/oxide.go/internal/transform"
)

func main() {
	if err := dispatch(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "oxidegen: %v\n", err)
		os.Exit(1)
	}
}

func dispatch(args []string) error {
	if len(args) == 0 {
		return runGenerate(nil)
	}
	switch args[0] {
	case "generate":
		return runGenerate(args[1:])
	case "fetch":
		return runFetch(args[1:])
	case "help", "-h", "--help":
		printUsage(os.Stdout)
		return nil
	default:
		// Support legacy flag-only invocation such as `oxidegen -config ../generator.toml`.
		if strings.HasPrefix(args[0], "-") {
			return runGenerate(args)
		}
		printUsage(os.Stderr)
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `Usage:
  oxidegen generate [-config generator.toml] [-spec path] [-out dir]
  oxidegen fetch    [-config generator.toml] [-rev ref] [-spec path] [-generate]

Subcommands:
  generate   Generate the Go SDK from the local OpenAPI specification (default)
  fetch      Fetch the OpenAPI specification from oxidecomputer/omicron at a
             revision (commit SHA, branch, or tag; defaults to "main") and
             overwrite the local spec
`)
}

func runGenerate(args []string) error {
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	configPath := fs.String("config", "generator.toml", "path to generator TOML config file")
	specOverride := fs.String("spec", "", "override path to OpenAPI JSON document")
	outOverride := fs.String("out", "", "override output directory for generated Go files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	baseDir := filepath.Dir(*configPath)
	specPath := resolvePath(baseDir, cfg.Spec, *specOverride)
	outDir := resolvePath(baseDir, cfg.OutputDir, *outOverride)

	return generateSDK(cfg, specPath, outDir)
}

func runFetch(args []string) error {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	configPath := fs.String("config", "generator.toml", "path to generator TOML config file")
	revFlag := fs.String("rev", "main", "omicron git revision (commit SHA, branch, or tag)")
	specOverride := fs.String("spec", "", "override destination path for downloaded OpenAPI JSON document")
	alsoGenerate := fs.Bool("generate", false, "regenerate the SDK after fetching the specification")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	rev := strings.TrimSpace(*revFlag)
	if rev == "" {
		return fmt.Errorf("-rev must not be empty")
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	baseDir := filepath.Dir(*configPath)
	specPath := resolvePath(baseDir, cfg.Spec, *specOverride)

	fetcher := openapi.NewFetcher()
	res, err := fetcher.Fetch(context.Background(), openapi.FetchOptions{
		Repository: cfg.Omicron.Repository,
		Revision:   rev,
		SpecDir:    cfg.Omicron.SpecDir,
		LatestFile: cfg.Omicron.LatestFile,
	})
	if err != nil {
		return err
	}

	if err := atomicfile.Write(specPath, res.Data, 0o644); err != nil {
		return fmt.Errorf("write spec %q: %w", specPath, err)
	}

	if !res.ResolvedFromAPI && res.RequestedRevision == res.ResolvedRevision {
		fmt.Fprintf(os.Stderr, "oxidegen: note: could not resolve %q to a full commit SHA via GitHub API\n", res.RequestedRevision)
	}
	fmt.Printf("oxidegen: fetched %s (API version %s) at %s -> %s\n",
		res.SourceFilename, res.APIVersion, res.ResolvedRevision, specPath)

	if *alsoGenerate {
		outDir := resolvePath(baseDir, cfg.OutputDir, "")
		return generateSDK(cfg, specPath, outDir)
	}
	return nil
}

func generateSDK(cfg *config.Config, specPath, outDir string) error {
	doc, err := openapi.Load(specPath)
	if err != nil {
		return err
	}

	spec, err := ir.Build(doc)
	if err != nil {
		return fmt.Errorf("build ir: %w", err)
	}

	if err := transform.Apply(spec, cfg); err != nil {
		return fmt.Errorf("transform ir: %w", err)
	}

	files, err := codegen.Generate(spec, cfg)
	if err != nil {
		return fmt.Errorf("generate code: %w", err)
	}

	if err := codegen.WriteFiles(outDir, files); err != nil {
		return fmt.Errorf("write files: %w", err)
	}

	fmt.Printf("oxidegen: generated %d files (%d types, %d operations) into %s\n",
		len(files), len(spec.Types), len(spec.Operations), outDir)
	return nil
}

func resolvePath(baseDir, configured, override string) string {
	if override != "" {
		return override
	}
	if filepath.IsAbs(configured) {
		return configured
	}
	return filepath.Join(baseDir, configured)
}
