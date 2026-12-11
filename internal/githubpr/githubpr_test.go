package githubpr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const patch = "diff --git a/a.txt b/a.txt\nindex 1111111..2222222 100644\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old\n+new\n"

var target = Target{Owner: "owner", Repo: "repo", Number: 12}

func fixtureMetadata() map[string]any {
	return map[string]any{"id": 123, "number": 12, "state": "open", "title": "Review me", "body": "untrusted --hostname evil.example", "changed_files": 1,
		"base": map[string]any{"sha": strings.Repeat("a", 40), "ref": "main", "repo": map[string]any{"id": 1, "full_name": "owner/repo"}},
		"head": map[string]any{"sha": strings.Repeat("b", 40), "ref": "topic", "repo": map[string]any{"id": 2, "full_name": "fork/repo"}}}
}
func encoded(m map[string]any) string { b, _ := json.Marshal(m); return string(b) }

type call struct {
	args  []string
	input string
	limit int
}
type response struct {
	text string
	err  error
}

func fake(responses ...response) (Client, *[]call) {
	calls := []call{}
	return Client{run: func(ctx context.Context, args []string, input []byte, limit int) ([]byte, error) {
		calls = append(calls, call{append([]string{}, args...), string(input), limit})
		if _, ok := ctx.Deadline(); !ok {
			return nil, errors.New("missing deadline")
		}
		if len(responses) == 0 {
			return nil, errors.New("unexpected invocation")
		}
		r := responses[0]
		responses = responses[1:]
		return []byte(r.text), r.err
	}}, &calls
}
func goodResponses() []response {
	m := encoded(fixtureMetadata())
	return []response{{text: m}, {text: patch}, {text: m}}
}
func TestParseURL(t *testing.T) {
	for _, s := range []string{"https://github.com/Owner/Repo/pull/12", "https://github.com/Owner/Repo/pull/12/"} {
		got, err := ParseURL(s)
		if err != nil || got != target {
			t.Fatalf("%s: %#v %v", s, got, err)
		}
	}
	for _, s := range []string{"http://github.com/owner/repo/pull/12", "https://evil.example/owner/repo/pull/12", "https://github.com.evil/owner/repo/pull/12", "https://user@github.com/owner/repo/pull/12", "https://github.com:443/owner/repo/pull/12", "https://github.com/owner/repo/pull/12?q=1", "https://github.com/owner/repo/pull/12?", "https://github.com/owner/repo/pull/12#", "https://github.com/owner/repo/pull/0", "https://github.com/owner/repo/pull/01", "https://github.com/owner/repo/pull/-1", "https://github.com/owner/repo/pull/999999999999999999999", "https://github.com/owner/repo/pull/12/files", "https://github.com/owner/../pull/12", "https://github.com/owner/re%70o/pull/12", "https://github.com/owner//repo/pull/12", "https://github.com/-owner/repo/pull/12", " https://github.com/owner/repo/pull/12"} {
		if got, err := ParseURL(s); err == nil || got != (Target{}) {
			t.Errorf("accepted %q: %#v %v", s, got, err)
		}
	}
}
func TestFetchAndComment(t *testing.T) {
	rs := goodResponses()
	rs = append(rs, response{text: encoded(fixtureMetadata())}, response{text: `{"html_url":"https://github.com/owner/repo/pull/12#issuecomment-42"}`})
	c, calls := fake(rs...)
	s, err := c.Fetch(context.Background(), target)
	if err != nil {
		t.Fatal(err)
	}
	if s.Target != target || s.Head != strings.Repeat("b", 40) || s.Base != strings.Repeat("a", 40) || s.Body != fixtureMetadata()["body"] || s.Diff != patch || s.Title != "Review me" {
		t.Fatalf("bad snapshot: %#v", s)
	}
	link, err := c.Comment(context.Background(), s, "verdict\n--hostname evil.example")
	if err != nil || link != "https://github.com/owner/repo/pull/12#issuecomment-42" {
		t.Fatalf("%q %v", link, err)
	}
	if len(*calls) != 5 {
		t.Fatalf("calls: %#v", calls)
	}
	for i, cl := range *calls {
		method, route, accept := "GET", "repos/owner/repo/pulls/12", "application/vnd.github+json"
		if i == 1 {
			accept = "application/vnd.github.diff"
		}
		if i == 4 {
			method = "POST"
			route = "repos/owner/repo/issues/12/comments"
		}
		want := []string{"api", "--hostname", "github.com", "--method", method, route, "--header", "Accept: " + accept}
		if i == 4 {
			want = append(want, "--input", "-")
		}
		if !reflect.DeepEqual(cl.args, want) || cl.limit <= 0 {
			t.Errorf("call %d: %#v", i, cl)
		}
		if i != 4 && cl.input != "" {
			t.Error("GET has input")
		}
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte((*calls)[4].input), &payload); err != nil || payload["body"] != "verdict\n--hostname evil.example" || len(payload) != 1 {
		t.Fatalf("payload %#v %v", payload, err)
	}
}
func TestFetchRejects(t *testing.T) {
	m := encoded(fixtureMetadata())
	cases := map[string][]response{
		"missing": {{text: `{}`}}, "empty": {{text: m}, {text: ""}},
		"empty hunk":              {{text: m}, {text: "diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -0,0 +0,0 @@\n"}},
		"context only":            {{text: m}, {text: "diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -1 +1 @@\n same\n"}},
		"bad header":              {{text: m}, {text: strings.Replace(patch, "diff --git a/a.txt b/a.txt", "diff --git invalid", 1)}},
		"no final newline":        {{text: m}, {text: strings.TrimSuffix(patch, "\n")}},
		"binary patch":            {{text: m}, {text: "diff --git a/a b/a\nGIT binary patch\nliteral 1\nx\n"}},
		"patchless rename":        {{text: m}, {text: "diff --git a/a b/b\nsimilarity index 100%\nrename from a\nrename to b\n"}},
		"hunk overflow":           {{text: m}, {text: strings.Replace(patch, "@@ -1 +1 @@", "@@ -1,999999999999999999999999 +1 @@", 1)}},
		"extra content":           {{text: m}, {text: patch + "+extra\n"}},
		"missing headers":         {{text: m}, {text: strings.Replace(patch, "--- a/a.txt\n+++ b/a.txt\n", "", 1)}},
		"negative hunk count":     {{text: m}, {text: strings.Replace(patch, "@@ -1 +1 @@", "@@ -1,0 +1 @@", 1)}},
		"missing second metadata": {{text: m}, {text: patch}, {text: ""}},
		"duplicate files":         {{text: func() string { v := fixtureMetadata(); v["changed_files"] = 2; return encoded(v) }()}, {text: patch + patch}},
		"partial hunk":            {{text: m}, {text: strings.Replace(patch, "+new\n", "", 1)}},
		"partial record":          {{text: m}, {text: patch + "diff --git a/b b/b\n"}}, "binary": {{text: m}, {text: "diff --git a/a b/a\nBinary files a/a and b/a differ\n"}},
		"oversized metadata": {{text: strings.Repeat("x", metadataLimit+1)}}, "oversized diff": {{text: m}, {text: strings.Repeat("x", diffLimit+1)}},
		"unavailable": {{text: m}, {err: errors.New("SECRET provider stderr")}}, "malformed": {{text: m + `{}`}},
	}
	for _, field := range []string{"id", "number", "state", "title", "body", "changed_files", "base", "head"} {
		v := fixtureMetadata()
		delete(v, field)
		cases["missing "+field] = []response{{text: encoded(v)}}
	}
	for _, field := range []string{"id", "number", "state", "title", "body", "changed_files", "base sha", "base ref", "base repo", "head sha", "head ref", "head repo", "base repo id", "head repo id"} {
		v := fixtureMetadata()
		switch field {
		case "id":
			v[field] = 124
		case "number":
			v[field] = 13
		case "state":
			v[field] = "closed"
		case "title", "body":
			v[field] = "changed"
		case "changed_files":
			v[field] = 2
		default:
			p := strings.Split(field, " ")
			side := v[p[0]].(map[string]any)
			if len(p) == 3 {
				side["repo"].(map[string]any)["id"] = 99
			} else if p[1] == "repo" {
				side["repo"].(map[string]any)["full_name"] = "other/repo"
			} else {
				side[p[1]] = "changed"
			}
		}
		cases["drift "+field] = []response{{text: m}, {text: patch}, {text: encoded(v)}}
	}
	for _, field := range []string{"base", "head"} {
		v := fixtureMetadata()
		v[field].(map[string]any)["repo"] = nil
		cases["missing repo "+field] = []response{{text: encoded(v)}}
	}
	v := fixtureMetadata()
	v["base"].(map[string]any)["repo"].(map[string]any)["full_name"] = "elsewhere/repo"
	cases["wrong target"] = []response{{text: encoded(v)}}
	v = fixtureMetadata()
	v["changed_files"] = 2
	cases["file count"] = []response{{text: encoded(v)}, {text: patch}}
	for name, rs := range cases {
		// A valid trailing metadata read prevents transport exhaustion from
		// disguising accidental acceptance of a malformed diff.
		if len(rs) == 2 {
			rs = append(rs, rs[0])
		}
		t.Run(name, func(t *testing.T) {
			c, _ := fake(rs...)
			s, err := c.Fetch(context.Background(), target)
			if err == nil || !reflect.DeepEqual(s, Snapshot{}) || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("%#v %v", s, err)
			}
		})
	}
}
func TestFetchSupportedTextualFormsAndUntrustedMetadata(t *testing.T) {
	for name, diff := range map[string]string{
		"addition":       "diff --git a/new b/new\nnew file mode 100644\n--- /dev/null\n+++ b/new\n@@ -0,0 +1 @@\n+new\n\\ No newline at end of file\n",
		"deletion":       "diff --git a/old b/old\ndeleted file mode 100644\n--- a/old\n+++ /dev/null\n@@ -1 +0,0 @@\n-old\n",
		"quoted paths":   "diff --git \"a/a b\" \"b/a b\"\n--- \"a/a b\"\n+++ \"b/a b\"\n@@ -1,2 +1,2 @@\n context\n-old\n+new\n",
		"multiple hunks": patch + "@@ -20 +20 @@\n-old\n+new\n",
		"multiple files": patch + strings.ReplaceAll(patch, "a.txt", "b.txt"),
	} {
		t.Run(name, func(t *testing.T) {
			m := fixtureMetadata()
			m["body"] = nil
			m["url"] = "--hostname evil.example"
			m["diff_url"] = "https://evil.example/diff"
			m["base"].(map[string]any)["repo"].(map[string]any)["full_name"] = "OWNER/REPO"
			if name == "multiple files" {
				m["changed_files"] = 2
			}
			c, calls := fake(response{text: encoded(m)}, response{text: diff}, response{text: encoded(m)}, response{text: encoded(m)})
			s, err := c.Fetch(context.Background(), target)
			if err != nil {
				t.Fatal(err)
			}
			if err = c.EnsureCurrent(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			if s.Body != "" || s.Diff != diff || len(*calls) != 4 {
				t.Fatalf("bad snapshot/calls: %#v %#v", s, calls)
			}
			for _, cl := range *calls {
				if strings.Contains(strings.Join(cl.args, " "), "evil.example") {
					t.Fatal("forwarded untrusted URL")
				}
			}
		})
	}
}

func TestStaleAndModifiedSnapshotNeverPost(t *testing.T) {
	for _, change := range []string{"remote", "target", "head", "base", "body", "title", "diff", "fabricated"} {
		t.Run(change, func(t *testing.T) {
			rs := goodResponses()
			v := fixtureMetadata()
			v["body"] = "updated"
			rs = append(rs, response{text: encoded(v)})
			c, calls := fake(rs...)
			s, err := c.Fetch(context.Background(), target)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "target":
				s.Target.Number++
			case "head":
				s.Head = "evil"
			case "base":
				s.Base = "evil"
			case "body":
				s.Body = "evil"
			case "title":
				s.Title = "evil"
			case "diff":
				s.Diff = "evil"
			case "fabricated":
				s = Snapshot{Target: target}
			}
			if _, err = c.Comment(context.Background(), s, "verdict"); err == nil {
				t.Fatal("accepted stale snapshot")
			}
			for _, cl := range *calls {
				if strings.Contains(strings.Join(cl.args, " "), "POST") {
					t.Fatal("posted stale input")
				}
			}
		})
	}
}
func TestCommentFailureNeverRetries(t *testing.T) {
	for _, r := range []response{{err: errors.New("SECRET")}, {text: `{}`}, {text: `{"html_url":"https://evil.example/comment"}`}, {text: `{"html_url":"https://github.com/owner/repo/pull/13#issuecomment-42"}`}, {text: strings.Repeat("x", metadataLimit+1)}} {
		rs := append(goodResponses(), response{text: encoded(fixtureMetadata())}, r)
		c, calls := fake(rs...)
		s, err := c.Fetch(context.Background(), target)
		if err != nil {
			t.Fatal(err)
		}
		link, err := c.Comment(context.Background(), s, "verdict")
		if err == nil || link != "" || strings.Contains(fmt.Sprint(err), "SECRET") || len(*calls) != 5 {
			t.Fatalf("%q %v calls=%d", link, err, len(*calls))
		}
	}
}

