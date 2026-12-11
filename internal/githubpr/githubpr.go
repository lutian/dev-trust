// Package githubpr reads GitHub.com pull requests without checking out code.
package githubpr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	metadataLimit = 1 << 20
	diffLimit     = 4 << 20
	// MaxCommentBytes is the all-or-nothing byte limit for a single comment.
	MaxCommentBytes = 64 << 10
	requestTimeout  = 30 * time.Second
)

var (
	urlPattern        = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9_.-]{1,100})/pull/([1-9][0-9]*)/?$`)
	shaPattern        = regexp.MustCompile(`^[0-9a-f]{40}$`)
	refPattern        = regexp.MustCompile(`^[^\x00-\x20\x7f]+$`)
	diffHeaderPattern = regexp.MustCompile(`^diff --git (?:a/.+|"a/.+") (?:b/.+|"b/.+")$`)
	hunkPattern       = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@(?:.*)$`)
)

// Target identifies a pull request on GitHub.com. Owner and Repo are lowercase.
type Target struct {
	Owner, Repo string
	Number      int
}

// ParseURL accepts only canonical HTTPS GitHub.com PR URLs, with an optional
// trailing slash. It rejects queries, fragments, escaped paths and credentials.
func ParseURL(raw string) (Target, error) {
	m := urlPattern.FindStringSubmatch(raw)
	if m == nil || m[2] == "." || m[2] == ".." || strings.HasSuffix(m[1], "-") {
		return Target{}, errors.New("invalid GitHub pull request URL")
	}
	n, err := strconv.Atoi(m[3])
	if err != nil {
		return Target{}, errors.New("invalid GitHub pull request number")
	}
	return Target{strings.ToLower(m[1]), strings.ToLower(m[2]), n}, nil
}

// Snapshot exposes review inputs. Treat it as immutable: modifications are
// rejected by EnsureCurrent and Comment. Only Fetch can create a valid snapshot.
type Snapshot struct {
	Target                        Target
	Head, Base, Body, Diff, Title string
	identity                      metadata
	diffHash                      [32]byte
}

type repository struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
}
type branch struct {
	SHA  string     `json:"sha"`
	Ref  string     `json:"ref"`
	Repo repository `json:"repo"`
}
type metadata struct {
	ID           int64  `json:"id"`
	Number       int    `json:"number"`
	State        string `json:"state"`
	Title        string `json:"title"`
	Body         string `json:"body"`
	ChangedFiles int    `json:"changed_files"`
	Base         branch `json:"base"`
	Head         branch `json:"head"`
}

// Client uses the configured gh authentication. Its zero value is usable.
// Requests have a fixed 30-second timeout and bounded response sizes.
type Client struct {
	run func(context.Context, []string, []byte, int) ([]byte, error)
}

func canonical(t Target) bool {
	parsed, err := ParseURL(fmt.Sprintf("https://github.com/%s/%s/pull/%d", t.Owner, t.Repo, t.Number))
	return err == nil && parsed == t
}

func (c Client) request(ctx context.Context, t Target, method, accept string, input []byte, limit int) ([]byte, error) {
	if !canonical(t) {
		return nil, errors.New("invalid GitHub pull request target")
	}
	route := fmt.Sprintf("repos/%s/%s/pulls/%d", t.Owner, t.Repo, t.Number)
	if method == "POST" {
		route = fmt.Sprintf("repos/%s/%s/issues/%d/comments", t.Owner, t.Repo, t.Number)
	}
	return c.transport(ctx, method, route, accept, input, limit)
}

func (c Client) transport(ctx context.Context, method, route, accept string, input []byte, limit int) ([]byte, error) {
	args := []string{"api", "--hostname", "github.com", "--method", method, route, "--header", "Accept: " + accept}
	if input != nil {
		args = append(args, "--input", "-")
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	run := c.run
	if run == nil {
		run = runGH
	}
	out, err := run(ctx, args, input, limit)
	if err != nil || ctx.Err() != nil {
		return nil, errors.New("GitHub request failed (check gh authentication and connectivity)")
	}
	if len(out) == 0 || len(out) > limit {
		return nil, errors.New("GitHub response is empty or exceeds the size limit")
	}
	return out, nil
}

type cappedOutput struct {
	buffer bytes.Buffer // Named field: embedding Buffer would expose ReadFrom and bypass Write's cap.
	limit  int
	cancel context.CancelFunc
}

func (w *cappedOutput) Len() int { return w.buffer.Len() }
func (w *cappedOutput) Write(p []byte) (int, error) {
	if len(p) > w.limit-w.Len() {
		w.cancel()
		return 0, errors.New("response limit exceeded")
	}
	return w.buffer.Write(p)
}
func runGH(ctx context.Context, args []string, input []byte, limit int) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Stdin = bytes.NewReader(input)
	stdout := &cappedOutput{limit: limit, cancel: cancel}
	stderr := &cappedOutput{limit: metadataLimit, cancel: cancel}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// Bound pipe-draining even if a descendant retains an inherited descriptor.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return nil, errors.New("gh failed")
	}
	return stdout.buffer.Bytes(), nil
}

