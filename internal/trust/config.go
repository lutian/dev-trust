// Package trust owns the opt-in agent trust layer: per-project configuration
// for guardrails, verification drivers, evidence, and agent evals.
package trust

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ConfigRelPath is the project-relative location of the trust configuration.
const ConfigRelPath = ".dev-trust/trust.yaml"

// CurrentVersion is the only configuration schema version this build reads.
const CurrentVersion = 1

// ErrConfigExists reports that Init found a configuration it must not replace.
var ErrConfigExists = errors.New("trust config already exists")

// Config is the per-project trust configuration. A project without the file
// is disabled: the layer is strictly opt-in.
type Config struct {
	Version int  `yaml:"version"`
	Enabled bool `yaml:"enabled"`
	// Mode is new (agent-optimized profile) or legacy (keep the project's
	// architecture); empty keeps every base rule.
	Mode        string       `yaml:"mode,omitempty"`
	Guardrails  Guardrails   `yaml:"guardrails,omitempty"`
	Environment Environment  `yaml:"environment,omitempty"`
	Drivers     []DriverSpec `yaml:"drivers,omitempty"`
	// FeatureMap is the project-relative feature map that trust check keeps
	// current; empty leaves the map unchecked.
	FeatureMap string `yaml:"feature_map,omitempty"`
	// Architecture is the project-relative map of a legacy project's
	// architecture that trust check holds changes to.
	Architecture string `yaml:"architecture,omitempty"`
	// E2ETests are globs of E2E tests besides the driver flows; editing or
	// deleting one needs a justification in .dev-trust/test-changes.yaml.
	E2ETests []string `yaml:"e2e_tests,omitempty"`
	// SkillEvals give each skill the task its eval runs; a changed SKILL.md
	// needs a passing eval of its current content.
	SkillEvals []SkillEval `yaml:"skill_evals,omitempty"`
	// Eval configures the agents and models of 'dev-trust eval'.
	Eval EvalSettings `yaml:"eval,omitempty"`
}

// ConfigPath returns the absolute configuration path for a project root.
func ConfigPath(root string) string {
	return filepath.Join(root, filepath.FromSlash(ConfigRelPath))
}

// Load reads the project configuration. found is false, with a disabled
// zero Config, when the project has no configuration file. An error names
// 'dev-trust check' as the recheck.
func Load(root string) (Config, bool, error) {
	return LoadFor(root, "dev-trust check --cwd "+root)
}

// LoadFor is Load whose error names rerun, the command the caller reruns
// once the configuration is fixed.
func LoadFor(root, rerun string) (Config, bool, error) {
	content, err := os.ReadFile(ConfigPath(root))
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, fmt.Errorf("read %s: %w; %s", ConfigRelPath, err, configFix(rerun))
	}
	cfg, err := ParseConfig(content)
	if err != nil {
		return cfg, true, fmt.Errorf("%w; %s", err, configFix(rerun))
	}
	return cfg, true, nil
}

// configFix names the file to fix and the command to rerun.
func configFix(rerun string) string {
	return fmt.Sprintf("fix %s and rerun '%s'", ConfigRelPath, rerun)
}

// ParseConfig decodes and validates configuration bytes, such as the file's
// content at a base revision.
func ParseConfig(content []byte) (Config, error) {
	var cfg Config
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("parse %s: %w", ConfigRelPath, err)
	}
	if cfg.Version == 0 {
		return Config{}, fmt.Errorf("%s: missing version (want version: %d)", ConfigRelPath, CurrentVersion)
	}
	if cfg.Version != CurrentVersion {
		return Config{}, fmt.Errorf("%s: unsupported version %d (want %d)", ConfigRelPath, cfg.Version, CurrentVersion)
	}
	if err := validateMode(cfg.Mode); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	if err := cfg.Guardrails.Validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	if err := cfg.Environment.Validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	if err := validateDrivers(cfg.Drivers); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	if err := validateDriverScenarios(cfg.Drivers, cfg.Environment.Dependencies); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	if err := validateSkillEvals(cfg.SkillEvals); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	if err := cfg.Eval.validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	for _, glob := range cfg.E2ETests {
		if err := validRelGlob(glob); err != nil {
			return Config{}, fmt.Errorf("%s: e2e_tests %v", ConfigRelPath, err)
		}
	}
	if cfg.FeatureMap != "" && validRelGlob(cfg.FeatureMap) != nil {
		return Config{}, fmt.Errorf("%s: feature_map must be project-relative, got %q", ConfigRelPath, cfg.FeatureMap)
	}
	if cfg.Architecture != "" && validRelGlob(cfg.Architecture) != nil {
		return Config{}, fmt.Errorf("%s: architecture must be project-relative, got %q", ConfigRelPath, cfg.Architecture)
	}
	return cfg, nil
}

// Init writes the default enabled configuration and refuses to replace an
// existing file. The content is written to a temporary sibling and linked into
// place, so a failed write never leaves a partial configuration behind.
func Init(root string) (string, error) {
	return InitWithMode(root, "")
}

// InitWithMode is Init that also records the project mode.
func InitWithMode(root, mode string) (string, error) {
	if err := validateMode(mode); err != nil {
		return "", err
	}
	path := ConfigPath(root)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", filepath.Dir(ConfigRelPath), err)
	}
	tmp, err := os.CreateTemp(dir, ".trust-*.yaml")
	if err != nil {
		return "", fmt.Errorf("create %s: %w", ConfigRelPath, err)
	}
	defer os.Remove(tmp.Name())
	content := fmt.Sprintf("version: %d\nenabled: true\n", CurrentVersion)
	if mode != "" {
		content += "mode: " + mode + "\n"
	}
	if _, err := io.WriteString(tmp, content); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write %s: %w", ConfigRelPath, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("write %s: %w", ConfigRelPath, err)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", ConfigRelPath, err)
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("%w: %s", ErrConfigExists, path)
		}
		return "", fmt.Errorf("create %s: %w", ConfigRelPath, err)
	}
	return path, nil
}