// Test-only fake gh: no network, auth lookup, git, or real comments. Run before
// testing.Main parses the gh CLI arguments in this subprocess.
func init() {
	mode := os.Getenv("GITHUBPR_TEST_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "failure":
		fmt.Fprint(os.Stderr, "SECRET provider stderr")
		os.Exit(1)
	case "stdout":
		fmt.Fprint(os.Stdout, strings.Repeat("x", metadataLimit+1))
		os.Exit(0)
	case "stderr":
		fmt.Fprint(os.Stderr, strings.Repeat("x", metadataLimit+1))
		os.Exit(0)
	case "wait":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	args := strings.Join(os.Args[1:], " ")
	if strings.Contains(args, "--method POST") {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, MaxCommentBytes+1024))
		var body map[string]string
		if err != nil || json.Unmarshal(b, &body) != nil || body["body"] != "verdict" {
			os.Exit(2)
		}
		fmt.Fprint(os.Stdout, `{"html_url":"https://github.com/owner/repo/pull/12#issuecomment-42"}`)
	} else if strings.Contains(args, "Accept: application/vnd.github.diff") {
		fmt.Fprint(os.Stdout, patch)
	} else {
		fmt.Fprint(os.Stdout, encoded(fixtureMetadata()))
	}
	os.Exit(0)
}

