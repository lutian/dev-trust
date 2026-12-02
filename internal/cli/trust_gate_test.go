package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/lutian/dev-trust/internal/trust"
)

func runGate(t *testing.T, root string, extra ...string) (string, error) {
	t.Helper()
	return runTrustCapture(append([]string{"gate", "--cwd", root, "--feature", "ci"}, extra...)...)
}

func TestTrustGatePassesAProvenChange(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Cases: []trust.CaseResult{{Name: "S1: get item 1", Passed: true}}})

	out, err := runGate(t, root)

	if err != nil || !strings.Contains(out, "trust gate: passed") {
		t.Fatalf("a proven change failed the gate: %v\n%s", err, out)
	}
}

func TestTrustGateFailsASpecWithoutANamedCase(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Cases: []trust.CaseResult{{Name: "get item 1", Passed: true}}})

	out, err := runGate(t, root)

	if err == nil || !strings.Contains(out, "spec odd/tasks/items.md#S1 is not proven") {
		t.Fatalf("an unproven spec passed the gate: %v\n%s", err, out)
	}
}

func TestTrustGateFailsWithoutAPassingRunOfThisCommit(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	writeRun(t, root, time.Now(), trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Cases: []trust.CaseResult{{Name: "S1: get item 1", Passed: true}}})
	writeProjectFile(t, root, "app/items.yaml", "changed again\n")
	commitAll(t, root, "after the run")

	out, err := runGate(t, root)

	if err == nil || !strings.Contains(out, "driver items (http) has no passing trust run of feature ci for") {
		t.Fatalf("a run of another commit passed the gate: %v\n%s", err, out)
	}
}

func TestTrustGateUsesTheBaseRef(t *testing.T) {
	root := scopedDeliveryProject(t, "app/items.yaml")
	base := gitRun(t, root, "rev-parse", "HEAD~1")
	gitRun(t, root, "checkout", "-q", "--detach")

	out, err := runGate(t, root, "--base-ref", base)

	if err == nil || !strings.Contains(out, "driver items (http)") {
		t.Fatalf("the gate ignored the base ref on a detached checkout: %v\n%s", err, out)
	}
}

func TestTrustGatePassesAChangeThatAffectsNoDriver(t *testing.T) {
	root := scopedDeliveryProject(t, "README.md")

	out, err := runGate(t, root)

	if err != nil || !strings.Contains(out, "no driver is affected") {
		t.Fatalf("a change that affects no driver failed the gate: %v\n%s", err, out)
	}
}

func TestRunTrustCIInitChecksTheDeliveryAfterTheDrivers(t *testing.T) {
	root := newTrustEnvProject(t, "drivers:\n  - name: items\n    kind: http\n    flow: api/.trust/items.yaml\n")

	_, content, err := runCI(t, root)
	if err != nil {
		t.Fatal(err)
	}

	run := strings.Index(content, "name: Run the drivers")
	gate := strings.Index(content, "dev-trust gate --cwd . --feature ci --base-ref \"$BASE_SHA\"")
	if run < 0 || gate < run {
		t.Fatalf("workflow does not check the delivery after the drivers:\n%s", content)
	}
}
