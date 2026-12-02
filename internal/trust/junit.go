package trust

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode"
)

// CaseResult is one test case a driver ran. A case whose name carries a spec
// ID, such as "S3: guest confirms RSVP", is the proof of that spec.
type CaseResult struct {
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Skipped bool   `json:"skipped,omitempty"`
}

// junitNode is any element of a JUnit report; suites nest freely.
type junitNode struct {
	XMLName   xml.Name
	Name      string      `xml:"name,attr"`
	Classname string      `xml:"classname,attr"`
	Children  []junitNode `xml:",any"`
}

// ParseJUnit reads the test cases of a JUnit XML report (testsuites or
// testsuite root). A case passes when it has no failure, error or skipped
// child; a skipped case is recorded and never passes.
func ParseJUnit(content []byte) ([]CaseResult, error) {
	var root junitNode
	if err := xml.NewDecoder(bytes.NewReader(content)).Decode(&root); err != nil {
		return nil, fmt.Errorf("not a JUnit XML report: %w", err)
	}
	var cases []CaseResult
	var walk func(n junitNode)
	walk = func(n junitNode) {
		if n.XMLName.Local != "testcase" {
			for _, child := range n.Children {
				walk(child)
			}
			return
		}
		name := strings.TrimSpace(n.Name)
		if name == "" {
			name = strings.TrimSpace(n.Classname)
		}
		c := CaseResult{Name: name, Passed: true}
		for _, child := range n.Children {
			switch child.XMLName.Local {
			case "failure", "error":
				c.Passed = false
			case "skipped":
				c.Passed, c.Skipped = false, true
			}
		}
		cases = append(cases, c)
	}
	walk(root)
	return cases, nil
}

// readJUnitFiles parses every report; a file that cannot be read or parsed is
// reported in the log and adds no case.
func readJUnitFiles(files []string, log func(format string, args ...any)) []CaseResult {
	var cases []CaseResult
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			log("junit: read %s: %v\n", file, err)
			continue
		}
		parsed, err := ParseJUnit(content)
		if err != nil {
			log("junit: %s: %v\n", file, err)
			continue
		}
		cases = append(cases, parsed...)
	}
	return cases
}

var caseSpecID = regexp.MustCompile(`^S\d+$`)

// CaseSpecIDs lists the spec IDs a test case name carries, in order and
// without repeats: "S3: ...", "[S3] ...", "S3 S4 ..." and a test function
// name such as test_S3_guest_confirms all name S3. Any character other than
// a letter or digit separates tokens.
func CaseSpecIDs(name string) []string {
	var ids []string
	seen := map[string]bool{}
	tokens := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, id := range tokens {
		if !caseSpecID.MatchString(id) {
			continue
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// reportsCases reports whether a driver's result must hold the test cases it
// ran: built-in kinds always do, a command driver only when it declares
// junit reports.
func reportsCases(spec DriverSpec) bool {
	switch spec.Kind {
	case DriverPlaywright, DriverAndroid, DriverHTTP:
		return true
	case DriverCommand:
		return len(spec.JUnit) > 0
	}
	return false
}

// checkCases fails a result that reports cases but ran none, or whose
// command passed while one of its cases failed.
func checkCases(result *DriverResult) {
	if !result.Passed {
		return
	}
	executed := 0
	for _, c := range result.Cases {
		if c.Skipped {
			continue
		}
		executed++
		if !c.Passed {
			result.Passed = false
			result.Detail = fmt.Sprintf("test case %q failed; fix the feature (or the test, when the spec says so) and rerun", c.Name)
			return
		}
	}
	if executed == 0 {
		result.Passed = false
		result.Detail = "the driver ran no test case (its report holds none that ran; skipped cases prove nothing); run at least one test and name it with the S# it proves, such as \"S1: guest confirms RSVP\""
	}
}
