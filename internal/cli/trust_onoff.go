package cli

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/lutian/dev-trust/internal/filemerge"
	"github.com/lutian/dev-trust/internal/runtime"
	"github.com/lutian/dev-trust/internal/trust"
	"github.com/lutian/dev-trust/skills"
)

const trustOnOffUsage = "usage: dev-trust <on|off> --cwd <project-root>"

var trustEnabledLine = regexp.MustCompile(`(?m)^enabled:[ \t]*(true|false)[ \t]*$`)

// runTrustOnOff switches dev-trust on or off in one project. On enables the
// config (creating it when missing), installs the project's git hooks, and
// installs the agent stop hook and skills for every runtime this user has: one
// whose config folder exists, or whose command is on PATH (on then creates
// its config folder).
// Off disables the config and removes the git hooks; the user-level agent
// hooks and skills stay, since other projects may be on, and they do nothing
// in a project that is off.
func runTrustOnOff(args []string, stdout io.Writer) error {
	if len(args) != 3 || args[1] != "--cwd" || strings.TrimSpace(args[2]) == "" {
		return usageError(trustOnOffUsage, args)
	}
	root, err := trustProjectRoot(args[2])
	if err != nil {
		return err
	}
	hooksDir, err := gitHooksDir(root)
	if err != nil {
		return err
	}
	if args[0] == "off" {
		return trustOff(root, hooksDir, stdout)
	}
	return trustOn(root, hooksDir, stdout)
}

func trustOn(root, hooksDir string, stdout io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("dev-trust on: find the home directory: %w; set HOME and rerun 'dev-trust on --cwd %s'", err, root)
	}
	_, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if !found {
		if err := runTrustInit(root, stdout); err != nil {
			return err
		}
	} else if err := setTrustEnabled(root, true); err != nil {
		return err
	}
	if err := installTrustHooks(root, hooksDir, stdout); err != nil {
		return err
	}
	var agents []string
	for _, id := range runtime.All() {
		dir := runtime.GlobalConfigDir(id, home)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			if _, err := exec.LookPath(runtime.Command(id)); err != nil {
				continue
			}
			if id == runtime.Codex {
				if err := runtime.ValidateCodexHome(home); err != nil {
					return fmt.Errorf("dev-trust on: %w; fix CODEX_HOME and rerun 'dev-trust on --cwd %s'", err, root)
				}
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return fmt.Errorf("dev-trust on: create the %s config folder %s: %w; fix it and rerun 'dev-trust on --cwd %s'", id, dir, err, root)
			}
		}
		hook, err := installTrustStopHook(home, id)
		if err != nil {
			return fmt.Errorf("dev-trust on: install the %s stop hook: %w; fix it and rerun 'dev-trust on --cwd %s'", id, err, root)
		}
		if len(hook.Removed) > 0 {
			_, _ = fmt.Fprintf(stdout, "dev-trust: removed the legacy %s hooks from %s (gentle-ai has no trust command anymore): %s\n", id, hook.Files[0], strings.Join(hook.Removed, "; "))
		}
		if err := installTrustSkills(runtime.SkillsDir(id, home), stdout); err != nil {
			return fmt.Errorf("dev-trust on: install the %s skills: %w; fix it and rerun 'dev-trust on --cwd %s'", id, err, root)
		}
		agents = append(agents, string(id))
	}
	if !found {
		if err := markTrustQuiet(root); err != nil {
			return fmt.Errorf("dev-trust on: record the installed work tree: %w; fix it and rerun 'dev-trust on --cwd %s'", err, root)
		}
	}
	_, _ = fmt.Fprintf(stdout, "dev-trust: on in %s\n", root)
	if len(agents) == 0 {
		_, _ = fmt.Fprintln(stdout, "dev-trust: no agent runtime found (no ~/.claude, Codex home or ~/.cursor folder, and no claude, codex or cursor-agent on PATH); the git hooks and CI still apply")
	} else {
		_, _ = fmt.Fprintf(stdout, "dev-trust: stop hook and skills installed for %s\n", strings.Join(agents, ", "))
	}
	for _, id := range agents {
		printRuntimeNotes(runtime.ID(id), root, home, stdout)
	}
	if _, err := exec.LookPath("dev-trust"); err != nil {
		_, _ = fmt.Fprintf(stdout, "dev-trust: warning: dev-trust is not on PATH; the agent hooks run 'dev-trust ...' and will fail until it is installed: run 'go install %s@latest' and make sure its folder (go env GOBIN, or $(go env GOPATH)/bin) is on PATH\n", devTrustModule)
	}
	return nil
}

