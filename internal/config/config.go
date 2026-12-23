package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	TierSelfHosted = "self-hosted"
	TierManaged    = "managed"
)

// Registry defines a conformance test target loaded from registries/<id>/registry.yaml.
type Registry struct {
	ID          string               `yaml:"id" json:"id"`
	Name        string               `yaml:"name" json:"name"`
	Homepage    string               `yaml:"homepage,omitempty" json:"homepage,omitempty"`
	Tier        string               `yaml:"tier" json:"tier"`
	Version     string               `yaml:"version,omitempty" json:"version,omitempty"`
	Notes       string               `yaml:"notes,omitempty" json:"notes,omitempty"`
	Target      TargetConfig         `yaml:"target" json:"target"`
	Conformance ConformanceOverrides `yaml:"conformance,omitempty" json:"conformance,omitempty"`

	// Dir is the directory containing registry.yaml (not serialized).
	Dir string `yaml:"-" json:"-"`
}

// TargetConfig describes how to start or connect to a registry under test.
type TargetConfig struct {
	// Self-hosted single-container target (with optional sidecars and init step)
	Image           string            `yaml:"image,omitempty" json:"image,omitempty"`
	Port            int               `yaml:"port,omitempty" json:"port,omitempty"`
	HealthcheckPort int               `yaml:"healthcheck_port,omitempty" json:"healthcheck_port,omitempty"`
	Args            []string          `yaml:"args,omitempty" json:"args,omitempty"`
	Env             map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	Mounts          []string          `yaml:"mounts,omitempty" json:"mounts,omitempty"`
	Healthcheck     string            `yaml:"healthcheck,omitempty" json:"healthcheck,omitempty"`
	Sidecars        []SidecarConfig   `yaml:"sidecars,omitempty" json:"sidecars,omitempty"`
	InitCmd         []string          `yaml:"init_cmd,omitempty" json:"init_cmd,omitempty"`

	// Auth & remote / hook settings (usable by both self-hosted and managed targets)
	Registry       string `yaml:"registry,omitempty" json:"registry,omitempty"`
	TLS            string `yaml:"tls,omitempty" json:"tls,omitempty"` // enabled | disabled
	Repo1          string `yaml:"repo1,omitempty" json:"repo1,omitempty"`
	Repo2          string `yaml:"repo2,omitempty" json:"repo2,omitempty"`
	Username       string `yaml:"username,omitempty" json:"username,omitempty"`
	Password       string `yaml:"password,omitempty" json:"password,omitempty"`
	UsernameEnv    string `yaml:"username_env,omitempty" json:"username_env,omitempty"`
	PasswordEnv    string `yaml:"password_env,omitempty" json:"password_env,omitempty"`
	SetupScript    string `yaml:"setup_script,omitempty" json:"setup_script,omitempty"`
	TeardownScript string `yaml:"teardown_script,omitempty" json:"teardown_script,omitempty"`
}

// SidecarConfig defines a helper container started on the same Docker network as a self-hosted target.
type SidecarConfig struct {
	Name     string            `yaml:"name" json:"name"`
	Image    string            `yaml:"image" json:"image"`
	Port     int               `yaml:"port,omitempty" json:"port,omitempty"`
	Args     []string          `yaml:"args,omitempty" json:"args,omitempty"`
	Env      map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	Mounts   []string          `yaml:"mounts,omitempty" json:"mounts,omitempty"`
	ReadyCmd []string          `yaml:"ready_cmd,omitempty" json:"ready_cmd,omitempty"`
}

// ConformanceOverrides customizes how the upstream OCI conformance suite runs.
type ConformanceOverrides struct {
	ConfigFile string            `yaml:"config_file,omitempty" json:"config_file,omitempty"`
	Env        map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
}

// Load reads and validates a single registry.yaml file.
func Load(path string) (*Registry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var reg Registry
	if err := yaml.Unmarshal(data, &reg); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	reg.Dir = filepath.Dir(path)
	if err := reg.Validate(); err != nil {
		return nil, fmt.Errorf("validating %s: %w", path, err)
	}
	return &reg, nil
}

// LoadAll discovers all registries/<id>/registry.yaml files under rootDir.
func LoadAll(rootDir string) ([]*Registry, error) {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return nil, fmt.Errorf("reading registries dir %s: %w", rootDir, err)
	}
	var regs []*Registry
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		cfgPath := filepath.Join(rootDir, entry.Name(), "registry.yaml")
		if _, err := os.Stat(cfgPath); errors.Is(err, os.ErrNotExist) {
			continue
		}
		reg, err := Load(cfgPath)
		if err != nil {
			return nil, err
		}
		if reg.ID != entry.Name() {
			return nil, fmt.Errorf("%s: id %q must match directory name %q", cfgPath, reg.ID, entry.Name())
		}
		regs = append(regs, reg)
	}
	sort.Slice(regs, func(i, j int) bool {
		return regs[i].ID < regs[j].ID
	})
	return regs, nil
}

// Validate checks required fields and sets sensible defaults.
func (r *Registry) Validate() error {
	if r.ID == "" {
		return errors.New("id is required")
	}
	for i, ch := range r.ID {
		isLower := ch >= 'a' && ch <= 'z'
		isDigit := ch >= '0' && ch <= '9'
		isSep := i > 0 && (ch == '-' || ch == '_' || ch == '.')
		if !isLower && !isDigit && !isSep {
			return fmt.Errorf("invalid id %q: must start with [a-z0-9] and contain only [a-z0-9._-]", r.ID)
		}
	}
	if r.Name == "" {
		return errors.New("name is required")
	}
	switch r.Tier {
	case TierSelfHosted:
		if r.Target.Image == "" {
			return errors.New("self-hosted target requires target.image")
		}
		if r.Target.Port <= 0 {
			r.Target.Port = 5000
		}
		if r.Target.Healthcheck == "" {
			r.Target.Healthcheck = "/v2/"
		}
		if r.Target.TLS == "" {
			r.Target.TLS = "disabled"
		}
		for i, sc := range r.Target.Sidecars {
			if sc.Name == "" {
				return fmt.Errorf("target.sidecars[%d].name is required", i)
			}
			if sc.Image == "" {
				return fmt.Errorf("target.sidecars[%d].image is required", i)
			}
		}
	case TierManaged:
		if r.Target.Registry == "" {
			return errors.New("managed target requires target.registry")
		}
		if r.Target.TLS == "" {
			r.Target.TLS = "enabled"
		}
	default:
		return fmt.Errorf("tier must be %q or %q, got %q", TierSelfHosted, TierManaged, r.Tier)
	}
	if r.Target.TLS != "enabled" && r.Target.TLS != "disabled" {
		return fmt.Errorf("target.tls must be 'enabled' or 'disabled', got %q", r.Target.TLS)
	}
	return nil
}

// ExpandEnv expands ${VAR} placeholders in s using os.LookupEnv.
// If any referenced variable is unset or empty, it returns an error listing the missing variable.
func ExpandEnv(s string) (string, error) {
	var missing []string
	out := os.Expand(s, func(key string) string {
		val, ok := os.LookupEnv(key)
		if !ok || val == "" {
			missing = append(missing, key)
			return ""
		}
		return val
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("missing required environment variable(s): %s", strings.Join(missing, ", "))
	}
	return out, nil
}
