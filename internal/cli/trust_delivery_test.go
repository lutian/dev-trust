package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

func deliveryState(t *testing.T, root string) map[string]any {
	t.Helper()
	state, err := trustStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(state, "delivery.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func deliveryPayload(agent, root, session string) string {
	if agent == "cursor" {
		return cursorStopPayload(root, session, "completed", "stop")
	}
	return stopPayload(root, session)
}

func TestTrustDeliveryPersistsBlockedAfterRetryExhaustion(t *testing.T) {
	for _, agent := range []string{"claude-code", "codex", "cursor"} {
		t.Run(agent, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := newTrustGitRoot(t)
			enableTrust(t, root, "version: 1\nenabled: true\n")
			ensureFeatureMap(t, root)
			for i := 0; i < 4; i++ {
				out, err := runStopHook(t, agent, deliveryPayload(agent, root, "delivery"))
				if err != nil {
					t.Fatal(err)
				}
				if i < 3 && !strings.Contains(out, "Configure a real-flow driver") {
					t.Fatalf("attempt %d: %q", i, out)
				}
				if i == 3 && out != "" {
					t.Fatalf("exhausted hook: %q", out)
				}
				got := deliveryState(t, root)
				if got["status"] != "blocked" || got["schema"] != "dev-trust.delivery/v1" {
					t.Fatalf("verdict: %+v", got)
				}
				if got["continuation_exhausted"] != (i == 3) {
					t.Fatalf("continuation: %+v", got)
				}
			}
		})
	}
}

func TestTrustDeliveryDistinguishesPauseAndDecision(t *testing.T) {
	for _, status := range []trust.EvalStatus{trust.EvalPaused, trust.EvalNeedsDecision} {
		t.Run(string(status), func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := skillProject(t, fixBugsEval)
			writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)
			writeEvalRecord(t, root, status, skillV2)
			for _, agent := range []string{"claude-code", "codex", "cursor"} {
				out, err := runStopHook(t, agent, deliveryPayload(agent, root, "decision-"+agent))
				if err != nil || out != "" {
					t.Fatalf("%s: %q %v", agent, out, err)
				}
				want := "blocked"
				if status == trust.EvalPaused {
					want = "paused"
				}
				if got := deliveryState(t, root); got["status"] != want {
					t.Fatalf("verdict: %+v", got)
				}
			}
			writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")
			out, err := runStopHook(t, "claude-code", stopPayload(root, "mixed"))
			if err != nil || !strings.Contains(out, "no-code-comments") {
				t.Fatalf("mixed: %q %v", out, err)
			}
			if got := deliveryState(t, root); got["status"] != "blocked" {
				t.Fatalf("mixed verdict: %+v", got)
			}
		})
	}
}

func TestTrustDeliveryPersistenceFailureIsVisible(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	state, err := trustStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "delivery.json"), 0755); err != nil {
		t.Fatal(err)
	}
	out, err := runStopHook(t, "codex", stopPayload(root, "write-error"))
	if err == nil || out != "" {
		t.Fatalf("write failure: %q %v", out, err)
	}
}
