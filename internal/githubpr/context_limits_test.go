package githubpr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestS4ReadContextNestedIndexRenameAndAddition(t *testing.T) {
	for _, kind := range []string{"changed", "renamed", "added"} {
		t.Run(kind, func(t *testing.T) {
			diff := sourcePatch("src/main.ts")
			if kind == "renamed" {
				diff = "diff --git a/old.ts b/src/main.ts\nsimilarity index 50%\nrename from old.ts\nrename to src/main.ts\n--- a/old.ts\n+++ b/src/main.ts\n@@ -1 +1 @@\n-old\n+new\n"
			}
			if kind == "added" {
				diff = "diff --git a/src/main.ts b/src/main.ts\nnew file mode 100644\n--- /dev/null\n+++ b/src/main.ts\n@@ -0,0 +1 @@\n+new\n"
			}
			files := map[string]string{"src/main.ts": "import './lib';\nconst x = require('../shared');\n", "src/lib/index.js": "export default 1;\n", "shared.ts": "export default 2;\n"}
			c, s, _ := sourceFixture(t, diff, files, nil)
			got, err := c.ReadContext(context.Background(), s, 4096)
			if err != nil || len(got.Files) != 3 {
				t.Fatalf("%+v %v", got, err)
			}
			for _, f := range got.Files {
				if files[f.Path] != f.Content {
					t.Fatalf("incorrect source: %+v", f)
				}
			}
		})
	}
}
func TestS4ReadContextRemoteFailures(t *testing.T) {
	for _, kind := range []string{"commit identity", "tree identity", "truncated tree", "transport secret", "response cap", "malformed JSON", "blob size", "blob SHA", "blob encoding"} {
		t.Run(kind, func(t *testing.T) {
			c, s, _ := sourceFixture(t, patch, map[string]string{"a.txt": "new\n"}, nil)
			run := c.run
			c.run = func(ctx context.Context, args []string, input []byte, limit int) ([]byte, error) {
				b, err := run(ctx, args, input, limit)
				route := args[5]
				switch kind {
				case "transport secret":
					return nil, errors.New("SECRET credentials")
				case "response cap":
					return []byte(strings.Repeat("x", limit+1)), nil
				case "malformed JSON":
					return []byte("not-json"), nil
				}
				var value map[string]any
				if json.Unmarshal(b, &value) != nil {
					return b, err
				}
				switch {
				case kind == "commit identity" && strings.Contains(route, "/commits/"):
					value["sha"] = strings.Repeat("d", 40)
				case kind == "tree identity" && strings.Contains(route, "/trees/"):
					value["sha"] = strings.Repeat("d", 40)
				case kind == "truncated tree" && strings.Contains(route, "/trees/"):
					value["truncated"] = true
				case kind == "blob size" && strings.Contains(route, "/blobs/"):
					value["size"] = 5
				case kind == "blob SHA" && strings.Contains(route, "/blobs/"):
					value["sha"] = strings.Repeat("d", 40)
				case kind == "blob encoding" && strings.Contains(route, "/blobs/"):
					value["encoding"] = "utf-8"
				}
				b, _ = json.Marshal(value)
				return b, err
			}
			got, err := c.ReadContext(context.Background(), s, 100)
			fatal := kind == "commit identity" || kind == "tree identity" || kind == "malformed JSON" || strings.HasPrefix(kind, "blob ")
			if fatal {
				if err == nil || len(got.Files) != 0 {
					t.Fatalf("%+v %v", got, err)
				}
			} else if err != nil || len(got.Files) != 0 || len(got.Gaps) == 0 {
				t.Fatalf("%+v %v", got, err)
			}
			if strings.Contains(fmt.Sprint(err), "SECRET") || strings.Contains(fmt.Sprint(got), "SECRET") {
				t.Fatal("credential disclosure")
			}
		})
	}
}
func TestS4ReadContextBounds(t *testing.T) {
	t.Run("depth and cycles", func(t *testing.T) {
		files := map[string]string{}
		for i := 0; i < 12; i++ {
			files[fmt.Sprintf("f%d.js", i)] = fmt.Sprintf("require('./f%d'); require('./f0');", i+1)
		}
		c, s, r := sourceFixture(t, sourcePatch("f0.js"), files, nil)
		got, err := c.ReadContext(context.Background(), s, 4096)
		if err != nil || len(got.Files) != 9 || len(got.Gaps) == 0 || len(*r) > 256 {
			t.Fatalf("files=%d gaps=%v requests=%d err=%v", len(got.Files), got.Gaps, len(*r), err)
		}
	})
	t.Run("file count", func(t *testing.T) {
		files := map[string]string{}
		var imports strings.Builder
		for i := 0; i < 100; i++ {
			p := fmt.Sprintf("f%03d.js", i)
			files[p] = "export default 1;"
			fmt.Fprintf(&imports, "import './%s';\n", p)
		}
		files["main.js"] = imports.String()
		c, s, r := sourceFixture(t, sourcePatch("main.js"), files, nil)
		got, err := c.ReadContext(context.Background(), s, 10000)
		if err != nil || len(got.Files) > 64 || len(got.Gaps) == 0 || len(*r) > 256 {
			t.Fatalf("files=%d gaps=%v requests=%d err=%v", len(got.Files), got.Gaps, len(*r), err)
		}
	})
	t.Run("request limit", func(t *testing.T) {
		name := strings.Repeat("d/", 300) + "main.js"
		c, s, r := sourceFixture(t, sourcePatch(name), map[string]string{name: "export default 1;"}, nil)
		got, err := c.ReadContext(context.Background(), s, 100)
		if err != nil || len(got.Files) != 0 || len(got.Gaps) == 0 || len(*r) != 256 {
			t.Fatalf("files=%d gaps=%v requests=%d err=%v", len(got.Files), got.Gaps, len(*r), err)
		}
	})
	t.Run("unsafe dependencies", func(t *testing.T) {
		main := "require('../../escape'); import './x?ref=evil'; import 'https://evil.example/x'; import './bad%2fname';"
		c, s, r := sourceFixture(t, sourcePatch("main.js"), map[string]string{"main.js": main}, nil)
		got, err := c.ReadContext(context.Background(), s, 1000)
		if err != nil || len(got.Files) != 1 || len(got.Gaps) < 3 || len(*r) != 3 {
			t.Fatalf("%+v %v requests=%d", got, err, len(*r))
		}
	})
	t.Run("remaining budget", func(t *testing.T) {
		main := "require('./dep')"
		c, s, _ := sourceFixture(t, sourcePatch("main.js"), map[string]string{"main.js": main, "dep.js": "large dependency"}, nil)
		got, err := c.ReadContext(context.Background(), s, len(main))
		if err != nil || len(got.Files) != 1 || got.Files[0].Content != main || len(got.Gaps) == 0 {
			t.Fatalf("%+v %v", got, err)
		}
	})
	t.Run("child deadline", func(t *testing.T) {
		c, s, r := sourceFixture(t, patch, map[string]string{"a.txt": "new\n"}, nil)
		originalLimit := sourceTimeLimit
		sourceTimeLimit = 0
		t.Cleanup(func() { sourceTimeLimit = originalLimit })
		got, err := c.ReadContext(context.Background(), s, 100)
		if !errors.Is(err, context.DeadlineExceeded) || len(*r) != 0 || len(got.Gaps) != 0 || len(got.Files) != 0 {
			t.Fatalf("%+v %v %v", got, err, *r)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		c, s, r := sourceFixture(t, patch, map[string]string{"a.txt": "new\n"}, nil)
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		got, err := c.ReadContext(ctx, s, 100)
		if !errors.Is(err, context.DeadlineExceeded) || len(*r) != 0 || len(got.Gaps) != 0 || len(got.Files) != 0 {
			t.Fatalf("%+v %v %v", got, err, *r)
		}
	})
	t.Run("no budget", func(t *testing.T) {
		c, s, r := sourceFixture(t, patch, nil, nil)
		got, err := c.ReadContext(context.Background(), s, 0)
		if err != nil || len(*r) != 0 || len(got.Gaps) == 0 {
			t.Fatalf("%+v %v", got, err)
		}
	})
}
func TestS4ReadContextQuotedGitPaths(t *testing.T) {
	for _, tc := range []struct {
		name, quoted, decoded string
		fatal                 bool
	}{
		{"octal unicode", `a\303\251.js`, "aé.js", false},
		{"tab", `a\t.js`, "a\t.js", true},
		{"newline", `a\n.js`, "a\n.js", true},
		{"backslash", `a\\b.js`, "a\\b.js", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diff := fmt.Sprintf("diff --git \"a/%s\" \"b/%s\"\n--- \"a/%s\"\n+++ \"b/%s\"\n@@ -1 +1 @@\n-old\n+new\n", tc.quoted, tc.quoted, tc.quoted, tc.quoted)
			c, s, r := sourceFixture(t, diff, map[string]string{tc.decoded: "new\n"}, nil)
			got, err := c.ReadContext(context.Background(), s, 100)
			if tc.fatal {
				if err == nil || len(*r) != 0 {
					t.Fatalf("%+v %v", got, err)
				}
			} else if err != nil || len(got.Files) != 1 || got.Files[0].Path != tc.decoded {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}
func TestMaxCommentBytesPreservesLimit(t *testing.T) {
	if MaxCommentBytes != 64<<10 {
		t.Fatal(MaxCommentBytes)
	}
	for _, size := range []int{MaxCommentBytes, MaxCommentBytes + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			rs := append(goodResponses(), response{text: encoded(fixtureMetadata())}, response{text: `{"html_url":"https://github.com/owner/repo/pull/12#issuecomment-42"}`})
			c, calls := fake(rs...)
			s, err := c.Fetch(context.Background(), target)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Comment(context.Background(), s, strings.Repeat("x", size))
			if size == MaxCommentBytes {
				if err != nil || len(*calls) != 5 {
					t.Fatalf("%v calls=%d", err, len(*calls))
				}
			} else if err == nil || len(*calls) != 3 {
				t.Fatalf("%v calls=%d", err, len(*calls))
			}
		})
	}
}
