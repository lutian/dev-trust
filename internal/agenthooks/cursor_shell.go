package agenthooks

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/lutian/dev-trust/internal/filemerge"
)

// CursorShellGuardCommand is the Cursor beforeShellExecution hook that denies
// git push, gh pr create and gh pr merge while the delivery verdict is not
// passed.
const CursorShellGuardCommand = "dev-trust shell-hook --agent cursor"

// CursorProjectHooksRel is the project hooks file Cursor reads from the
// workspace root.
const CursorProjectHooksRel = ".cursor/hooks.json"

// InstallCursorShellGuard adds the beforeShellExecution guard to the
// project's .cursor/hooks.json. It is a project hook, so switching dev-trust
// off in one project removes it there without touching other projects.
// created reports that the file did not exist before.
func InstallCursorShellGuard(root string) (Result, bool, error) {
	path := filepath.Join(root, filepath.FromSlash(CursorProjectHooksRel))
	data, exists, err := readRegularHookFile(path)
	if err != nil {
		return Result{}, false, err
	}
	root2, hooks, err := cursorHooksObject(path, data)
	if err != nil {
		return Result{}, false, err
	}
	raw, listExists := hooks["beforeShellExecution"]
	list, ok := raw.([]any)
	if listExists && !ok {
		return Result{}, false, fmt.Errorf("hook settings %q has unsupported hooks.beforeShellExecution shape: want array", path)
	}
	if cursorStopListContains(list, CursorShellGuardCommand) {
		return Result{Files: []string{path}}, false, nil
	}
	if _, ok := root2["version"]; !ok {
		root2["version"] = 1
	}
	hooks["beforeShellExecution"] = append(list, map[string]any{"command": CursorShellGuardCommand, "timeout": trustStopHookTimeout})
	out, err := encodeHookSettings(data, root2, hooks)
	if err != nil {
		return Result{}, false, fmt.Errorf("rewrite hook settings %q: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Result{}, false, err
	}
	wr, err := filemerge.WriteFileAtomic(path, out, 0o644)
	if err != nil {
		return Result{}, false, err
	}
	return Result{Changed: wr.Changed, Files: []string{path}}, !exists, nil
}

// UninstallCursorShellGuard removes the guard from the project's
// .cursor/hooks.json. The file is deleted when the guard was all it held;
// removed reports that.
func UninstallCursorShellGuard(root string) (Result, bool, error) {
	path := filepath.Join(root, filepath.FromSlash(CursorProjectHooksRel))
	data, exists, err := readRegularHookFile(path)
	if err != nil || !exists {
		return Result{}, false, err
	}
	root2, hooks, err := cursorHooksObject(path, data)
	if err != nil {
		return Result{}, false, err
	}
	list, _ := hooks["beforeShellExecution"].([]any)
	kept := make([]any, 0, len(list))
	for _, raw := range list {
		if entry, ok := raw.(map[string]any); ok && entry["command"] == CursorShellGuardCommand {
			continue
		}
		kept = append(kept, raw)
	}
	if len(kept) == len(list) {
		return Result{Files: []string{path}}, false, nil
	}
	if len(kept) == 0 {
		delete(hooks, "beforeShellExecution")
	} else {
		hooks["beforeShellExecution"] = kept
	}
	if len(hooks) == 0 && onlyVersionAndHooks(root2) {
		if err := os.Remove(path); err != nil {
			return Result{}, false, err
		}
		_ = os.Remove(filepath.Dir(path))
		return Result{Changed: true, Files: []string{path}}, true, nil
	}
	out, err := encodeHookSettings(data, root2, hooks)
	if err != nil {
		return Result{}, false, fmt.Errorf("rewrite hook settings %q: %w", path, err)
	}
	wr, err := filemerge.WriteFileAtomic(path, out, 0o644)
	if err != nil {
		return Result{}, false, err
	}
	return Result{Changed: wr.Changed, Files: []string{path}}, false, nil
}

// CursorShellGuardInstalled reports whether the project's
// .cursor/hooks.json runs the guard before shell commands.
func CursorShellGuardInstalled(root string) (bool, error) {
	path := filepath.Join(root, filepath.FromSlash(CursorProjectHooksRel))
	data, exists, err := readRegularHookFile(path)
	if err != nil || !exists {
		return false, err
	}
	_, hooks, err := cursorHooksObject(path, data)
	if err != nil {
		return false, err
	}
	list, _ := hooks["beforeShellExecution"].([]any)
	return cursorStopListContains(list, CursorShellGuardCommand), nil
}

func readRegularHookFile(path string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("hook settings %q is not a regular file", path)
	}
	data, err := os.ReadFile(path)
	return data, true, err
}

func cursorHooksObject(path string, data []byte) (map[string]any, map[string]any, error) {
	root, err := decodeHookSettings(data)
	if err != nil {
		return nil, nil, fmt.Errorf("parse hook settings %q: %w", path, err)
	}
	raw, exists := root["hooks"]
	hooks, ok := raw.(map[string]any)
	if exists && !ok {
		return nil, nil, fmt.Errorf("hook settings %q has unsupported hooks shape: want object", path)
	}
	if hooks == nil {
		hooks = map[string]any{}
	}
	return root, hooks, nil
}

func onlyVersionAndHooks(root map[string]any) bool {
	for key := range root {
		if key != "version" && key != "hooks" {
			return false
		}
	}
	return true
}
