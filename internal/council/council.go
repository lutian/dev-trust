// Package council runs a defensive review over one bounded candidate snapshot.
package council

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// VerdictNeedsReview denotes insufficient material evidence, never approval.
const VerdictNeedsReview = "needs_review"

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
	// Source contains complete encoded, pinned source as untrusted supporting evidence.
	// Strings keep local snapshots comparable; empty values preserve local review.
	Source string `json:"source,omitempty"`
	// SourceGaps carries stable source-gap codes and paths as model evidence.
	SourceGaps string `json:"source_gaps,omitempty"`
	// SourceGapReport carries localized details for output only, never model input.
	SourceGapReport string `json:"-"`
}

type Finding struct {
	Class       string `json:"class"`
	Location    string `json:"location"`
	Detail      string `json:"detail"`
	Remediation string `json:"remediation"`
}

type Review struct {
	Role        string    `json:"role,omitempty"`
	Model       string    `json:"model,omitempty"`
	Score       int       `json:"score"`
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
	JudgeModel       string   `json:"judge_model,omitempty"`
	JudgeScore       int      `json:"judge_score"`
}

type request struct {
	Schema       string    `json:"schema"`
	Role         string    `json:"role"`
	Instructions string    `json:"instructions"`
	Candidate    Candidate `json:"candidate"`
	Reviews      []Review  `json:"reviews,omitempty"`
}

// Run starts a fresh isolated process for each reviewer, then passes all four
// reviews to the judge. Requests use stdin where supported; Cursor's bounded
// positional prompt is passed as one argument, never interpreted as shell source.
func Run(ctx context.Context, c Candidate, runners Runners) (Report, error) {
	if strings.TrimSpace(c.Spec) == "" || strings.TrimSpace(c.Diff) == "" {
		return Report{}, errors.New("council needs a non-empty specification and diff")
	}
	return run(ctx, c, runners, false)
}

// RunPartial retains the criteria-free entry point for callers. All four
// specialists assess observable evidence, without inventing business requirements.
// Missing criteria always prevent approval; confirmed blockers still take priority.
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
	encodedSource, _ := json.Marshal(c.Source)
	if len(c.Diff)+len(c.Spec)+len(c.Evidence)+len(c.SourceGaps)+len(encodedSource)-2 > MaxInput {
		return Report{}, errors.New("candidate exceeds 512 KiB; narrow the review scope")
	}
	if runners.executable == "" || len(runners.models) != 3 {
		return Report{}, errors.New("council runners are not configured")
	}
	var reviews []Review
	var mandatory []string
	var gaps []string
	var nextSteps []string
	reviewerRoles := roles[:4]
	instructions := prompt
	if partial {
		instructions = partialPrompt
		gaps = append(gaps, "Os requisitos de negócio não foram validados.")
		nextSteps = append(nextSteps, "Forneça os requisitos de negócio e critérios de aceite e execute o conselho novamente.")
	}
	if c.SourceGaps != "" {
		displayGaps := c.SourceGapReport
		if displayGaps == "" {
			displayGaps = c.SourceGaps
		}
		gaps = append(gaps, displayGaps)
		nextSteps = append(nextSteps, "Disponibilize o contexto de código ausente ou reduza o candidato para respeitar o limite de entrada e execute o conselho novamente.")
	}
	for _, role := range reviewerRoles {
		var review reviewResponse
		if err := runners.invoke(ctx, request{"dev-trust.council/v1", role, instructions(role, c.Mode), c, nil}, &review); err != nil {
			return Report{}, err
		}
		if (review.Status != "complete" && review.Status != "incomplete") || review.Findings == nil ||
			(review.Status == "incomplete" && blank(review.Limitations)) {
			return Report{}, fmt.Errorf("%s: invalid review", role)
		}
		if !validScore(review.Score) {
			return Report{}, fmt.Errorf("%s: invalid score", role)
		}
		for _, f := range review.Findings {
			if !classes[role][f.Class] || blank(f.Location, f.Detail, f.Remediation) {
				return Report{}, fmt.Errorf("%s: invalid finding", role)
			}
			if !partial && role == "business" && (f.Class == "requirement_failure" || strings.Contains(f.Detail, "[FALHA DE REQUISITO]")) {
				mandatory = append(mandatory, fmt.Sprintf("Falha de requisito em %s: %s. Correção: %s", f.Location, f.Detail, f.Remediation))
			}
		}
		if review.Status == "incomplete" {
			gaps = append(gaps, fmt.Sprintf("Revisão de %s incompleta: %s", reportLabel(role), review.Limitations))
			nextSteps = append(nextSteps, fmt.Sprintf("Resolva a limitação da revisão de %s e execute a validação novamente: %s", reportLabel(role), review.Limitations))
		}
		reviews = append(reviews, Review{Role: role, Model: runners.model(role), Score: *review.Score, Status: review.Status,
			Findings: review.Findings, Limitations: review.Limitations})
	}
	var report judgeResponse
	if err := runners.invoke(ctx, request{"dev-trust.council/v1", "judge", instructions("judge", c.Mode), c, reviews}, &report); err != nil {
		return Report{}, err
	}
	switch report.Verdict {
	case "approved", "approved_with_notes", "blocked", VerdictNeedsReview:
	default:
		return Report{}, errors.New("judge: invalid verdict")
	}
	if report.Blockers == nil || report.Recommendations == nil || report.SuggestedChanges == nil || blank(report.Summary) ||
		blank(report.Blockers...) || blank(report.Recommendations...) || blank(report.SuggestedChanges...) ||
		(report.Verdict == "blocked") != (len(report.Blockers) > 0) || (report.Verdict == "approved_with_notes" && len(report.Recommendations) == 0) ||
		(report.Verdict == VerdictNeedsReview && len(report.SuggestedChanges) == 0) {
		return Report{}, errors.New("judge: inconsistent or incomplete verdict")
	}
	if !validScore(report.Score) {
		return Report{}, errors.New("judge: invalid score")
	}
	if len(mandatory) > 0 {
		if report.Verdict != "blocked" {
			report.Summary += "\nBloqueado: a revisão de negócio identificou uma falha de requisito."
		}
		report.Verdict = "blocked"
		report.Blockers = append(report.Blockers, mandatory...)
	}
	if len(gaps) > 0 {
		if report.Verdict == "approved" || report.Verdict == "approved_with_notes" {
			report.Verdict = VerdictNeedsReview
			report.Summary += "\nPrecisa de revisão: as evidências materiais são insuficientes; a avaliação acima não é aprovação."
		}
		report.Summary += "\n" + strings.Join(gaps, "\n")
		report.SuggestedChanges = append(report.SuggestedChanges, nextSteps...)
	}
	return Report{Verdict: report.Verdict, Summary: report.Summary, Blockers: report.Blockers,
		Recommendations: report.Recommendations, SuggestedChanges: report.SuggestedChanges, Reviews: reviews,
		JudgeModel: runners.model("judge"), JudgeScore: *report.Score}, nil
}

func validScore(score *int) bool {
	return score != nil && *score >= 0 && *score <= 10
}

type reviewResponse struct {
	Score       *int      `json:"score"`
	Status      string    `json:"status"`
	Findings    []Finding `json:"findings"`
	Limitations string    `json:"limitations"`
}

type judgeResponse struct {
	Score            *int     `json:"score"`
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
