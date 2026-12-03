package trust

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseJUnitReadsPassedFailedAndSkippedCases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    []CaseResult
	}{
		{
			name: "testsuites with nested suites",
			content: `<?xml version="1.0"?>
<testsuites>
  <testsuite name="rsvp">
    <testcase name="S3: guest confirms RSVP" classname="rsvp.spec.ts"/>
    <testcase name="[S4] guest declines" classname="rsvp.spec.ts"><failure message="expected Declined"/></testcase>
    <testsuite name="inner">
      <testcase name="S5 S6 errors" classname="x"><error message="boom"/></testcase>
    </testsuite>
    <testcase name="S7: later" classname="x"><skipped/></testcase>
  </testsuite>
</testsuites>`,
			want: []CaseResult{
				{Name: "S3: guest confirms RSVP", Passed: true},
				{Name: "[S4] guest declines"},
				{Name: "S5 S6 errors"},
				{Name: "S7: later", Skipped: true},
			},
		},
		{
			name:    "a single testsuite root",
			content: `<testsuite name="maestro"><testcase name="S1: answer no" classname="flow"/></testsuite>`,
			want:    []CaseResult{{Name: "S1: answer no", Passed: true}},
		},
		{
			name:    "the classname names a case without a name",
			content: `<testsuite><testcase name="" classname="S2 checkout"/></testsuite>`,
			want:    []CaseResult{{Name: "S2 checkout", Passed: true}},
		},
		{
			name:    "no cases",
			content: `<testsuites/>`,
			want:    nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseJUnit([]byte(tc.content))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("cases = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestParseJUnitRejectsSomethingThatIsNotXML(t *testing.T) {
	if _, err := ParseJUnit([]byte("1 passed")); err == nil {
		t.Fatal("plain text was accepted as a JUnit report")
	}
}

func TestCaseSpecIDsFindsEverySpecTokenOfACaseName(t *testing.T) {
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"S3: guest confirms RSVP", []string{"S3"}},
		{"[S3] guest confirms RSVP", []string{"S3"}},
		{"S3 S4 guest confirms and declines", []string{"S3", "S4"}},
		{"rsvp > S12: guest list", []string{"S12"}},
		{"S3a is not a spec, nor is XS3 or S", nil},
		{"S3: again S3", []string{"S3"}},
	} {
		if got := CaseSpecIDs(tc.name); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("CaseSpecIDs(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

const rsvpJUnit = `<testsuites><testsuite name="rsvp"><testcase name="S3: guest confirms RSVP"/><testcase name="S4: later"><skipped/></testcase></testsuite></testsuites>`

func junitCommand(t *testing.T, script string) (string, DriverSpec) {
	t.Helper()
	root := t.TempDir()
	return root, DriverSpec{Name: "unit", Kind: DriverCommand, Run: []string{"sh", "-c", script}, JUnit: []string{"reports/**/*.xml"}}
}

func TestCommandDriverWithJUnitRecordsTheCasesItsTestsRan(t *testing.T) {
	root, spec := junitCommand(t, "mkdir -p reports/a && printf '%s' '"+rsvpJUnit+"' > reports/a/junit.xml")
	out := filepath.Join(root, "out")

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: out, Spec: spec})

	want := []CaseResult{{Name: "S3: guest confirms RSVP", Passed: true}, {Name: "S4: later", Skipped: true}}
	if !result.Passed || !reflect.DeepEqual(result.Cases, want) {
		t.Fatalf("result = %#v, want a pass with cases %#v", result, want)
	}
	if !containsArtifact(result.Artifacts, filepath.Join(out, "unit-junit", "reports", "a", "junit.xml")) {
		t.Fatalf("artifacts = %q, want the JUnit report kept as evidence", result.Artifacts)
	}
}

func TestADriverThatRanNoCaseFailsAndNamesTheFix(t *testing.T) {
	for name, script := range map[string]string{
		"no report":          "true",
		"an empty report":    "mkdir -p reports && echo '<testsuites/>' > reports/junit.xml",
		"only skipped cases": "mkdir -p reports && echo '<testsuite><testcase name=\"S1: x\"><skipped/></testcase></testsuite>' > reports/junit.xml",
	} {
		t.Run(name, func(t *testing.T) {
			root, spec := junitCommand(t, script)

			result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: spec})

			if result.Passed || !strings.Contains(result.Detail, "ran no test case") || !strings.Contains(result.Detail, "run at least one test and name it with the S# it proves") {
				t.Fatalf("result = %#v, want a failure naming the fix", result)
			}
		})
	}
}

func TestCommandDriverWithJUnitFailsWhenACaseFailedDespiteExitZero(t *testing.T) {
	root, spec := junitCommand(t, `mkdir -p reports && echo '<testsuite><testcase name="S1: x"><failure/></testcase></testsuite>' > reports/junit.xml`)

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: spec})

	if result.Passed || result.Detail != `test case "S1: x" failed; fix the feature (or the test, when the spec says so) and rerun` {
		t.Fatalf("result = %#v, want the failed case named", result)
	}
}

// A command driver without junit keeps its exit-code verdict and reports no
// cases, so its report JSON is unchanged.
func TestCommandDriverWithoutJUnitKeepsItsExitCodeVerdict(t *testing.T) {
	root := t.TempDir()
	spec := DriverSpec{Name: "echo", Kind: DriverCommand, Run: []string{"true"}}

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: spec})

	if !result.Passed || result.Cases != nil || result.Detail != "" {
		t.Fatalf("result = %#v, want a plain pass", result)
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), "cases") {
		t.Fatalf("report = %s, want no cases field", encoded)
	}
}

