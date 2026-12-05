package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

const qaDrivers = `drivers:
  - name: card
    kind: command
    ui: true
    run: [sh, -c, 'echo "feature=$TRUST_FEATURE port=$TRUST_API_PORT"; printf x >> card-runs; touch shot.png recording.webm; printf "%s" "<testsuite><testcase name=\"S1: approve payment\"/></testsuite>" > result.xml']
    artifacts: [shot.png, recording.webm]
    junit: [result.xml]
  - name: refund
    kind: command
    run: [sh, -c, 'echo "feature=$TRUST_FEATURE"; exit 4']
  - name: unlinked
    kind: command
    run: [false]
`

const qaFeatureMap = `version: 1
roots: [app/**]
features:
  - name: checkout
    summary: Pay at checkout
    where: app/checkout
    usage: Purchase with a card
    paths: [app/checkout/**]
    specs: [specs/payments.md#S1, specs/payments.md#S3]
    drivers: [card]
  - name: refund
    summary: Pay back a customer
    where: app/refund
    usage: Return a purchase
    paths: [app/refund/**]
    specs: [specs/payments.md#S2]
    drivers: [refund]
`

func qaProject(t *testing.T, environment bool) string {
	t.Helper()
	root := newTrustGitRoot(t)
	cfg := "version: 1\nenabled: true\nfeature_map: .dev-trust/features.yaml\n"
	if environment {
		cfg += "environment:\n  compose: app/compose.yaml\n  ports: [TRUST_API_PORT]\n"
		writeProjectFile(t, root, "app/compose.yaml", "services: {}\n")
	}
	enableTrust(t, root, cfg+qaDrivers)
	writeProjectFile(t, root, ".dev-trust/features.yaml", qaFeatureMap)
	writeProjectFile(t, root, "specs/payments.md", "# Payments\n- S1: autorizar una compra con crédito\n- S2: return a purchase\n- S3: cancel a purchase\n")
	return root
}

type observedQAReport struct {
	Schema  string
	Request string
	Passed  bool
	Flows   []struct {
		Feature    string
		Drivers    []string
		Results    []trust.DriverResult
		Recordings []string
		Specs      []struct {
			Ref      string
			ProvenBy []trust.DriverProof `json:"proven_by"`
		}
	}
}

