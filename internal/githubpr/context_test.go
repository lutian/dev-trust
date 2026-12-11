package githubpr

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path"
	"reflect"
	"strings"
	"testing"
)

func objectSHA(kind string, data string) string {
	return fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("%s %d\x00%s", kind, len(data), data))))
}
func sourceFixture(t *testing.T, diff string, files map[string]string, modes map[string]string) (Client, Snapshot, *[]string) {
	t.Helper()
	m := fixtureMetadata()
	m["changed_files"] = strings.Count(diff, "diff --git ")
	c, _ := fake(response{text: encoded(m)}, response{text: diff}, response{text: encoded(m)})
	s, err := c.Fetch(context.Background(), target)
	if err != nil {
		t.Fatal(err)
	}
	routes := []string{}
	root := strings.Repeat("c", 40)
	trees := map[string]map[string]map[string]any{root: {}}
	dirs := map[string]string{".": root}
	for p, content := range files {
		parts := strings.Split(p, "/")
		dir := "."
		sha := root
		for _, part := range parts[:len(parts)-1] {
			next := path.Join(dir, part)
			child, ok := dirs[next]
			if !ok {
				child = objectSHA("fixture-tree", next)
				dirs[next] = child
				trees[child] = map[string]map[string]any{}
				trees[sha][part] = map[string]any{"path": part, "mode": "040000", "type": "tree", "sha": child}
			}
			dir = next
			sha = child
		}
		name := parts[len(parts)-1]
		mode := "100644"
		if modes[p] != "" {
			mode = modes[p]
		}
		trees[sha][name] = map[string]any{"path": name, "mode": mode, "type": "blob", "sha": objectSHA("blob", content), "size": len(content)}
	}
	c.run = func(ctx context.Context, args []string, input []byte, limit int) ([]byte, error) {
		if len(args) != 8 || !reflect.DeepEqual(args[:5], []string{"api", "--hostname", "github.com", "--method", "GET"}) || input != nil || args[6] != "--header" || args[7] != "Accept: application/vnd.github+json" {
			t.Fatalf("unsafe transport: %v", args)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("no deadline")
		}
		route := args[5]
		routes = append(routes, route)
		prefix := "repos/fork/repo/git/"
		if !strings.HasPrefix(route, prefix) {
			t.Fatalf("not pinned fork: %s", route)
		}
		route = strings.TrimPrefix(route, prefix)
		var result any
		switch {
		case route == "commits/"+s.Head:
			result = map[string]any{"sha": s.Head, "tree": map[string]string{"sha": root}}
		case strings.HasPrefix(route, "trees/"):
			sha := strings.TrimPrefix(route, "trees/")
			entries := []map[string]any{}
			for _, entry := range trees[sha] {
				entries = append(entries, entry)
			}
			result = map[string]any{"sha": sha, "truncated": false, "tree": entries}
		case strings.HasPrefix(route, "blobs/"):
			for _, content := range files {
				if route == "blobs/"+objectSHA("blob", content) {
					result = map[string]any{"sha": objectSHA("blob", content), "size": len(content), "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(content))}
				}
			}
		}
		if result == nil {
			return nil, fmt.Errorf("unavailable")
		}
		b, _ := json.Marshal(result)
		return b, nil
	}
	return c, s, &routes
}
func sourcePatch(name string) string { return strings.ReplaceAll(patch, "a.txt", name) }
func TestS4ReadContextStaticCallsDoNotCreateFalseGaps(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		advisory     bool
	}{
		{"static", "const x = require('./dep'); import('./dep.js');", false},
		{"dynamic", "const x = require('./dep'); import(name);", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s, _ := sourceFixture(t, sourcePatch("main.js"), map[string]string{"main.js": tc.source, "dep.js": "module.exports = 42;"}, nil)
			got, err := c.ReadContext(context.Background(), s, 4096)
			if err != nil || len(got.Files) != 2 || (len(got.Gaps) > 0) != tc.advisory || (tc.advisory && !got.Gaps[0].Advisory) {
				t.Fatalf("context=%+v err=%v", got, err)
			}
		})
	}
}