func (c Client) readMetadata(ctx context.Context, t Target) (metadata, error) {
	out, err := c.request(ctx, t, "GET", "application/vnd.github+json", nil, metadataLimit)
	if err != nil {
		return metadata{}, err
	}
	var m metadata
	var fields map[string]json.RawMessage
	if json.Unmarshal(out, &fields) != nil || json.Unmarshal(out, &m) != nil {
		return metadata{}, errors.New("invalid GitHub pull request metadata")
	}
	for _, key := range []string{"id", "number", "state", "title", "body", "changed_files", "base", "head"} {
		v, ok := fields[key]
		if !ok || (string(v) == "null" && key != "body") {
			return metadata{}, errors.New("incomplete GitHub pull request metadata")
		}
	}
	if m.ID <= 0 || m.Number != t.Number || m.State != "open" || strings.TrimSpace(m.Title) == "" || m.ChangedFiles <= 0 || m.ChangedFiles > diffLimit/20 {
		return metadata{}, errors.New("GitHub pull request is unavailable or not open")
	}
	for _, b := range []branch{m.Base, m.Head} {
		parts := strings.Split(b.Repo.FullName, "/")
		if !shaPattern.MatchString(b.SHA) || !refPattern.MatchString(b.Ref) || b.Repo.ID <= 0 || len(parts) != 2 {
			return metadata{}, errors.New("incomplete GitHub pull request identity")
		}
		if _, err := ParseURL("https://github.com/" + b.Repo.FullName + "/pull/1"); err != nil {
			return metadata{}, errors.New("invalid GitHub repository identity")
		}
	}
	m.Base.Repo.FullName = strings.ToLower(m.Base.Repo.FullName)
	m.Head.Repo.FullName = strings.ToLower(m.Head.Repo.FullName)
	if m.Base.Repo.FullName != t.Owner+"/"+t.Repo {
		return metadata{}, errors.New("GitHub pull request target mismatch")
	}
	return m, nil
}

// Fetch sandwiches a bounded raw diff between two matching metadata reads.
// Only complete textual hunks are accepted; binary and patchless records fail closed.
func (c Client) Fetch(ctx context.Context, t Target) (Snapshot, error) {
	before, err := c.readMetadata(ctx, t)
	if err != nil {
		return Snapshot{}, err
	}
	diff, err := c.request(ctx, t, "GET", "application/vnd.github.diff", nil, diffLimit)
	if err != nil {
		return Snapshot{}, err
	}
	if !validDiff(string(diff), before.ChangedFiles) {
		return Snapshot{}, errors.New("GitHub diff is incomplete, unsupported, or unavailable")
	}
	after, err := c.readMetadata(ctx, t)
	if err != nil {
		return Snapshot{}, err
	}
	if before != after {
		return Snapshot{}, errors.New("GitHub pull request changed during fetch")
	}
	return Snapshot{Target: t, Head: before.Head.SHA, Base: before.Base.SHA, Body: before.Body, Title: before.Title, Diff: string(diff), identity: before, diffHash: sha256.Sum256(diff)}, nil
}

// EnsureCurrent rejects modified snapshots and changed review inputs on GitHub.
// This is a preflight, not an atomic compare-and-post guarantee from GitHub.
func (c Client) EnsureCurrent(ctx context.Context, s Snapshot) error {
	if !validSnapshot(s) {
		return errors.New("invalid or modified GitHub snapshot")
	}
	m := s.identity
	current, err := c.readMetadata(ctx, s.Target)
	if err != nil {
		return err
	}
	if current != m {
		return errors.New("GitHub pull request changed since review")
	}
	return nil
}

