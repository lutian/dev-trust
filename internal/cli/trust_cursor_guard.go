package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/lutian/dev-trust/internal/agenthooks"
	"github.com/lutian/dev-trust/internal/filemerge"
	"github.com/lutian/dev-trust/internal/runtime"
	"github.com/lutian/dev-trust/internal/trust"
)

// ruleCursorGuardMissing blocks a project switched on with Cursor present
// whose .cursor/hooks.json no longer runs the shell guard.
const ruleCursorGuardMissing = "cursor-guard-missing"

// cursorGuardStateFile, in the project's state folder, records that on
// installed the Cursor shell guard here, so check notices when it is gone.
const cursorGuardStateFile = "cursor-guard"

// cursorGuardExcludeLine keeps the project's Cursor hooks file out of git
// status when dev-trust created it.
const cursorGuardExcludeLine = "/" + agenthooks.CursorProjectHooksRel

// cursorInstalled reports whether this user has Cursor: its config folder
// exists or cursor-agent is on PATH.
func cursorInstalled() bool {
	if home, err := os.UserHomeDir(); err == nil {
		if info, err := os.Stat(runtime.GlobalConfigDir(runtime.Cursor, home)); err == nil && info.IsDir() {
			return true
		}
	}
	_, err := exec.LookPath(runtime.Command(runtime.Cursor))
	return err == nil
}

// installCursorShellGuard adds the beforeShellExecution guard to the
// project's .cursor/hooks.json. A file dev-trust creates is listed in the
// repository's info/exclude, so it never dirties the tree.
func installCursorShellGuard(root string, stdout io.Writer) error {
	result, created, err := agenthooks.InstallCursorShellGuard(root)
	if err != nil {
		return fmt.Errorf("trust hooks: install the Cursor shell guard: %w; fix it and rerun 'dev-trust hooks install --cwd %s'", err, root)
	}
	if created && !gitTracks(root, agenthooks.CursorProjectHooksRel) {
		if err := editGitExclude(root, true); err != nil {
			return fmt.Errorf("trust hooks: exclude %s from git: %w; fix it and rerun 'dev-trust hooks install --cwd %s'", agenthooks.CursorProjectHooksRel, err, root)
		}
	}
	if err := recordCursorGuard(root, true); err != nil {
		return fmt.Errorf("trust hooks: record the Cursor shell guard: %w; fix it and rerun 'dev-trust hooks install --cwd %s'", err, root)
	}
	if result.Changed {
		_, _ = fmt.Fprintf(stdout, "trust hooks: installed the Cursor shell guard (%s)\n", agenthooks.CursorProjectHooksRel)
	}
	return nil
}

// uninstallCursorShellGuard removes the guard and, with the file, its exclude
// line.
func uninstallCursorShellGuard(root string, stdout io.Writer) error {
	result, removed, err := agenthooks.UninstallCursorShellGuard(root)
	if err != nil {
		return fmt.Errorf("trust hooks: remove the Cursor shell guard: %w; fix it and rerun 'dev-trust hooks uninstall --cwd %s'", err, root)
	}
	if removed {
		if err := editGitExclude(root, false); err != nil {
			return fmt.Errorf("trust hooks: update the git exclude file: %w; remove the %s line yourself", err, cursorGuardExcludeLine)
		}
	}
	if err := recordCursorGuard(root, false); err != nil {
		return fmt.Errorf("trust hooks: forget the Cursor shell guard: %w; remove it yourself", err)
	}
	if result.Changed {
		_, _ = fmt.Fprintf(stdout, "trust hooks: removed the Cursor shell guard (%s)\n", agenthooks.CursorProjectHooksRel)
	}
	return nil
}

// recordCursorGuard writes or removes the state file that says on
// installed the Cursor shell guard in this project.
func recordCursorGuard(root string, installed bool) error {
	dir, err := trustStateDir(root)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, cursorGuardStateFile)
	if !installed {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	_, err = filemerge.WriteFileAtomic(path, []byte(agenthooks.CursorShellGuardCommand+"\n"), 0o644)
	return err
}

// cursorGuardViolations reports a Cursor shell guard that on installed and
// that is no longer in .cursor/hooks.json.
func cursorGuardViolations(root string) []trust.Violation {
	dir, err := trustStateDir(root)
	if err != nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, cursorGuardStateFile)); err != nil {
		return nil
	}
	installed, err := agenthooks.CursorShellGuardInstalled(root)
	if installed {
		return nil
	}
	why := "no longer runs it"
	if err != nil {
		why = fmt.Sprintf("cannot be read (%v)", err)
	}
	return []trust.Violation{{
		Path: agenthooks.CursorProjectHooksRel,
		Rule: ruleCursorGuardMissing,
		Message: fmt.Sprintf("dev-trust was switched on here with Cursor present and installed the shell guard that blocks pushes until delivery passes, but %s %s; put it back with 'dev-trust on --cwd %s'",
			agenthooks.CursorProjectHooksRel, why, root),
	}}
}

func gitTracks(root, rel string) bool {
	return exec.Command("git", "-C", root, "ls-files", "--error-unmatch", "--", rel).Run() == nil
}

// editGitExclude adds or removes cursorGuardExcludeLine in the repository's
// info/exclude.
func editGitExclude(root string, add bool) error {
	rel, err := gitOutput(root, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	path := strings.TrimSpace(rel)
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	content, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(content), "\n"), "\n")
	if len(content) == 0 {
		lines = nil
	}
	var kept []string
	present := false
	for _, line := range lines {
		if strings.TrimSpace(line) == cursorGuardExcludeLine {
			present = true
			if !add {
				continue
			}
		}
		kept = append(kept, line)
	}
	if add == present {
		return nil
	}
	if add {
		kept = append(kept, cursorGuardExcludeLine)
	}
	out := strings.Join(kept, "\n")
	if out != "" {
		out += "\n"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	_, err = filemerge.WriteFileAtomic(path, []byte(out), 0o644)
	return err
}