func TestS4ReadContextPinnedCompleteDependencies(t *testing.T) {
	content := "const x = require('./dep');\nexport {y} from './other';\nimport z from 'alias/z';\n"
	files := map[string]string{"main.js": content, "dep.js": "module.exports = 42;\n", "other.ts": "export const y = 7;\n"}
	c, s, routes := sourceFixture(t, sourcePatch("main.js"), files, nil)
	got, err := c.ReadContext(context.Background(), s, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if got.Repository != "fork/repo" || got.Revision != s.Head || len(got.Files) != 3 || len(got.Gaps) == 0 {
		t.Fatalf("%+v", got)
	}
	seen := map[string]string{}
	for _, f := range got.Files {
		seen[f.Path] = f.Content
		if f.SHA != objectSHA("blob", f.Content) {
			t.Fatal("unpinned blob")
		}
	}
	if !reflect.DeepEqual(seen, files) {
		t.Fatalf("files: %#v", seen)
	}
	for _, r := range *routes {
		if strings.Contains(r, "topic") || strings.Contains(r, "?") {
			t.Fatal(r)
		}
	}
	again, err := c.ReadContext(context.Background(), s, 4096)
	if err != nil || !reflect.DeepEqual(got, again) {
		t.Fatalf("unstable: %+v %v", again, err)
	}
}
func TestS4ReadContextResolvesEmittedExtensionsToTypeScript(t *testing.T) {
	for _, tc := range []struct {
		name, reference, sourcePath, source, alternatePath, alternateSource string
	}{
		{name: "js to ts", reference: "./dep.js", sourcePath: "dep.ts", source: "export const value = 1;\n"},
		{name: "js to tsx", reference: "./dep.js", sourcePath: "dep.tsx", source: "export const value = 2;\n"},
		{name: "mjs to mts", reference: "./dep.mjs", sourcePath: "dep.mts", source: "export const value = 3;\n"},
		{name: "cjs to cts", reference: "./dep.cjs", sourcePath: "dep.cts", source: "module.exports = 4;\n"},
		{name: "exact JavaScript takes precedence", reference: "./dep.js", sourcePath: "dep.js", source: "module.exports = 5;\n", alternatePath: "dep.ts", alternateSource: "export const value = 6;\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main := "import './dep.js';\n"
			if tc.reference != "./dep.js" {
				main = "import '" + tc.reference + "';\n"
			}
			files := map[string]string{"main.js": main, tc.sourcePath: tc.source}
			if tc.alternatePath != "" {
				files[tc.alternatePath] = tc.alternateSource
			}
			c, s, _ := sourceFixture(t, sourcePatch("main.js"), files, nil)
			got, err := c.ReadContext(context.Background(), s, 4096)
			if err != nil {
				t.Fatal(err)
			}
			seen := map[string]string{}
			for _, f := range got.Files {
				seen[f.Path] = f.Content
			}
			if len(seen) != 2 || seen["main.js"] != main || seen[tc.sourcePath] != tc.source {
				t.Fatalf("resolved files: %#v; gaps: %+v", seen, got.Gaps)
			}
		})
	}
}