func TestParseConfigValidatesJUnitGlobs(t *testing.T) {
	ok := "version: 1\nenabled: true\ndrivers:\n  - name: unit\n    kind: command\n    run: [go, test]\n    junit: [reports/**/*.xml]\n"
	cfg, err := ParseConfig([]byte(ok))
	if err != nil || !reflect.DeepEqual(cfg.Drivers[0].JUnit, []string{"reports/**/*.xml"}) {
		t.Fatalf("cfg = %#v, err = %v", cfg.Drivers, err)
	}
	for name, tc := range map[string]struct{ body, want string }{
		"escapes the root": {"  - name: unit\n    kind: command\n    run: [go, test]\n    junit: [../x.xml]\n", "drivers: unit junit must be project-relative"},
		"absolute":         {"  - name: unit\n    kind: command\n    run: [go, test]\n    junit: [/x.xml]\n", "drivers: unit junit must be project-relative"},
		"bad pattern":      {"  - name: unit\n    kind: command\n    run: [go, test]\n    junit: ['r/[.xml']\n", "drivers: unit has an invalid junit pattern"},
		"http":             {"  - name: items\n    kind: http\n    flow: a.yaml\n    junit: [x.xml]\n", "drivers: items: http drivers do not use junit; remove it"},
		"android":          {"  - name: app\n    kind: android\n    app: android\n    flow: f.yaml\n    junit: [x.xml]\n", "drivers: app sets junit, which is only for command drivers"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseConfig([]byte("version: 1\nenabled: true\ndrivers:\n" + tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestPlaywrightDriverRecordsTheCasesOfItsJUnitReport(t *testing.T) {
	root := playwrightProject(t, "playwright.config.ts")
	out := filepath.Join(root, "out")
	usePlaywright(t, &fakePlaywright{results: filepath.Join(out, "add-name-results"), junit: rsvpJUnit})

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: out, Spec: playwrightSpec()})

	if !result.Passed || len(result.Cases) != 2 || result.Cases[0] != (CaseResult{Name: "S3: guest confirms RSVP", Passed: true}) {
		t.Fatalf("result = %#v, want the JUnit cases", result)
	}
}

func TestPlaywrightDriverThatRanNoCaseFails(t *testing.T) {
	root := playwrightProject(t, "playwright.config.ts")
	out := filepath.Join(root, "out")
	usePlaywright(t, &fakePlaywright{results: filepath.Join(out, "add-name-results"), junit: "<testsuites/>"})

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: out, Spec: playwrightSpec()})

	if result.Passed || !strings.Contains(result.Detail, "ran no test case") {
		t.Fatalf("result = %#v, want a failure for zero cases", result)
	}
}

func TestAndroidDriverRecordsTheCasesOfItsJUnitReport(t *testing.T) {
	root := androidProject(t)
	useFakeAndroid(t, &fakeAndroid{devices: "emulator-5554\tdevice\n", junit: `<testsuites><testsuite><testcase name="S2: answer no" classname="answer-no"/></testsuite></testsuites>`})

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: androidSpec()})

	if !result.Passed || !reflect.DeepEqual(result.Cases, []CaseResult{{Name: "S2: answer no", Passed: true}}) {
		t.Fatalf("result = %#v, want the maestro case", result)
	}
}

func TestAndroidDriverThatRanNoCaseFails(t *testing.T) {
	root := androidProject(t)
	useFakeAndroid(t, &fakeAndroid{devices: "emulator-5554\tdevice\n", junit: "<testsuites/>"})

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: androidSpec()})

	if result.Passed || !strings.Contains(result.Detail, "ran no test case") {
		t.Fatalf("result = %#v, want a failure for zero cases", result)
	}
}

func TestHTTPDriverRecordsOneCasePerStep(t *testing.T) {
	root := httpProject(t, itemsFlow)

	passed := runHTTPDriver(t, root, itemsServer(t, false))
	failed := runHTTPDriver(t, root, itemsServer(t, true))

	if !passed.Passed || !reflect.DeepEqual(passed.Cases, []CaseResult{{Name: "create a", Passed: true}, {Name: "create b", Passed: true}, {Name: "get item 1", Passed: true}}) {
		t.Fatalf("passed = %#v, want one passing case per step", passed)
	}
	if failed.Passed || !reflect.DeepEqual(failed.Cases, []CaseResult{{Name: "create a", Passed: true}, {Name: "create b", Passed: true}, {Name: "get item 1"}}) {
		t.Fatalf("failed = %#v, want the failing step recorded", failed)
	}
}

func TestCaseSpecIDsReadsTestFunctionNames(t *testing.T) {
	for name, want := range map[string][]string{
		"test_S29_triage_saves_the_profile": {"S29"},
		"S35_S36_contact_invite":            {"S35", "S36"},
		"test_aws_s3_upload":                nil,
		"TestS1Foo":                         nil,
	} {
		if got := CaseSpecIDs(name); !reflect.DeepEqual(got, want) {
			t.Errorf("CaseSpecIDs(%q) = %q, want %q", name, got, want)
		}
	}
}
