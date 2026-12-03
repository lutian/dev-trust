package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The quiet mark keeps the stop hook from blocking right after `on`: a
// fresh install still owes onboarding (feature map, architecture), and the
// install skill leaves that to the user's first real task. While the work
// tree is exactly what `on` left, the stop hook lets the agent stop. The
// first change, or `off`, replaces the mark with a tombstone, and a
// tombstone is never marked again, so recreating the config cannot reopen
// the window.
const (
	trustQuietFile     = "quiet-tree"
	trustQuietConsumed = "consumed"
)

// markTrustQuiet records the work tree `on` leaves behind. Only the first
// `on`, which creates the config, calls it, and it never overwrites a mark
// or a tombstone.
func markTrustQuiet(root string) error {
	path, err := trustQuietPath(root)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil || !os.IsNotExist(err) {
		return err
	}
	id, err := trustWorkTreeID(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(id+"\n"), 0o644)
}

// trustStillQuiet reports whether the work tree is unchanged since `on`. It
// consumes the mark as soon as the tree differs.
func trustStillQuiet(root string) (bool, error) {
	path, err := trustQuietPath(root)
	if err != nil {
		return false, err
	}
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	mark := strings.TrimSpace(string(content))
	if mark == trustQuietConsumed {
		return false, nil
	}
	id, err := trustWorkTreeID(root)
	if err != nil {
		return false, err
	}
	if id == mark {
		return true, nil
	}
	return false, consumeTrustQuiet(root)
}

// consumeTrustQuiet ends the quiet window for good. `off` calls it too.
func consumeTrustQuiet(root string) error {
	path, err := trustQuietPath(root)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	}
	return os.WriteFile(path, []byte(trustQuietConsumed+"\n"), 0o644)
}

func trustQuietPath(root string) (string, error) {
	state, err := trustStateDir(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(state, trustQuietFile), nil
}

// trustWorkTreeID identifies HEAD plus every tracked and untracked file the
// project does not ignore. It writes a scratch copy of the index, never the
// repository's own.
func trustWorkTreeID(root string) (string, error) {
	scratch, err := os.MkdirTemp("", "dev-trust-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	index := filepath.Join(scratch, "index")
	if real, err := gitOutput(root, "rev-parse", "--path-format=absolute", "--git-path", "index"); err == nil {
		if content, err := os.ReadFile(strings.TrimSpace(real)); err == nil {
			if err := os.WriteFile(index, content, 0o600); err != nil {
				return "", err
			}
		}
	}
	env := append(os.Environ(), "GIT_INDEX_FILE="+index)
	var tree []byte
	for _, args := range [][]string{{"add", "--all"}, {"write-tree"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("trust: snapshot the work tree: %w: %s", err, strings.TrimSpace(string(out)))
		}
		tree = out
	}
	head, _ := gitOutput(root, "rev-parse", "--verify", "--quiet", "HEAD")
	return strings.TrimSpace(strings.TrimSpace(head) + " " + strings.TrimSpace(string(tree))), nil
}
