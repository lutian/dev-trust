// Package council runs a defensive review over one bounded candidate snapshot.
package council

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// VerdictPartial denotes technical findings without business validation, not approval.
const VerdictPartial = "partial"

const (
	maxResponse = 64 << 10
	MaxInput    = 512 << 10
)

var roles = []string{"security", "performance", "architecture", "business", "judge"}

type Candidate struct {
	Mode     string `json:"mode"`
	Base     string `json:"base"`
	Head     string `json:"head"`
	Diff     string `json:"diff"`
	Spec     string `json:"spec"`
	Evidence string `json:"evidence,omitempty"`
}

type Finding struct {
	Class       string `json:"class"`
	Location    string `json:"location"`
	Detail      string `json:"detail"`
	Remediation string `json:"remediation"`
}

type Review struct {
	Role        string    `json:"role,omitempty"`
	Status      string    `json:"status"`
	Findings    []Finding `json:"findings"`
	Limitations string    `json:"limitations,omitempty"`
}

type Report struct {
	Verdict          string   `json:"verdict"`
	Summary          string   `json:"summary"`
	Blockers         []string `json:"blockers"`
	Recommendations  []string `json:"recommendations"`
	SuggestedChanges []string `json:"suggested_changes"`
	Reviews          []Review `json:"reviews,omitempty"`
}

type request struct {
	Schema       string    `json:"schema"`
	Role         string    `json:"role"`
	Instructions string    `json:"instructions"`
	Candidate    Candidate `json:"candidate"`
	Reviews      []Review  `json:"reviews,omitempty"`
}

// Runners contains only commands explicitly loaded from operator configuration.
type Runners struct{ commands map[string][]string }

