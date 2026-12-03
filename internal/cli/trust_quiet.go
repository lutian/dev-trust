package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The install record keeps the stop hook from blocking while the project
// is what it was when dev-trust was installed: a fresh install still owes
// onboarding (feature map, architecture), and the install leaves that to
// the user's first real task. The record identifies every file outside
// .dev-trust/, the user's uncommitted work included, so only a change made
// after the install brings the hook back.
const (
	trustInstallFile = "installed-tree"
	// trustLegacyQuietFile is the record of an earlier release.
	trustLegacyQuietFile = "quiet-tree"
)

// recordTrustInstall stores the project as `on` leaves it. The record lives
// in the repository's common git dir, shared by every linked worktree, and
// is never overwritten, so running `on` again after a change, even after
// deleting .dev-trust/ or in a new worktree, cannot silence the hook; an
// install made before the record existed gets one on its next `on`.
func recordTrustInstall(root string) error {
	if state, err := trustStateDir(root); err == nil {
		_ = os.Remove(filepath.Join(state, trustLegacyQuietFile))
	}
	path, err := trustInstallPath(root)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil || !os.IsNotExist(err) {
		return err
	}
	tree, err := trustTreeOutsideDevTrust(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(tree+"\n"), 0o644)
}

// trustUnchangedSinceInstall reports whether every file outside .dev-trust/
// is as it was when dev-trust was installed. A tree it cannot read counts as
// changed, so the hook keeps checking.
func trustUnchangedSinceInstall(root string) (bool, error) {
	path, err := trustInstallPath(root)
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
	tree, err := trustTreeOutsideDevTrust(root)
	if err != nil {
		return false, nil
	}
	return tree == strings.TrimSpace(string(content)), nil
}

func trustInstallPath(root string) (string, error) {
	common, err := gitOutput(root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("trust: resolve the git common dir: %w", err)
	}
	return filepath.Join(strings.TrimSpace(common), "dev-trust", trustInstallFile), nil
}

// trustTreeOutsideDevTrust hashes every tracked and untracked file the
// project does not ignore, except .dev-trust/. It writes a scratch copy of
// the index, never the repository's own.
func trustTreeOutsideDevTrust(root string) (string, error) {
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
	for _, args := range [][]string{{"add", "--all"}, {"rm", "-r", "--cached", "-q", "--ignore-unmatch", "--", ".dev-trust"}, {"write-tree"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("trust: snapshot the work tree: %w: %s", err, strings.TrimSpace(string(out)))
		}
		tree = out
	}
	return strings.TrimSpace(string(tree)), nil
}

// trustQuietApplies reports whether the install window may hide verdict: a
// check that could not run (a broken config, an unreadable file) is never
// hidden, because it is not onboarding the install left for later.
func trustQuietApplies(root string, verdict *trustDeliveryVerdict) (bool, error) {
	for _, reason := range verdict.Reasons {
		if reason.Code == "check-error" {
			return false, nil
		}
	}
	return trustUnchangedSinceInstall(root)
}
