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
// tree is exactly what `on` left, the stop hook lets the agent stop; the
// first change removes the mark for good.
const trustQuietFile = "quiet-tree"

// markTrustQuiet records the work tree `on` leaves behind. Only the first
// `on`, which creates the config, marks it: rerunning `on` mid-task must not
// silence the hook.
func markTrustQuiet(root string) error {
	id, err := trustWorkTreeID(root)
	if err != nil {
		return err
	}
	state, err := trustStateDir(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(state, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(state, trustQuietFile), []byte(id+"\n"), 0o644)
}

// trustStillQuiet reports whether the work tree is unchanged since `on`. It
// removes the mark as soon as the tree differs, so blocking resumes for good.
func trustStillQuiet(root string) (bool, error) {
	state, err := trustStateDir(root)
	if err != nil {
		return false, err
	}
	path := filepath.Join(state, trustQuietFile)
	mark, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	id, err := trustWorkTreeID(root)
	if err != nil {
		return false, err
	}
	if id == strings.TrimSpace(string(mark)) {
		return true, nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return false, err
	}
	return false, nil
}

func clearTrustQuiet(root string) error {
	state, err := trustStateDir(root)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(state, trustQuietFile)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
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