func LoadRunners(path string) (Runners, error) {
	if !filepath.IsAbs(path) {
		return Runners{}, errors.New("runner configuration needs an absolute path")
	}
	info, err := os.Stat(path)
	if err != nil {
		return Runners{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxResponse {
		return Runners{}, errors.New("runner configuration must be a small regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return Runners{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxResponse+1))
	if err != nil {
		return Runners{}, err
	}
	if len(data) > maxResponse {
		return Runners{}, errors.New("runner configuration exceeds 64 KiB")
	}
	var commands map[string][]string
	if err := decode(data, &commands); err != nil {
		return Runners{}, fmt.Errorf("runner configuration: %w", err)
	}
	if len(commands) != len(roles) {
		return Runners{}, errors.New("runner configuration must contain exactly security, performance, architecture, business and judge")
	}
	for _, role := range roles {
		argv := commands[role]
		if len(argv) == 0 || !filepath.IsAbs(argv[0]) {
			return Runners{}, fmt.Errorf("%s runner needs an absolute executable path", role)
		}
		if _, err := exec.LookPath(argv[0]); err != nil {
			return Runners{}, fmt.Errorf("%s runner: %w", role, err)
		}
	}
	return Runners{commands}, nil
}

// Run starts a fresh process for each reviewer, then passes all four reviews to
// the judge. No process receives repository data as arguments or shell source.
func Run(ctx context.Context, c Candidate, runners Runners) (Report, error) {
	if strings.TrimSpace(c.Spec) == "" || strings.TrimSpace(c.Diff) == "" {
		return Report{}, errors.New("council needs a non-empty specification and diff")
	}
	return run(ctx, c, runners, false)
}

// RunPartial reviews only security, performance and architecture, then judges
// those three reviews. Spec must be blank: supplied business criteria must use
// Run instead. Findings are not proof of correctness or full approval; business
// coverage is omitted. The judge wire format remains unchanged, but any otherwise
// approved verdict becomes VerdictPartial. Genuine technical blockers stay blocked.
// Every successful report prepends an engine-owned business-coverage disclosure.
func RunPartial(ctx context.Context, c Candidate, runners Runners) (Report, error) {
	if strings.TrimSpace(c.Spec) != "" {
		return Report{}, errors.New("partial council requires a blank specification")
	}
	if strings.TrimSpace(c.Diff) == "" {
		return Report{}, errors.New("council needs a non-empty diff")
	}
	return run(ctx, c, runners, true)
}

func run(ctx context.Context, c Candidate, runners Runners, partial bool) (Report, error) {
	if len(c.Diff)+len(c.Spec)+len(c.Evidence) > MaxInput {
		return Report{}, errors.New("candidate exceeds 512 KiB; narrow the review scope")
	}
	if len(runners.commands) != len(roles) {
		return Report{}, errors.New("council runners are not configured")
	}
	var reviews []Review
	var mandatory []string
	reviewerRoles := roles[:4]
	instructions := prompt
	if partial {
		reviewerRoles = roles[:3]
		instructions = partialPrompt
	}
	for _, role := range reviewerRoles {
		var review reviewResponse
		if err := invoke(ctx, runners.commands[role], request{"dev-trust.council/v1", role, instructions(role, c.Mode), c, nil}, &review); err != nil {
			return Report{}, err
		}
		if review.Status == "incomplete" {
			return Report{}, fmt.Errorf("%s review incomplete: %s", role, review.Limitations)
		}
		if review.Status != "complete" || review.Findings == nil {
			return Report{}, fmt.Errorf("%s: invalid review", role)
		}
		for _, f := range review.Findings {
			if !classes[role][f.Class] || blank(f.Location, f.Detail, f.Remediation) {
				return Report{}, fmt.Errorf("%s: invalid finding", role)
			}
			if role == "business" && (f.Class == "requirement_failure" || strings.Contains(f.Detail, "[FALHA DE REQUISITO]")) {
				mandatory = append(mandatory, fmt.Sprintf("Requirement failure at %s: %s. Correction: %s", f.Location, f.Detail, f.Remediation))
			}
		}
		reviews = append(reviews, Review{role, review.Status, review.Findings, review.Limitations})
	}
	var report judgeResponse
	if err := invoke(ctx, runners.commands["judge"], request{"dev-trust.council/v1", "judge", instructions("judge", c.Mode), c, reviews}, &report); err != nil {
		return Report{}, err
	}
	switch report.Verdict {
	case "approved", "approved_with_notes", "blocked":
	default:
		return Report{}, errors.New("judge: invalid verdict")
	}
	if report.Blockers == nil || report.Recommendations == nil || report.SuggestedChanges == nil || blank(report.Summary) ||
		blank(report.Blockers...) || blank(report.Recommendations...) || blank(report.SuggestedChanges...) ||
		(report.Verdict == "blocked") != (len(report.Blockers) > 0) || (report.Verdict == "approved_with_notes" && len(report.Recommendations) == 0) {
		return Report{}, errors.New("judge: inconsistent or incomplete verdict")
	}
	if len(mandatory) > 0 {
		if report.Verdict != "blocked" {
			report.Summary = "Blocked: the business review found a requirement failure."
		}
		report.Verdict = "blocked"
		report.Blockers = append(report.Blockers, mandatory...)
	}
	if partial {
		report.Summary = "Business requirements were not validated.\n" + report.Summary
		if report.Verdict != "blocked" {
			report.Verdict = VerdictPartial
		}
	}
	return Report{report.Verdict, report.Summary, report.Blockers, report.Recommendations, report.SuggestedChanges, reviews}, nil
}

type reviewResponse struct {
	Status      string    `json:"status"`
	Findings    []Finding `json:"findings"`
	Limitations string    `json:"limitations"`
}

type judgeResponse struct {
	Verdict          string   `json:"verdict"`
	Summary          string   `json:"summary"`
	Blockers         []string `json:"blockers"`
	Recommendations  []string `json:"recommendations"`
	SuggestedChanges []string `json:"suggested_changes"`
}

func blank(values ...string) bool {
	for _, s := range values {
		if strings.TrimSpace(s) == "" {
			return true
		}
	}
	return false
}

func decode(raw []byte, output any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(output); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected a single JSON value")
	}
	return nil
}

// Runner objects must not let a later key overwrite an earlier decision. Fold
// Unicode keys as encoding/json does for typed fields, including nested findings.
// Keep this check separate from configuration decoding and bound its recursion.
func decodeResponse(raw []byte, output any) error {
	if err := scanResponseValue(json.NewDecoder(bytes.NewReader(raw)), 0); err != nil {
		return err
	}
	return decode(raw, output)
}

func scanResponseValue(d *json.Decoder, depth int) error {
	if depth > 64 {
		return errors.New("response JSON nesting exceeds 64")
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]bool)
		for d.More() {
			token, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok {
				return errors.New("expected an object key")
			}
			key = strings.Map(func(r rune) rune {
				// Each SimpleFold cycle has one canonical minimum rune.
				min := r
				for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
					if next < min {
						min = next
					}
				}
				return min
			}, key)
			if seen[key] {
				return errors.New("duplicate response JSON key")
			}
			seen[key] = true
			if err := scanResponseValue(d, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for d.More() {
			if err := scanResponseValue(d, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("unexpected response JSON delimiter")
	}
	_, err = d.Token() // Token validates the matching closing delimiter.
	return err
}

func invoke(ctx context.Context, argv []string, input request, output any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "dev-trust-council-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var stdout cappedOutput
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Stdin, cmd.Stdout = dir, bytes.NewReader(data), &stdout
	// Do not copy provider stderr into PR-facing errors; it can contain secrets.
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("%s runner: %w", input.Role, ctx.Err())
	case stdout.exceeded:
		return fmt.Errorf("%s runner: output exceeds 64 KiB", input.Role)
	case err != nil:
		return fmt.Errorf("%s runner: %w", input.Role, err)
	}
	if err := decodeResponse(stdout.data.Bytes(), output); err != nil {
		return fmt.Errorf("%s runner: expected valid response JSON", input.Role)
	}
	return nil
}

type cappedOutput struct {
	data     bytes.Buffer
	exceeded bool
}

func (b *cappedOutput) Write(p []byte) (int, error) {
	if b.data.Len()+len(p) > maxResponse {
		b.exceeded = true
		return 0, errors.New("runner output limit exceeded")
	}
	return b.data.Write(p)
}
