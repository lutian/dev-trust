package trust

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// UnprovenSpecsRelPath lists the specs no driver can prove, each with why.
const UnprovenSpecsRelPath = ".dev-trust/unproven-specs.yaml"

// UnprovenSpec justifies a spec that no driver proves, such as a docs-only S#.
type UnprovenSpec struct {
	Spec   string `yaml:"spec"`
	Reason string `yaml:"reason"`
}

// UnprovenSpecs is the content of UnprovenSpecsRelPath.
type UnprovenSpecs struct {
	Version int            `yaml:"version"`
	Specs   []UnprovenSpec `yaml:"specs"`
}

// ParseUnprovenSpecs reads UnprovenSpecsRelPath; empty content means none.
func ParseUnprovenSpecs(content []byte) (UnprovenSpecs, error) {
	var u UnprovenSpecs
	if len(bytes.TrimSpace(content)) == 0 {
		return u, nil
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&u); err != nil && !errors.Is(err, io.EOF) {
		return UnprovenSpecs{}, fmt.Errorf("parse %s: %w", UnprovenSpecsRelPath, err)
	}
	if u.Version != 1 {
		return UnprovenSpecs{}, fmt.Errorf("%s: version must be 1", UnprovenSpecsRelPath)
	}
	for i, s := range u.Specs {
		if strings.TrimSpace(s.Spec) == "" || strings.TrimSpace(s.Reason) == "" {
			return UnprovenSpecs{}, fmt.Errorf("%s: entry %d needs spec (file.md#S<n>) and reason", UnprovenSpecsRelPath, i+1)
		}
	}
	return u, nil
}

// AddedUnprovenSpecs lists the spec refs current justifies that base did
// not: each one is a spec that stopped needing a driver proof.
func AddedUnprovenSpecs(base, current UnprovenSpecs) []string {
	var added []string
	for _, c := range current.Specs {
		known := false
		for _, b := range base.Specs {
			known = known || specRefEqual(b.Spec, c.Spec)
		}
		if !known {
			added = append(added, strings.TrimSpace(c.Spec))
		}
	}
	return added
}

// LoadFeatureMap reads the configured feature map; found is false when the
// project sets none.
func LoadFeatureMap(root string, cfg Config) (FeatureMap, bool, error) {
	if cfg.FeatureMap == "" {
		return FeatureMap{}, false, nil
	}
	rel := path.Clean(cfg.FeatureMap)
	m, err := loadFeatureMap(filepath.Join(root, filepath.FromSlash(rel)), rel)
	if errors.Is(err, fs.ErrNotExist) {
		return FeatureMap{}, false, nil
	}
	return m, err == nil, err
}

var specIDLine = regexp.MustCompile(`(?m)^\s*(?:[-*]|#+)\s*(S\d+)\b`)

// SpecIDs lists the specs a spec file declares as "- S1" items or headings,
// in order and without repeats.
func SpecIDs(content []byte) []string {
	var ids []string
	seen := map[string]bool{}
	for _, match := range specIDLine.FindAllSubmatch(content, -1) {
		if id := string(match[1]); !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// SpecProof says how one spec is covered: by passing test cases that name
// it, by a written reason, or not at all.
type SpecProof struct {
	ID       string
	ProvenBy []DriverProof
	Reason   string
}

// DriverProof is a driver whose passing cases named a spec.
type DriverProof struct {
	Name  string
	Kind  string
	Cases []string
}

// Covered reports whether the spec has a passing named case or a reason.
func (p SpecProof) Covered() bool { return len(p.ProvenBy) > 0 || p.Reason != "" }

// ProveSpecs proves each spec of specFile only by a passing, non-skipped test
// case that names it, in a passing driver (matched by name and configured
// kind) that a feature linking the spec lists; specs without one fall back to
// their written reason.
func ProveSpecs(specFile string, ids []string, m FeatureMap, drivers []DriverSpec, results []DriverResult, unproven UnprovenSpecs) []SpecProof {
	kinds := map[string]string{}
	for _, d := range drivers {
		kinds[d.Name] = d.Kind
	}
	passed := map[string]DriverResult{}
	for _, r := range results {
		if kind, ok := kinds[r.Name]; ok && r.Passed && r.Kind == kind {
			passed[r.Name] = r
		}
	}
	file := path.Clean(specFile)
	proofs := make([]SpecProof, 0, len(ids))
	for _, id := range ids {
		ref := file + "#" + id
		proof := SpecProof{ID: id}
		seen := map[string]bool{}
		for _, f := range m.Features {
			if !containsSpec(f.Specs, ref) {
				continue
			}
			for _, name := range f.Drivers {
				r, ok := passed[name]
				if !ok || seen[name] {
					continue
				}
				seen[name] = true
				if cases := casesNaming(r.Cases, id); len(cases) > 0 {
					proof.ProvenBy = append(proof.ProvenBy, DriverProof{Name: r.Name, Kind: r.Kind, Cases: cases})
				}
			}
		}
		if len(proof.ProvenBy) == 0 {
			for _, u := range unproven.Specs {
				if specRefEqual(u.Spec, ref) {
					proof.Reason = strings.TrimSpace(u.Reason)
					break
				}
			}
		}
		proofs = append(proofs, proof)
	}
	return proofs
}

// casesNaming lists the passing, non-skipped cases whose name carries id.
func casesNaming(cases []CaseResult, id string) []string {
	var names []string
	for _, c := range cases {
		if !c.Passed || c.Skipped {
			continue
		}
		for _, named := range CaseSpecIDs(c.Name) {
			if named == id {
				names = append(names, c.Name)
				break
			}
		}
	}
	return names
}

func containsSpec(specs []string, ref string) bool {
	for _, s := range specs {
		if specRefEqual(s, ref) {
			return true
		}
	}
	return false
}

func specRefEqual(a, b string) bool {
	fileA, idA, okA := strings.Cut(a, "#")
	fileB, idB, okB := strings.Cut(b, "#")
	return okA && okB && idA == idB && path.Clean(fileA) == path.Clean(fileB)
}

// NeedsRecording reports whether a driver kind has screens to record.
func NeedsRecording(kind string) bool {
	return kind == DriverPlaywright || kind == DriverAndroid
}

// IsRecording reports whether an artifact is a video or a screenshot.
func IsRecording(file string) bool {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".webm", ".mp4", ".mov", ".png", ".jpg", ".jpeg", ".gif":
		return true
	}
	return false
}
