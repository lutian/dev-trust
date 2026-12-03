package agenthooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCursorShellGuardInstallsOnceAndUninstallsCleanly(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".cursor", "hooks.json")

	if _, created, err := InstallCursorShellGuard(root); err != nil || !created {
		t.Fatalf("install: created=%v err=%v", created, err)
	}
	if _, created, err := InstallCursorShellGuard(root); err != nil || created {
		t.Fatalf("second install: created=%v err=%v", created, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Version int                         `json:"version"`
		Hooks   map[string][]map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || len(got.Hooks["beforeShellExecution"]) != 1 || got.Hooks["beforeShellExecution"][0]["command"] != CursorShellGuardCommand {
		t.Fatalf("hooks.json = %s", data)
	}

	_, removed, err := UninstallCursorShellGuard(root)
	if err != nil || !removed {
		t.Fatalf("uninstall: removed=%v err=%v", removed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("hooks.json still exists: %v", err)
	}
}

func TestCursorShellGuardKeepsTheProjectsOtherHooks(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".cursor", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	other := `{"version":1,"hooks":{"beforeShellExecution":[{"command":"./audit.sh"}],"afterFileEdit":[{"command":"./fmt.sh"}]}}`
	if err := os.WriteFile(path, []byte(other), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, created, err := InstallCursorShellGuard(root); err != nil || created {
		t.Fatalf("install: created=%v err=%v", created, err)
	}
	if _, removed, err := UninstallCursorShellGuard(root); err != nil || removed {
		t.Fatalf("uninstall: removed=%v err=%v", removed, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), CursorShellGuardCommand) || !strings.Contains(string(data), "./audit.sh") || !strings.Contains(string(data), "./fmt.sh") {
		t.Fatalf("hooks.json after uninstall = %s", data)
	}
}
