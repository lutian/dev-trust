package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

// trustRunManifest records what a trust run read and what it left: the
// SHA-256 of the config, the feature map and each driver's flow file (paths
// relative to the project), and of every artifact (paths relative to the run
// folder). Evidence refuses an artifact that no longer matches.
type trustRunManifest struct {
	Inputs    []trustFileDigest `json:"inputs"`
	Artifacts []trustFileDigest `json:"artifacts"`
}

type trustFileDigest struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

func trustRunManifestFor(root string, cfg trust.Config, drivers []trust.DriverSpec, runDir string, results []trust.DriverResult) *trustRunManifest {
	inputs := []string{trust.ConfigRelPath}
	if cfg.FeatureMap != "" {
		inputs = append(inputs, filepath.ToSlash(filepath.Clean(cfg.FeatureMap)))
	}
	for _, d := range drivers {
		if d.Flow != "" {
			inputs = append(inputs, filepath.ToSlash(filepath.Clean(d.Flow)))
		}
	}
	manifest := &trustRunManifest{Inputs: []trustFileDigest{}, Artifacts: trustArtifactDigests(runDir, results)}
	seen := map[string]bool{}
	for _, rel := range inputs {
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if sum, err := sha256Of(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			manifest.Inputs = append(manifest.Inputs, trustFileDigest{Path: rel, SHA256: sum})
		}
	}
	return manifest
}

// trustArtifactDigests hashes every artifact the results list inside runDir.
func trustArtifactDigests(runDir string, results []trust.DriverResult) []trustFileDigest {
	digests := []trustFileDigest{}
	seen := map[string]bool{}
	for _, r := range results {
		for _, artifact := range r.Artifacts {
			rel, err := filepath.Rel(runDir, artifact)
			if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
				continue
			}
			rel = filepath.ToSlash(rel)
			if seen[rel] {
				continue
			}
			seen[rel] = true
			if sum, err := sha256Of(artifact); err == nil {
				digests = append(digests, trustFileDigest{Path: rel, SHA256: sum})
			}
		}
	}
	sort.Slice(digests, func(i, j int) bool { return digests[i].Path < digests[j].Path })
	return digests
}

// trustManifestGaps lists why run's artifacts are not the ones it recorded.
func trustManifestGaps(run trustRunReport, runDir, runCommand string) []string {
	if run.Manifest == nil {
		return []string{fmt.Sprintf("trust run %s records no manifest of its inputs and artifacts (an older dev-trust made it); rerun %s", filepath.Base(runDir), runCommand)}
	}
	var gaps []string
	for _, d := range run.Manifest.Artifacts {
		sum, err := sha256Of(filepath.Join(runDir, filepath.FromSlash(d.Path)))
		switch {
		case err != nil:
			gaps = append(gaps, fmt.Sprintf("artifact %s is missing from trust run %s; evidence must be what the run produced; rerun %s", d.Path, filepath.Base(runDir), runCommand))
		case sum != d.SHA256:
			gaps = append(gaps, fmt.Sprintf("artifact %s changed after trust run %s (sha256 %s, recorded %s); evidence must be what the run produced; rerun %s", d.Path, filepath.Base(runDir), sum[:12], d.SHA256[:12], runCommand))
		}
	}
	return gaps
}

func sha256Of(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
