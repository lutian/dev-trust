// Package runtime knows the agent runtimes dev-trust installs hooks into and
// where each one keeps its configuration. Only Claude Code, Codex and Cursor
// are supported.
package runtime

import (
	"fmt"
	"os"
	"path/filepath"
)

// ID names an agent runtime.
type ID string

const (
	ClaudeCode ID = "claude-code"
	Codex      ID = "codex"
	Cursor     ID = "cursor"
)

// SettingsPath is the runtime's settings file under homeDir, or "" when the
// runtime has none.
func SettingsPath(id ID, homeDir string) string {
	switch id {
	case ClaudeCode:
		return filepath.Join(homeDir, ".claude", "settings.json")
	case Cursor:
		return filepath.Join(homeDir, ".cursor", "settings.json")
	}
	return ""
}

// GlobalConfigDir is the runtime's configuration root under homeDir, or ""
// for an unsupported runtime.
func GlobalConfigDir(id ID, homeDir string) string {
	switch id {
	case ClaudeCode:
		return filepath.Join(homeDir, ".claude")
	case Codex:
		return CodexConfigDir(homeDir)
	case Cursor:
		return filepath.Join(homeDir, ".cursor")
	}
	return ""
}

// SystemPromptDir is where the runtime reads its always-on rules, or "" for
// an unsupported runtime.
func SystemPromptDir(id ID, homeDir string) string {
	switch id {
	case ClaudeCode:
		return filepath.Join(homeDir, ".claude")
	case Codex:
		return CodexConfigDir(homeDir)
	case Cursor:
		return filepath.Join(homeDir, ".cursor", "rules")
	}
	return ""
}

// WrapCursorRule adds Cursor's activation metadata to a Markdown rule body.
func WrapCursorRule(content string) string {
	return "---\ndescription: dev-trust rules\nalwaysApply: true\n---\n\n" + content
}

// CodexConfigDir returns Codex's global configuration root. CODEX_HOME applies
// only to the real user home; callers supplying an isolated home keep their
// configuration inside it. Relative values are resolved against the process cwd.
// Mutating callers must use ValidateCodexHome before writing: an invalid override
// is never silently redirected to ~/.codex.
func CodexConfigDir(homeDir string) string {
	root, _ := resolveCodexHome(homeDir)
	return root
}

// ValidateCodexHome rejects an invalid explicit CODEX_HOME without creating it.
// The default ~/.codex may be absent because install can create that directory.
func ValidateCodexHome(homeDir string) error {
	_, err := resolveCodexHome(homeDir)
	return err
}

// resolveCodexHome validates and canonicalizes an applicable override without writes.
// Isolated homes and an unset or empty override use the local .codex fallback.
func resolveCodexHome(homeDir string) (string, error) {
	fallback := filepath.Join(homeDir, ".codex")
	override := os.Getenv("CODEX_HOME")
	if override == "" {
		return fallback, nil
	}
	userHome, err := os.UserHomeDir()
	if err != nil || filepath.Clean(homeDir) != filepath.Clean(userHome) {
		return fallback, nil
	}
	root, err := filepath.Abs(override)
	if err != nil {
		return override, fmt.Errorf("resolve CODEX_HOME %q: %w", override, err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return root, fmt.Errorf("validate CODEX_HOME %q: %w", override, err)
	}
	if !info.IsDir() {
		return root, fmt.Errorf("validate CODEX_HOME %q: not a directory", override)
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return root, fmt.Errorf("canonicalize CODEX_HOME %q: %w", override, err)
	}
	return canonical, nil
}

// SkillsDir is where the runtime reads user-level skills, or "" for an
// unsupported runtime.
func SkillsDir(id ID, homeDir string) string {
	if dir := GlobalConfigDir(id, homeDir); dir != "" {
		return filepath.Join(dir, "skills")
	}
	return ""
}

// Command is the runtime's command-line program, or "" for an unsupported
// runtime. A runtime whose command is on PATH is installed even before it
// created its configuration root.
func Command(id ID) string {
	switch id {
	case ClaudeCode:
		return "claude"
	case Codex:
		return "codex"
	case Cursor:
		return "cursor-agent"
	}
	return ""
}

// All lists the supported runtimes.
func All() []ID { return []ID{ClaudeCode, Codex, Cursor} }
