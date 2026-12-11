package githubpr

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// SourceContext is supporting evidence only; the diff remains the review scope.
// Files contain complete UTF-8 content. Gaps disclose unavailable evidence.
type SourceContext struct {
	Repository string       `json:"repository"`
	Revision   string       `json:"revision"`
	Files      []SourceFile `json:"files"`
	Gaps       []SourceGap  `json:"gaps"`
}
type SourceFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	SHA     string `json:"sha"`
}
type SourceGapCode string

const (
	SourceGapCodeDeletedAtHead           SourceGapCode = "deleted_at_head"
	SourceGapCodeSourceByteBudget        SourceGapCode = "source_byte_budget_exhausted"
	SourceGapCodeGapLimit                SourceGapCode = "gap_limit_reached"
	SourceGapCodePinnedCommitUnavailable SourceGapCode = "pinned_commit_unavailable"
	SourceGapCodeSourceFileLimit         SourceGapCode = "source_file_limit_reached"
	SourceGapCodeSourceMissing           SourceGapCode = "source_missing"
	SourceGapCodeSourceUnavailable       SourceGapCode = "source_unavailable"
	SourceGapCodeStaticResolution        SourceGapCode = "static_resolution_incomplete"
	SourceGapCodeDependencyDepthLimit    SourceGapCode = "dependency_depth_limit_reached"
	SourceGapCodeUnsafeDependency        SourceGapCode = "unsafe_dependency_path"
	SourceGapCodeDependencyEscapesRepo   SourceGapCode = "dependency_escapes_repository"
	SourceGapCodeDependencyQueueLimit    SourceGapCode = "dependency_queue_limit_reached"
	SourceGapCodeEncodedInputBudget       SourceGapCode = "encoded_input_budget_reached"
	SourceGapCodeUnknown                 SourceGapCode = "unknown"
)

type SourceGap struct {
	Path     string         `json:"path"`
	Code     SourceGapCode  `json:"code"`
	Reason   string         `json:"reason"`
	Advisory bool           `json:"advisory,omitempty"`
}

const (
	sourceFileLimit    = 64
	sourceRequestLimit = 256
	sourceDepthLimit   = 8
	sourceByteLimit    = 512 << 10
)

var sourceTimeLimit = 2 * time.Minute

var errSourceIntegrity = errors.New("GitHub source integrity mismatch")
var errSourceUnavailable = errors.New("source unavailable or acquisition limit reached")

type treeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int    `json:"size"`
}
type sourceReader struct {
	client   Client
	ctx      context.Context
	repo     string
	requests int
	trees    map[string]map[string]treeEntry
}