func TestZeroValueClientCloneFreeProcess(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(executable, filepath.Join(dir, "gh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("GITHUBPR_TEST_HELPER", "success")
	t.Chdir(t.TempDir())
	var c Client
	s, err := c.Fetch(context.Background(), target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Comment(context.Background(), s, "verdict"); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"failure", "stdout", "stderr", "wait"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("GITHUBPR_TEST_HELPER", mode)
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			started := time.Now()
			s, err := c.Fetch(ctx, target)
			if err == nil || s != (Snapshot{}) || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("%#v %v", s, err)
			}
			if time.Since(started) > 3*time.Second {
				t.Fatal("request failed to honor context deadline")
			}
		})
	}
}

func TestTransportCapCannotBeBypassedByCopy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &cappedOutput{limit: 8, cancel: cancel}
	// LimitReader exposes Reader, not WriterTo, like the command's output pipe.
	_, err := io.Copy(w, io.LimitReader(strings.NewReader(strings.Repeat("x", 100)), 100))
	if err == nil || ctx.Err() == nil || w.Len() > 8 {
		t.Fatalf("cap bypassed: error=%v cancelled=%v bytes=%d", err, ctx.Err(), w.Len())
	}
}

func TestInvalidTargetAndComment(t *testing.T) {
	c, calls := fake()
	if _, err := c.Fetch(context.Background(), Target{Owner: "--hostname", Repo: "repo", Number: 12}); err == nil || len(*calls) != 0 {
		t.Fatal("invalid target invoked gh")
	}
	for _, body := range []string{"", strings.Repeat("a", MaxCommentBytes+1)} {
		rs := goodResponses()
		c, calls := fake(rs...)
		s, err := c.Fetch(context.Background(), target)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Comment(context.Background(), s, body); err == nil || len(*calls) != 3 {
			t.Fatal("invalid comment invoked gh")
		}
	}
}
