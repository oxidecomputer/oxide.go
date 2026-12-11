package config_test

import (
	"strings"
	"testing"

	"github.com/oxidecomputer/oxide.go/internal/config"
)

func TestRequireSeparateTypesPackage(t *testing.T) {
	for _, tc := range []struct{ settings, want string }{
		{`types_import = "example/types"`, "types_package"},
		{`types_package = "client"`, "types_package"},
		{`types_package = "types"`, "types_import"},
	} {
		_, err := config.Parse([]byte("package = 'client'\n" + tc.settings))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("settings %s: expected %s error, got %v", tc.settings, tc.want, err)
		}
	}
}

func TestRejectRemovedOptions(t *testing.T) {
	const valid = `package = "client"
types_package = "types"
types_import = "example/types"
`
	for _, option := range []string{"omit_empty_params = false", "collapse_results_pages = false", `unknown_variant_suffix = "Other"`} {
		if _, err := config.Parse([]byte(valid + option)); err == nil || !strings.Contains(err.Error(), "unknown config keys") {
			t.Errorf("%s: expected unknown key error, got %v", option, err)
		}
	}
}
