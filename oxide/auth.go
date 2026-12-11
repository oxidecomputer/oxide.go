package oxide

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

const (
	// EnvHost is the environment variable containing the Oxide API host URL.
	EnvHost = "OXIDE_HOST"
	// EnvToken is the environment variable containing the Oxide API bearer token.
	EnvToken = "OXIDE_TOKEN"
	// EnvProfile is the environment variable selecting a profile from credentials.toml.
	EnvProfile = "OXIDE_PROFILE"

	credentialsFileName = "credentials.toml"
	configFileName      = "config.toml"
)

type credentials struct {
	host  string
	token string
}

type cliConfigFile struct {
	DefaultProfile string `toml:"default-profile"`
}

type cliCredentialsFile struct {
	Profile map[string]cliProfileCredentials `toml:"profile"`
}

type cliProfileCredentials struct {
	Host  string `toml:"host"`
	Token string `toml:"token"`
}

func resolveCredentials(cfg *clientConfig) (credentials, error) {
	host := os.Getenv(EnvHost)
	token := os.Getenv(EnvToken)
	profile := os.Getenv(EnvProfile)
	useDefault := false

	// Explicit options override environment variables.
	if cfg.useDefaultProfile {
		useDefault = true
	}
	if cfg.host != "" {
		host = cfg.host
		profile = cfg.profile
	}
	if cfg.token != "" {
		token = cfg.token
		profile = cfg.profile
	}
	if cfg.profile != "" {
		profile = cfg.profile
		host = cfg.host
		token = cfg.token
	}

	if cfg.unauthenticated {
		if host == "" {
			return credentials{}, errors.New("oxide: host is required when using WithUnauthenticated")
		}
		return credentials{host: host}, nil
	}

	if (profile != "" || useDefault) && (host != "" || token != "") {
		return credentials{}, errors.New("oxide: cannot authenticate with both a profile and host/token")
	}
	if profile != "" && useDefault {
		return credentials{}, errors.New("oxide: cannot authenticate with both a named profile and the default profile")
	}

	if profile != "" || useDefault {
		return loadProfileCredentials(cfg.configDir, profile, useDefault)
	}

	if host == "" && token == "" {
		return credentials{}, errors.New("oxide: no authentication configured; set host/token, OXIDE_HOST/OXIDE_TOKEN, OXIDE_PROFILE, or use WithProfile/WithDefaultProfile")
	}
	if host == "" {
		return credentials{}, errors.New("oxide: host is required when authenticating with a token")
	}
	if token == "" {
		return credentials{}, errors.New("oxide: token is required when authenticating with a host")
	}
	return credentials{host: host, token: token}, nil
}

func loadProfileCredentials(configDir, profile string, useDefault bool) (credentials, error) {
	if configDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return credentials{}, fmt.Errorf("oxide: find home directory: %w", err)
		}
		configDir = filepath.Join(home, ".config", "oxide")
	}

	if useDefault && profile == "" {
		cfgPath := filepath.Join(configDir, configFileName)
		var cliCfg cliConfigFile
		if _, err := toml.DecodeFile(cfgPath, &cliCfg); err != nil {
			return credentials{}, fmt.Errorf("oxide: read %q: %w", cfgPath, err)
		}
		if cliCfg.DefaultProfile == "" {
			return credentials{}, fmt.Errorf("oxide: no default-profile set in %q", cfgPath)
		}
		profile = cliCfg.DefaultProfile
	}

	if profile == "" {
		return credentials{}, errors.New("oxide: profile name is required")
	}

	credsPath := filepath.Join(configDir, credentialsFileName)
	var credsFile cliCredentialsFile
	if _, err := toml.DecodeFile(credsPath, &credsFile); err != nil {
		return credentials{}, fmt.Errorf("oxide: read %q: %w", credsPath, err)
	}

	p, ok := credsFile.Profile[profile]
	if !ok {
		return credentials{}, fmt.Errorf("oxide: profile %q not found in %q", profile, credsPath)
	}
	if p.Host == "" {
		return credentials{}, fmt.Errorf("oxide: profile %q in %q is missing host", profile, credsPath)
	}
	if p.Token == "" {
		return credentials{}, fmt.Errorf("oxide: profile %q in %q is missing token", profile, credsPath)
	}

	return credentials{host: p.Host, token: p.Token}, nil
}