func qaReports(t *testing.T, root string) []string {
	t.Helper()
	reports, err := filepath.Glob(filepath.Join(root, ".git", "dev-trust", "qa", "*", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	return reports
}

func readQAReport(t *testing.T, path string) observedQAReport {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report observedQAReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestTrustQAList(t *testing.T) {
	root := qaProject(t, true)
	t.Chdir(root)

	out, err := runTrustCapture("qa", "--list")

	if err != nil || !strings.Contains(out, "checkout: card") || !strings.Contains(out, "refund: refund") || strings.Contains(out, "unlinked") || len(qaReports(t, root)) != 0 {
		t.Fatalf("list = %q, %v, reports = %v", out, err, qaReports(t, root))
	}
}

func TestTrustQATaskRunsFreshInFeatureEnvironment(t *testing.T) {
	root := qaProject(t, true)
	const port = "49152"
	writeProjectFile(t, root, ".git/dev-trust/env/checkout.json", `{"schema":"dev-trust.env/v1","feature":"checkout","project":"gtrust-qa-checkout","ports":{"TRUST_API_PORT":"`+port+`"}}`)
	task := "testar se dá para autorizar una compra con crédito"
	args := []string{"qa", "--cwd", root, task}
	for i := 0; i < 2; i++ {
		out, err := runTrustCapture(args...)
		if err != nil || !strings.Contains(out, "checkout: card") || strings.Contains(out, "refund") || strings.Index(out, "checkout: card") >= strings.Index(out, "PASS card") {
			t.Fatalf("task = %q, %v", out, err)
		}
	}
	executions, err := os.ReadFile(filepath.Join(root, "card-runs"))
	if err != nil || string(executions) != "xx" {
		t.Fatalf("driver executions = %q, %v, want two fresh executions", executions, err)
	}
	reports := qaReports(t, root)
	if len(reports) != 2 {
		t.Fatalf("reports = %v, want two unique runs", reports)
	}
	for _, path := range reports {
		got := readQAReport(t, path)
		if got.Schema != "dev-trust.qa/v1" || !got.Passed || got.Request != task || len(got.Flows) != 1 || got.Flows[0].Feature != "checkout" || !slices.Equal(got.Flows[0].Drivers, []string{"card"}) {
			t.Fatalf("report = %+v", got)
		}
		flow := got.Flows[0]
		if len(flow.Results) != 1 || !flow.Results[0].Passed || flow.Results[0].ReusedFrom != "" || len(flow.Results[0].Artifacts) != 4 || len(flow.Recordings) != 2 {
			t.Fatalf("fresh recordings and result = %+v", flow)
		}
		if len(flow.Specs) != 2 || flow.Specs[0].Ref != "specs/payments.md#S1" || len(flow.Specs[0].ProvenBy) != 1 || flow.Specs[1].Ref != "specs/payments.md#S3" || len(flow.Specs[1].ProvenBy) != 0 {
			t.Fatalf("spec proof = %+v", flow.Specs)
		}
		log, err := os.ReadFile(flow.Results[0].Artifacts[0])
		if err != nil || string(log) != "feature=checkout port="+port+"\n" || !strings.HasPrefix(flow.Results[0].Artifacts[0], filepath.Dir(path)+string(filepath.Separator)) {
			t.Fatalf("artifact = %q, %v (%s)", log, err, flow.Results[0].Artifacts[0])
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "dev-trust", "runs")); !os.IsNotExist(err) {
		t.Fatalf("qa wrote delivery run state: %v", err)
	}
}

func TestTrustQAFeatureAndAll(t *testing.T) {
	root := qaProject(t, false)
	out, err := runTrustCapture("qa", "--feature", "checkout", "--cwd", root)
	if err != nil || !strings.Contains(out, "PASS card") || strings.Contains(out, "refund") {
		t.Fatalf("named flow = %q, %v", out, err)
	}
	before := qaReports(t, root)
	out, err = runTrustCapture("qa", "--all", "--cwd", root)
	if ExitCode(err) != ExitFailed || !strings.Contains(err.Error(), "1 of 2 drivers failed") || !strings.Contains(out, "FAIL refund") || strings.Contains(out, "unlinked") {
		t.Fatalf("all = %q, %v", out, err)
	}
	for _, path := range qaReports(t, root) {
		if slices.Contains(before, path) {
			continue
		}
		report := readQAReport(t, path)
		if report.Passed || len(report.Flows) != 2 || report.Flows[1].Feature != "refund" || len(report.Flows[1].Results) != 1 || report.Flows[1].Results[0].Passed {
			t.Fatalf("failed aggregate report = %+v", report)
		}
		return
	}
	t.Fatal("failed run did not retain its report")
}

func TestTrustQASelectionRefusesUnknownAndAmbiguousRequests(t *testing.T) {
	root := qaProject(t, false)
	for _, tt := range []struct {
		args []string
		want string
		code int
	}{
		{[]string{"astronomy"}, "no flow matches", ExitFailed},
		{[]string{"purchase"}, "matches multiple flows: checkout, refund", ExitFailed},
		{[]string{"--feature", "unknown"}, "unknown flow", ExitFailed},
		{[]string{"--list", "--all"}, "choose exactly one", ExitUsage},
	} {
		args := append([]string{"qa", "--cwd", root}, tt.args...)
		if out, err := runTrustCapture(args...); ExitCode(err) != tt.code || !strings.Contains(err.Error(), tt.want) || out != "" {
			t.Errorf("qa %v = %q, %v, want refusal containing %q", tt.args, out, err, tt.want)
		}
	}
	if len(qaReports(t, root)) != 0 {
		t.Fatalf("selection failures wrote reports: %v", qaReports(t, root))
	}
}

func TestTrustQAMissingEnvironmentNamesEnvUp(t *testing.T) {
	root := qaProject(t, true)
	out, err := runTrustCapture("qa", "--cwd", root, "--feature", "checkout")
	if err == nil || !strings.Contains(err.Error(), "dev-trust env up --cwd "+root+" --feature checkout") || strings.Contains(out, "PASS") {
		t.Fatalf("missing environment = %q, %v", out, err)
	}
}

func TestTrustQADoesNotChangeRunDriverSelection(t *testing.T) {
	root := qaProject(t, false)
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "checkout", "--json")
	if err == nil {
		t.Fatal("regular run unexpectedly skipped the broken driver")
	}
	var report trustRunReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if report.Schema != "dev-trust.run/v1" || report.Passed || len(report.Results) != 3 || report.Results[2].Name != "unlinked" || len(qaReports(t, root)) != 0 {
		t.Fatalf("regular run returned %+v", report)
	}
}
