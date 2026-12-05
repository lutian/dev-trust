package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// trustBuildContexts lists the build context folders of the compose files'
// services, so a run can tell whether the images are older than the code.
func trustBuildContexts(files []string) []string {
	seen := map[string]bool{}
	var contexts []string
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var doc struct {
			Services map[string]struct {
				Build yaml.Node `yaml:"build"`
			} `yaml:"services"`
		}
		if yaml.Unmarshal(content, &doc) != nil {
			continue
		}
		for _, service := range doc.Services {
			context := ""
			switch service.Build.Kind {
			case yaml.ScalarNode:
				context = service.Build.Value
			case yaml.MappingNode:
				var build struct {
					Context string `yaml:"context"`
				}
				if service.Build.Decode(&build) == nil {
					context = build.Context
				}
				if context == "" {
					context = "."
				}
			}
			if context == "" || strings.Contains(context, "://") {
				continue
			}
			if !filepath.IsAbs(context) {
				context = filepath.Join(filepath.Dir(file), context)
			}
			context = filepath.Clean(context)
			if !seen[context] {
				seen[context] = true
				contexts = append(contexts, context)
			}
		}
	}
	sort.Strings(contexts)
	return contexts
}

// trustBuildFingerprint hashes every file git sees (tracked or untracked,
// not ignored) in the compose build contexts, as they are in the working
// tree. It is empty when no service is built from the project.
func trustBuildFingerprint(root string, files []string) (string, error) {
	contexts := trustBuildContexts(files)
	if len(contexts) == 0 {
		return "", nil
	}
	h := sha256.New()
	for _, dir := range contexts {
		rel, err := filepath.Rel(root, dir)
		if err != nil || strings.HasPrefix(rel, "..") {
			_, _ = fmt.Fprintf(h, "outside %s\n", dir)
			continue
		}
		listed, err := gitOutput(root, "ls-files", "-co", "--exclude-standard", "-z", "--", filepath.ToSlash(rel))
		if err != nil {
			return "", err
		}
		names := strings.Split(listed, "\x00")
		sort.Strings(names)
		for _, name := range names {
			if name == "" {
				continue
			}
			_, _ = fmt.Fprintf(h, "%s\x00", name)
			f, err := os.Open(filepath.Join(root, filepath.FromSlash(name)))
			if err != nil {
				_, _ = io.WriteString(h, "missing\x00")
				continue
			}
			_, err = io.Copy(h, f)
			f.Close()
			if err != nil {
				return "", err
			}
			_, _ = io.WriteString(h, "\x00")
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ensureTrustEnvCurrent rebuilds the environment's images when a build
// context changed since they were built, so drivers never test old code.
func ensureTrustEnvCurrent(ctx context.Context, root string, state *trustEnvState, stdout io.Writer, rerun string) error {
	fingerprint, err := trustBuildFingerprint(root, state.composeFiles())
	if err != nil {
		return fmt.Errorf("trust run: hash the image build contexts: %w; rerun '%s'", err, rerun)
	}
	if fingerprint == "" || fingerprint == state.Build {
		return nil
	}
	upArgs := append(append([]string{"compose", "-p", state.Project}, composeFileArgs(state.composeFiles())...), "up", "-d", "--wait", "--build")
	if out, err := trustCompose(ctx, root, trustEnvVars(*state), upArgs...); err != nil {
		return fmt.Errorf("trust run: rebuilding the %s environment failed: %w\n%s\nrun 'dev-trust env down --cwd %s --feature %s', then 'dev-trust env up' and rerun '%s'", state.Feature, err, strings.TrimSpace(string(out)), root, state.Feature, rerun)
	}
	state.Build = fingerprint
	if err := writeTrustEnvState(root, *state); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "REBUILT %s environment: an image build context changed since it was built\n", state.Feature)
	return nil
}