func validSnapshot(s Snapshot) bool {
	m := s.identity
	return m.ID != 0 && canonical(s.Target) && m.Number == s.Target.Number && m.Base.Repo.FullName == s.Target.Owner+"/"+s.Target.Repo && s.Head == m.Head.SHA && s.Base == m.Base.SHA && s.Body == m.Body && s.Title == m.Title && sha256.Sum256([]byte(s.Diff)) == s.diffHash
}

// Comment rechecks review inputs, then makes exactly one explicit POST. A failed
// or ambiguous POST is never retried: it may already have created a comment.
func (c Client) Comment(ctx context.Context, s Snapshot, body string) (string, error) {
	if strings.TrimSpace(body) == "" || len(body) > MaxCommentBytes {
		return "", errors.New("comment is empty or exceeds the size limit")
	}
	if err := c.EnsureCurrent(ctx, s); err != nil {
		return "", err
	}
	input, err := json.Marshal(struct {
		Body string `json:"body"`
	}{body})
	if err != nil {
		return "", errors.New("invalid comment")
	}
	out, err := c.request(ctx, s.Target, "POST", "application/vnd.github+json", input, metadataLimit)
	if err != nil {
		return "", err
	}
	var result struct {
		URL string `json:"html_url"`
	}
	if json.Unmarshal(out, &result) != nil || !validCommentURL(result.URL, s.Target) {
		return "", errors.New("GitHub comment response is invalid; comment may have been posted (not retried)")
	}
	return result.URL, nil
}
func validCommentURL(raw string, t Target) bool {
	parts := strings.Split(raw, "#issuecomment-")
	if len(parts) != 2 || parts[1] == "" || parts[1][0] == '0' {
		return false
	}
	for _, ch := range parts[1] {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	parsed, err := ParseURL(parts[0])
	return err == nil && parsed == t
}

// GitHub's diff format offers no completeness token. Count file records against
// changed_files and check every hunk's declared old/new line totals. This catches
// missing files and truncated hunks, not an upstream omission of an entire hunk.
func validDiff(diff string, files int) bool {
	if !strings.HasPrefix(diff, "diff --git ") || !strings.HasSuffix(diff, "\n") || strings.ContainsRune(diff, 0) {
		return false
	}
	lines := strings.Split(strings.TrimSuffix(diff, "\n"), "\n")
	records, hunks := 0, 0
	seen := make(map[string]bool)
	oldHeader, newHeader := false, false
	for i := 0; i < len(lines); {
		line := lines[i]
		if strings.HasPrefix(line, "diff --git ") {
			if (records > 0 && hunks == 0) || !diffHeaderPattern.MatchString(line) || seen[line] {
				return false
			}
			seen[line] = true
			records++
			hunks = 0
			oldHeader = false
			newHeader = false
			i++
			continue
		}
		if strings.HasPrefix(line, "--- ") && hunks == 0 {
			oldHeader = true
			i++
			continue
		}
		if strings.HasPrefix(line, "+++ ") && hunks == 0 {
			newHeader = true
			i++
			continue
		}
		if strings.HasPrefix(line, "@@ ") {
			m := hunkPattern.FindStringSubmatch(line)
			if m == nil || !oldHeader || !newHeader {
				return false
			}
			counts := [2]int{}
			for j, k := range []int{2, 4} {
				counts[j] = 1
				if m[k] != "" {
					n, err := strconv.Atoi(m[k])
					if err != nil || n > diffLimit {
						return false
					}
					counts[j] = n
				}
			}
			i++
			hunks++
			changed := false
			for counts[0] > 0 || counts[1] > 0 {
				if i >= len(lines) || lines[i] == "" {
					return false
				}
				l := lines[i]
				i++
				switch l[0] {
				case ' ':
					counts[0]--
					counts[1]--
				case '-':
					counts[0]--
					changed = true
				case '+':
					counts[1]--
					changed = true
				default:
					return false
				}
				if counts[0] < 0 || counts[1] < 0 {
					return false
				}
				if i < len(lines) && lines[i] == `\ No newline at end of file` {
					i++
				}
			}
			if !changed {
				return false
			}
			continue
		}
		if hunks == 0 {
			allowed := false
			for _, prefix := range []string{"index ", "new file mode ", "deleted file mode ", "old mode ", "new mode ", "similarity index ", "rename from ", "rename to ", "copy from ", "copy to "} {
				if strings.HasPrefix(line, prefix) {
					allowed = true
					break
				}
			}
			if allowed {
				i++
				continue
			}
		}
		return false
	}
	return records == files && hunks > 0
}