func (r *sourceReader) get(kind, sha string, limit int, result any) error {
	if !shaPattern.MatchString(sha) {
		return errSourceIntegrity
	}
	if r.requests >= sourceRequestLimit || r.ctx.Err() != nil {
		return errSourceUnavailable
	}
	r.requests++
	b, err := r.client.transport(r.ctx, "GET", "repos/"+r.repo+"/git/"+kind+"/"+sha, "application/vnd.github+json", nil, limit)
	if err != nil {
		return errSourceUnavailable
	}
	if json.Unmarshal(b, result) != nil {
		return errSourceIntegrity
	}
	return nil
}
func safeSourcePath(p string) bool {
	if p == "" || len(p) > 4096 || !utf8.ValidString(p) || path.IsAbs(p) || path.Clean(p) != p {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "." || part == ".." || part == "" {
			return false
		}
	}
	for _, c := range p {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return false
		}
	}
	return true
}
func (r *sourceReader) tree(sha string) (map[string]treeEntry, error) {
	if cached, ok := r.trees[sha]; ok {
		return cached, nil
	}
	var result struct {
		SHA       string      `json:"sha"`
		Truncated bool        `json:"truncated"`
		Tree      []treeEntry `json:"tree"`
	}
	if err := r.get("trees", sha, metadataLimit, &result); err != nil {
		return nil, err
	}
	if result.SHA != sha || result.Tree == nil {
		return nil, errSourceIntegrity
	}
	if result.Truncated {
		return nil, errSourceUnavailable
	}
	entries := map[string]treeEntry{}
	seen := map[string]struct{}{}
	for _, e := range result.Tree {
		if strings.Contains(e.Path, "/") || !shaPattern.MatchString(e.SHA) || e.Size < 0 {
			return nil, errSourceIntegrity
		}
		if _, exists := seen[e.Path]; exists {
			return nil, errSourceIntegrity
		}
		seen[e.Path] = struct{}{}
		if !safeSourcePath(e.Path) {
			continue
		}
		entries[e.Path] = e
	}
	r.trees[sha] = entries
	return entries, nil
}
func (r *sourceReader) lookup(root, p string) (treeEntry, bool, error) {
	parts := strings.Split(p, "/")
	sha := root
	for i, part := range parts {
		entries, err := r.tree(sha)
		if err != nil {
			return treeEntry{}, false, err
		}
		e, ok := entries[part]
		if !ok {
			return treeEntry{}, false, nil
		}
		if i == len(parts)-1 {
			return e, true, nil
		}
		if e.Type != "tree" || e.Mode != "040000" {
			return treeEntry{}, false, errSourceUnavailable
		}
		sha = e.SHA
	}
	return treeEntry{}, false, nil
}
func (r *sourceReader) blob(e treeEntry, budget int) (string, error) {
	if e.Size > budget {
		return "", errSourceUnavailable
	}
	var result struct {
		SHA      string `json:"sha"`
		Size     int    `json:"size"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	// JSON/base64 overhead is bounded independently of the caller's source budget.
	if err := r.get("blobs", e.SHA, 2*sourceByteLimit+metadataLimit, &result); err != nil {
		return "", err
	}
	if result.SHA != e.SHA || result.Size != e.Size || result.Encoding != "base64" {
		return "", errSourceIntegrity
	}
	b, err := base64.StdEncoding.DecodeString(result.Content)
	if err != nil || len(b) != e.Size {
		return "", errSourceIntegrity
	}
	hash := sha1.New()
	fmt.Fprintf(hash, "blob %d\x00", len(b))
	hash.Write(b)
	if fmt.Sprintf("%x", hash.Sum(nil)) != e.SHA {
		return "", errSourceIntegrity
	}
	if !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
		return "", errSourceUnavailable
	}
	return string(b), nil
}

// ReadContext reads complete files at the sealed fork head, never at a branch.
// maxBytes limits content bytes, not serialized metadata; callers must bound the
// complete serialized review separately. Source budgets and traversal limits
// produce gaps; acquisition deadline/cancellation and integrity failures return errors.
func (c Client) ReadContext(ctx context.Context, s Snapshot, maxBytes int) (SourceContext, error) {
	if !validSnapshot(s) {
		return SourceContext{}, errors.New("invalid or modified GitHub snapshot")
	}
	if err := ctx.Err(); err != nil {
		return SourceContext{}, err
	}
	changed, deleted, err := changedSourcePaths(s.Diff)
	if err != nil {
		return SourceContext{}, err
	}
	out := SourceContext{Repository: s.identity.Head.Repo.FullName, Revision: s.Head, Files: []SourceFile{}, Gaps: []SourceGap{}}
	note := func(p string, code SourceGapCode, reason string, advisory bool) {
		if len(out.Gaps) < sourceFileLimit {
			out.Gaps = append(out.Gaps, SourceGap{Path: p, Code: code, Reason: reason, Advisory: advisory})
			return
		}
		out.Gaps[sourceFileLimit-1] = SourceGap{Code: SourceGapCodeGapLimit, Reason: "gap limit reached; additional source limitations not enumerated"}
	}
	gap := func(p string, code SourceGapCode, reason string) { note(p, code, reason, false) }
	for _, p := range deleted {
		note(p, SourceGapCodeDeletedAtHead, "deleted at reviewed head; no head source", true)
	}
	if len(changed) == 0 {
		return out, nil
	}
	if maxBytes <= 0 {
		gap("", SourceGapCodeSourceByteBudget, "source byte budget exhausted")
		return out, nil
	}
	if maxBytes > sourceByteLimit {
		maxBytes = sourceByteLimit
	}
	acquisitionCtx, cancel := context.WithTimeout(ctx, sourceTimeLimit)
	defer cancel()
	r := sourceReader{client: c, ctx: acquisitionCtx, repo: out.Repository, trees: map[string]map[string]treeEntry{}}
	var commit struct {
		SHA  string `json:"sha"`
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err = r.get("commits", s.Head, metadataLimit, &commit); err != nil {
		if errors.Is(err, errSourceIntegrity) {
			return SourceContext{}, err
		}
		if acquisitionErr := acquisitionCtx.Err(); acquisitionErr != nil {
			return SourceContext{}, acquisitionErr
		}
		gap("", SourceGapCodePinnedCommitUnavailable, "pinned commit unavailable")
		return out, nil
	}
	if commit.SHA != s.Head || !shaPattern.MatchString(commit.Tree.SHA) {
		return SourceContext{}, errSourceIntegrity
	}
	type pending struct {
		p          string
		depth      int
		dependency bool
	}
	queue := []pending{}
	for _, p := range changed {
		queue = append(queue, pending{p: p})
	}
	seen := map[string]bool{}
	used := 0
	for len(queue) > 0 {
		if acquisitionErr := acquisitionCtx.Err(); acquisitionErr != nil {
			return SourceContext{}, acquisitionErr
		}
		item := queue[0]
		queue = queue[1:]
		if seen[item.p] {
			continue
		}
		seen[item.p] = true
		if len(seen) > sourceFileLimit {
			gap("", SourceGapCodeSourceFileLimit, "source file limit reached; remaining paths not read")
			break
		}
		candidates := []string{item.p}
		if item.dependency {
			candidates = dependencyCandidates(item.p)
		}
		var entry treeEntry
		resolved := ""
		for _, candidate := range candidates {
			e, ok, lookupErr := r.lookup(commit.Tree.SHA, candidate)
			if errors.Is(lookupErr, errSourceIntegrity) {
				return SourceContext{}, lookupErr
			}
			if acquisitionErr := acquisitionCtx.Err(); acquisitionErr != nil {
				return SourceContext{}, acquisitionErr
			}
			if lookupErr != nil {
				break
			}
			if ok && e.Type == "blob" && (e.Mode == "100644" || e.Mode == "100755") {
				entry = e
				resolved = candidate
				break
			}
			if ok && e.Type != "tree" {
				break
			}
		}
		if resolved == "" {
			gap(item.p, SourceGapCodeSourceMissing, "source missing, non-regular or unavailable")
			continue
		}
		if resolved != item.p && seen[resolved] {
			continue
		}
		seen[resolved] = true
		content, readErr := r.blob(entry, maxBytes-used)
		if errors.Is(readErr, errSourceIntegrity) {
			return SourceContext{}, readErr
		}
		if acquisitionErr := acquisitionCtx.Err(); acquisitionErr != nil {
			return SourceContext{}, acquisitionErr
		}
		if readErr != nil {
			gap(resolved, SourceGapCodeSourceUnavailable, "complete source unavailable, non-text or over budget")
			continue
		}
		used += len(content)
		out.Files = append(out.Files, SourceFile{Path: resolved, Content: content, SHA: entry.SHA})
		if !isJSSource(resolved) {
			continue
		}
		refs, limited := staticReferences(content)
		if limited {
			note(resolved, SourceGapCodeStaticResolution, "static JS/TS resolution only; package, alias or dynamic references are not resolved", true)
		}
		for _, ref := range refs {
			if item.depth >= sourceDepthLimit {
				gap(resolved, SourceGapCodeDependencyDepthLimit, "dependency depth limit reached")
				break
			}
			if !safeReference(ref) {
				gap(resolved, SourceGapCodeUnsafeDependency, "unsupported or unsafe dependency path")
				continue
			}
			p := path.Join(path.Dir(resolved), ref)
			if !safeSourcePath(p) {
				gap(resolved, SourceGapCodeDependencyEscapesRepo, "dependency escapes repository or has unsupported path")
				continue
			}
			if len(queue) >= sourceFileLimit {
				gap("", SourceGapCodeDependencyQueueLimit, "dependency queue limit reached")
				break
			}
			queue = append(queue, pending{p: p, depth: item.depth + 1, dependency: true})
		}
	}
	if acquisitionErr := acquisitionCtx.Err(); acquisitionErr != nil {
		return SourceContext{}, acquisitionErr
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
	sort.Slice(out.Gaps, func(i, j int) bool {
		if out.Gaps[i].Path == out.Gaps[j].Path {
			return out.Gaps[i].Reason < out.Gaps[j].Reason
		}
		return out.Gaps[i].Path < out.Gaps[j].Path
	})
	return out, nil
}
func changedSourcePaths(diff string) ([]string, []string, error) {
	changed, deleted := map[string]bool{}, map[string]bool{}
	old := ""
	inHeader := false
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			inHeader = true
			old = ""
			continue
		}
		if strings.HasPrefix(line, "@@ ") {
			inHeader = false
		}
		if !inHeader {
			continue
		}
		if strings.HasPrefix(line, "--- ") {
			p, err := decodeDiffPath(strings.TrimPrefix(line, "--- "), "a/")
			if err != nil {
				return nil, nil, err
			}
			old = p
		}
		if strings.HasPrefix(line, "+++ ") {
			p, err := decodeDiffPath(strings.TrimPrefix(line, "+++ "), "b/")
			if err != nil {
				return nil, nil, err
			}
			if p == "" {
				if old == "" {
					return nil, nil, errSourceIntegrity
				}
				deleted[old] = true
			} else {
				changed[p] = true
			}
		}
	}
	sorted := func(m map[string]bool) []string {
		result := []string{}
		for p := range m {
			result = append(result, p)
		}
		sort.Strings(result)
		return result
	}
	return sorted(changed), sorted(deleted), nil
}
func decodeDiffPath(raw, prefix string) (string, error) {
	if raw == "/dev/null" {
		return "", nil
	}
	if strings.HasPrefix(raw, `"`) {
		p, err := strconv.Unquote(raw)
		if err != nil {
			return "", errSourceIntegrity
		}
		raw = p
	}
	if !strings.HasPrefix(raw, prefix) {
		return "", errSourceIntegrity
	}
	p := strings.TrimPrefix(raw, prefix)
	if !safeSourcePath(p) {
		return "", errSourceIntegrity
	}
	return p, nil
}
func isJSSource(p string) bool {
	switch path.Ext(p) {
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts":
		return true
	}
	return false
}
func safeReference(ref string) bool {
	return (strings.HasPrefix(ref, "./") || strings.HasPrefix(ref, "../")) && !strings.ContainsAny(ref, "\\%?#:") && !strings.ContainsFunc(ref, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}
func dependencyCandidates(p string) []string {
	result := []string{p}
	ext := path.Ext(p)
	stem := strings.TrimSuffix(p, ext)
	switch ext {
	case ".js":
		result = append(result, stem+".ts", stem+".tsx")
	case ".mjs":
		result = append(result, stem+".mts")
	case ".cjs":
		result = append(result, stem+".cts")
	}
	if ext == "" {
		for _, extension := range []string{".js", ".ts", ".jsx", ".tsx", ".mjs", ".cjs", ".json"} {
			result = append(result, p+extension)
		}
	}
	for _, extension := range []string{".js", ".ts", ".jsx", ".tsx", ".mjs", ".cjs", ".json"} {
		result = append(result, p+"/index"+extension)
	}
	return result
}

var staticRefPattern = regexp.MustCompile(`(?m)(?:\bfrom\s*|\bimport\s*|\brequire\s*\(\s*|\bimport\s*\(\s*)['"]([^'"\r\n]+)['"]`)
var unresolvedRefPattern = regexp.MustCompile(`\b(?:require|import|use)\s*\(`)

func staticReferences(content string) ([]string, bool) {
	refs := map[string]bool{}
	limited := unresolvedRefPattern.MatchString(staticRefPattern.ReplaceAllString(content, ""))
	for _, m := range staticRefPattern.FindAllStringSubmatch(content, -1) {
		if strings.HasPrefix(m[1], "./") || strings.HasPrefix(m[1], "../") {
			refs[m[1]] = true
		} else {
			limited = true
		}
	}
	result := []string{}
	for ref := range refs {
		result = append(result, ref)
	}
	sort.Strings(result)
	return result, limited
}