func TestS4ReadContextIgnoresUnrelatedUnsupportedTreeEntry(t *testing.T) {
	content := "const value = 1;\n"
	c, s, _ := sourceFixture(t, sourcePatch("main.js"), map[string]string{
		"main.js":  content,
		"bad:name": "unrelated file",
	}, nil)

	got, err := c.ReadContext(context.Background(), s, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "main.js" || got.Files[0].Content != content {
		t.Fatalf("unexpected context: %+v", got)
	}
}

func TestS4ReadContextGapsAndPaths(t *testing.T) {
	for _, tc := range []struct {
		name, path, content, mode string
		budget                    int
		fatal                     bool
	}{
		{"complete", "a.txt", "new\n", "", 4, false},
		{"budget", "a.txt", "new\n", "", 3, false},
		{"symlink", "a.txt", "new\n", "120000", 100, false},
		{"submodule", "a.txt", "new\n", "160000", 100, false},
		{"directory", "a.txt", "new\n", "040000", 100, false},
		{"traversal", "../a.txt", "new\n", "", 100, true},
		{"absolute", "/a.txt", "new\n", "", 100, true},
		{"query", "a.txt?ref=evil", "new\n", "", 100, false},
		{"fragment", "a.txt#x", "new\n", "", 100, false},
		{"escape", "a%2ftxt", "new\n", "", 100, false},
		{"colon", "a:name.js", "new\n", "", 100, false},
		{"percent", "a%name.js", "new\n", "", 100, false},
		{"quoted space", `"a space.js"`, "new\n", "", 100, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.path
			diff := sourcePatch(p)
			if strings.HasPrefix(p, `"`) {
				p = "a space.js"
				diff = "diff --git \"a/a space.js\" \"b/a space.js\"\n--- \"a/a space.js\"\n+++ \"b/a space.js\"\n@@ -1 +1 @@\n-old\n+new\n"
			}
			c, s, routes := sourceFixture(t, diff, map[string]string{p: tc.content}, map[string]string{p: tc.mode})
			got, err := c.ReadContext(context.Background(), s, tc.budget)
			if tc.fatal {
				if err == nil || len(*routes) != 0 {
					t.Fatalf("unsafe accepted: %+v %v %v", got, err, *routes)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "complete" || tc.name == "quoted space" || tc.name == "query" || tc.name == "fragment" || tc.name == "escape" || tc.name == "colon" || tc.name == "percent" {
				if len(got.Files) != 1 || got.Files[0].Content != tc.content {
					t.Fatalf("%+v", got)
				}
			} else if len(got.Gaps) == 0 || len(got.Files) != 0 {
				t.Fatalf("missing gap: %+v", got)
			}
		})
	}
}
func TestS4ReadContextDeletedMissingModifiedAndIntegrity(t *testing.T) {
	t.Run("deleted", func(t *testing.T) {
		c, s, r := sourceFixture(t, "diff --git a/old b/old\ndeleted file mode 100644\n--- a/old\n+++ /dev/null\n@@ -1 +0,0 @@\n-old\n", nil, nil)
		got, err := c.ReadContext(context.Background(), s, 100)
		if err != nil || len(got.Gaps) != 1 || got.Gaps[0].Code != SourceGapCodeDeletedAtHead || !got.Gaps[0].Advisory || len(got.Files) != 0 || len(*r) != 0 {
			t.Fatalf("%+v %v %v", got, err, *r)
		}
	})
	t.Run("missing", func(t *testing.T) {
		c, s, _ := sourceFixture(t, patch, nil, nil)
		got, err := c.ReadContext(context.Background(), s, 100)
		if err != nil || len(got.Gaps) == 0 || got.Gaps[0].Code != SourceGapCodeSourceMissing {
			t.Fatalf("%+v %v", got, err)
		}
	})
	t.Run("modified", func(t *testing.T) {
		c, s, r := sourceFixture(t, patch, nil, nil)
		s.Head = strings.Repeat("d", 40)
		_, err := c.ReadContext(context.Background(), s, 100)
		if err == nil || len(*r) != 0 {
			t.Fatal("modified snapshot accepted")
		}
	})
	t.Run("blob integrity", func(t *testing.T) {
		c, s, _ := sourceFixture(t, patch, map[string]string{"a.txt": "new\n"}, nil)
		run := c.run
		c.run = func(ctx context.Context, args []string, in []byte, limit int) ([]byte, error) {
			b, e := run(ctx, args, in, limit)
			if strings.Contains(args[5], "/blobs/") {
				b = []byte(strings.Replace(string(b), base64.StdEncoding.EncodeToString([]byte("new\n")), base64.StdEncoding.EncodeToString([]byte("bad\n")), 1))
			}
			return b, e
		}
		got, err := c.ReadContext(context.Background(), s, 100)
		if err == nil || len(got.Files) != 0 {
			t.Fatalf("%+v %v", got, err)
		}
	})
}