// printRuntimeNotes tells the user what a runtime needs beyond the installed
// hooks (L33). Codex runs only hooks the user trusts, and its CLI documents
// no command or config entry for that trust, so on never writes it: the user
// approves the hooks in codex. Codex's workspace-write sandbox keeps .git
// read-only, so the agent cannot commit or record runs unless .git is a
// writable root. cursor-agent -p never runs the stop hook.
func printRuntimeNotes(id runtime.ID, root, home string, stdout io.Writer) {
	switch id {
	case runtime.Codex:
		_, _ = fmt.Fprintln(stdout, "dev-trust: Codex runs only hooks you approve, and skips the dev-trust hooks until you do. Once per machine: open `codex`, type `/hooks`, and trust the `dev-trust session-hook` and `dev-trust stop-hook` entries; Codex asks again only when a hook changes. Headless runs can use `dev-trust agent -- codex exec \"<task>\"`, which checks delivery after the agent stops.")
		gitDir := filepath.Join(root, ".git")
		if out, err := exec.Command("git", "-C", root, "rev-parse", "--path-format=absolute", "--git-common-dir").Output(); err == nil && strings.TrimSpace(string(out)) != "" {
			gitDir = filepath.Clean(strings.TrimSpace(string(out)))
		}
		config := filepath.Join(runtime.GlobalConfigDir(runtime.Codex, home), "config.toml")
		_, _ = fmt.Fprintf(stdout, "dev-trust: Codex's workspace-write sandbox keeps .git read-only, so the agent cannot commit or record runs; add the repository's .git as a writable root with this line at the top of %s (before any [table]), or pass it to codex with -c:\n  sandbox_workspace_write.writable_roots = [%s]\n", config, strconv.Quote(gitDir))
	case runtime.Cursor:
		_, _ = fmt.Fprintln(stdout, "dev-trust: cursor-agent -p does not run the stop hook; for headless runs use `dev-trust agent -- cursor-agent -p \"<task>\"`, which checks delivery when the agent exits and resumes the same chat with the reasons until it passes")
		_, _ = fmt.Fprintf(stdout, "dev-trust: the Cursor shell guard (beforeShellExecution in %s) blocks git push, gh pr create and gh pr merge while delivery is not passed\n", filepath.Join(root, ".cursor", "hooks.json"))
	}
}

// devTrustModule is the command's install path.
const devTrustModule = "github.com/lutian/dev-trust/cmd/dev-trust"

func trustOff(root, hooksDir string, stdout io.Writer) error {
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if err := consumeTrustQuiet(root); err != nil {
		return err
	}
	if !found || !cfg.Enabled {
		if err := uninstallTrustHooks(root, hooksDir, io.Discard); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "dev-trust: already off in %s\n", root)
		return nil
	}
	if err := setTrustEnabled(root, false); err != nil {
		return err
	}
	if err := uninstallTrustHooks(root, hooksDir, stdout); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "dev-trust: off in %s (config, evidence and the user-level agent hooks and skills are kept; they do nothing here while it is off)\n", root)
	return nil
}

// setTrustEnabled rewrites only the enabled line of the project config.
func setTrustEnabled(root string, enabled bool) error {
	path := trust.ConfigPath(root)
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("dev-trust: read %s: %w; fix it and rerun 'dev-trust %s --cwd %s'", trust.ConfigRelPath, err, onOffWord(enabled), root)
	}
	if !trustEnabledLine.Match(content) {
		return fmt.Errorf("dev-trust: %s has no top-level 'enabled: true|false' line; add one and rerun 'dev-trust %s --cwd %s'", trust.ConfigRelPath, map[bool]string{true: "on", false: "off"}[enabled], root)
	}
	updated := trustEnabledLine.ReplaceAll(content, []byte(fmt.Sprintf("enabled: %t", enabled)))
	if _, err := filemerge.WriteFileAtomic(path, updated, 0o644); err != nil {
		return fmt.Errorf("dev-trust: write %s: %w; make it writable and rerun 'dev-trust %s --cwd %s'", trust.ConfigRelPath, err, onOffWord(enabled), root)
	}
	return nil
}

// installTrustSkills writes every shipped skill under dir. A file that
// differs from the shipped one (edited by the user, or an older dev-trust) is
// kept next to it as <file>.before-dev-trust, and the output says so.
func installTrustSkills(dir string, stdout io.Writer) error {
	return fs.WalkDir(skills.FS, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path == "." {
			return err
		}
		content, err := skills.FS.ReadFile(path)
		if err != nil {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if existing, err := os.ReadFile(target); err == nil && !bytes.Equal(existing, content) {
			backup := target + ".before-dev-trust"
			if _, err := filemerge.WriteFileAtomic(backup, existing, 0o644); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(stdout, "dev-trust: kept your edited %s as %s\n", target, backup)
		}
		_, err = filemerge.WriteFileAtomic(target, content, 0o644)
		return err
	})
}

func onOffWord(enabled bool) string {
	if enabled {
		return "on"
	}
	return "off"
}
