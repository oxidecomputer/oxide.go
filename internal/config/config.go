// Package config loads and validates the SDK generator configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config defines transformation and code generation rules applied to the IR.
type Config struct {
	Spec                 string                  `toml:"spec"`
	Package              string                  `toml:"package"`
	OutputDir            string                  `toml:"output_dir"`
	TypesPackage         string                  `toml:"types_package"`
	TypesImport          string                  `toml:"types_import"`
	Omicron              OmicronConfig           `toml:"omicron"`
	OmitEmptyParams      bool                    `toml:"omit_empty_params"`
	CollapseResultsPages bool                    `toml:"collapse_results_pages"`
	UnknownVariantSuffix string                  `toml:"unknown_variant_suffix"`
	Initialisms          []string                `toml:"initialisms"`
	Renames              map[string]string       `toml:"renames"`
	TypeOverrides        map[string]TypeOverride `toml:"type_overrides"`
	Services             map[string]ServiceRule  `toml:"services"`
}

// HasSeparateTypesPackage reports whether OpenAPI schema types are emitted into
// a separate Go package from the client and services.
func (c *Config) HasSeparateTypesPackage() bool {
	return c.TypesPackage != "" && c.TypesPackage != c.Package
}

// OmicronConfig configures fetching the upstream OpenAPI document from
// oxidecomputer/omicron.
type OmicronConfig struct {
	Repository string `toml:"repository"`
	SpecDir    string `toml:"spec_dir"`
	LatestFile string `toml:"latest_file"`
}

// TypeOverride replaces an OpenAPI schema with a specific Go type.
type TypeOverride struct {
	// Kind is "named_scalar" (emits `type GoName GoType`) or "external" (uses GoType directly).
	Kind   string `toml:"kind"`
	GoName string `toml:"go_name"`
	GoType string `toml:"go_type"`
	Import string `toml:"import"`
}

// ServiceRule customizes naming and operation prefix stripping for an OpenAPI tag.
type ServiceRule struct {
	Name          string   `toml:"name"`
	StripPrefixes []string `toml:"strip_prefixes"`
}

// Load reads and validates a TOML generator configuration file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	return Parse(data)
}

// Parse decodes and validates TOML configuration bytes.
func Parse(data []byte) (*Config, error) {
	cfg := &Config{
		UnknownVariantSuffix: "Unrecognized",
		Omicron: OmicronConfig{
			Repository: "oxidecomputer/omicron",
			SpecDir:    "openapi/nexus",
			LatestFile: "nexus-latest.json",
		},
	}
	md, err := toml.Decode(string(data), cfg)
	if err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		return nil, fmt.Errorf("unknown config keys: %v", undecoded)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate checks that required fields and override definitions are coherent.
func (c *Config) Validate() error {
	if c.Package == "" {
		return errors.New("config: package is required")
	}
	if c.HasSeparateTypesPackage() && c.TypesImport == "" {
		return errors.New("config: types_import is required when types_package differs from package")
	}
	if c.UnknownVariantSuffix == "" {
		return errors.New("config: unknown_variant_suffix must not be empty")
	}
	if owner, repo, ok := strings.Cut(c.Omicron.Repository, "/"); !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return fmt.Errorf("config: omicron.repository %q must be in owner/repo format", c.Omicron.Repository)
	}
	if c.Omicron.SpecDir == "" {
		return errors.New("config: omicron.spec_dir must not be empty")
	}
	if c.Omicron.LatestFile == "" {
		return errors.New("config: omicron.latest_file must not be empty")
	}
	for name, ov := range c.TypeOverrides {
		switch ov.Kind {
		case "named_scalar":
			if ov.GoName == "" || ov.GoType == "" {
				return fmt.Errorf("config: type_overrides.%s: named_scalar requires go_name and go_type", name)
			}
		case "external":
			if ov.GoType == "" {
				return fmt.Errorf("config: type_overrides.%s: external requires go_type", name)
			}
		default:
			return fmt.Errorf("config: type_overrides.%s: unsupported kind %q", name, ov.Kind)
		}
	}
	return nil
}
