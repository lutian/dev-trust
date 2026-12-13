package council_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/council"
	"github.com/lutian/dev-trust/internal/githubpr"
)

func TestRenderCommentCompactsOnlyEngineGeneratedPartialEvidence(t *testing.T) {
	securityLimit := strings.Repeat("security evidence ", 500) + "SECURITYLIMITATIONEND"
	architectureLimit := strings.Repeat("architecture gap ", 400) + "ARCHITECTURELIMITATIONEND"
	securityGap := "Revisão de Segurança incompleta: " + securityLimit
	architectureGap := "Revisão de Arquitetura incompleta: " + architectureLimit
	securityStep := "Resolva a limitação da revisão de Segurança e execute a validação novamente: " + securityLimit
	architectureStep := "Resolva a limitação da revisão de Arquitetura e execute a validação novamente: " + architectureLimit
	report := council.Report{
		Verdict: "blocked",
		Summary: "Judge rationale. Original judge note: " + securityGap + "\n" + securityGap + "\n" + architectureGap,
		Blockers: []string{"JUDGEBLOCKER"}, Recommendations: []string{"JUDGERECOMMENDATION"},
		SuggestedChanges: []string{"JUDGEVALIDATIONSTEP", securityStep, securityStep, architectureStep},
		Reviews: []council.Review{
			{Role: "security", Status: "incomplete", Limitations: securityLimit, Findings: []council.Finding{{
				Class: "high", Location: "authlocation1", Detail: "SECURITYFINDINGDETAIL", Remediation: "SECURITYFINDINGFIX",
			}}},
			{Role: "architecture", Status: "incomplete", Limitations: architectureLimit, Findings: []council.Finding{{
				Class: "high", Location: "architecturelocation2", Detail: "ARCHITECTUREFINDINGDETAIL", Remediation: "ARCHITECTUREFINDINGFIX",
			}}},
		},
	}
	before := fmt.Sprintf("%#v", report)
	comment := council.RenderComment(report)
	full := council.RenderReport(report)
	identity := "\nHEAD analisado: " + strings.Repeat("a", 40) + "\n\nBase analisada: " + strings.Repeat("b", 40) + "\n"
	commentSuffix := identity + "\nRevisão informativa; não é uma decisão de merge nem uma revisão formal do GitHub.\n"
	if len(full+commentSuffix) <= githubpr.MaxCommentBytes {
		t.Fatalf("fixture must exceed the comment limit before compaction: %d bytes", len(full+commentSuffix))
	}
	if len(comment+commentSuffix) > githubpr.MaxCommentBytes {
		t.Fatalf("complete compact comment exceeds the limit: %d bytes", len(comment+commentSuffix))
	}
	for _, text := range []string{
		"Judge rationale.", "JUDGEBLOCKER", "JUDGERECOMMENDATION", "JUDGEVALIDATIONSTEP",
		"Revisão de Segurança incompleta; a limitação completa está em Análise dos especialistas.",
		"Revisão de Arquitetura incompleta; a limitação completa está em Análise dos especialistas.",
		"Resolva a limitação da revisão de Segurança detalhada em Análise dos especialistas e execute a validação novamente.",
		"Resolva a limitação da revisão de Arquitetura detalhada em Análise dos especialistas e execute a validação novamente.",
		"SECURITYLIMITATIONEND", "ARCHITECTURELIMITATIONEND", "SECURITYFINDINGDETAIL", "SECURITYFINDINGFIX",
		"ARCHITECTUREFINDINGDETAIL", "ARCHITECTUREFINDINGFIX", "authlocation1", "architecturelocation2",
	} {
		if !strings.Contains(comment, text) {
			t.Fatalf("compact comment omitted %q", text)
		}
	}
	if got := strings.Count(comment, securityLimit); got != 3 {
		t.Fatalf("security limitation occurrences = %d, want judge summary + judge step + reviewer limitation (3)", got)
	}
	if got := strings.Count(comment, architectureLimit); got != 1 {
		t.Fatalf("architecture limitation occurrences = %d, want reviewer limitation only (1)", got)
	}
	if strings.Count(comment, securityGap) != 1 || strings.Count(comment, securityStep) != 1 {
		t.Fatal("judge-authored text matching an engine-generated suffix was not preserved")
	}
	if strings.Count(full, securityLimit) != 5 || strings.Count(full, architectureLimit) != 3 {
		t.Fatal("expanded terminal report must retain all original repeated fields")
	}
	if before != fmt.Sprintf("%#v", report) {
		t.Fatal("render mutated report")
	}
}

func TestRenderCommentUsesReversibleLocationAliasesAndCompactFields(t *testing.T) {
	report := council.Report{
		Verdict: "blocked", Summary: "A validação falhou.",
		Blockers: []string{"JUDGEBLOCKER"}, Recommendations: []string{"JUDGERECOMMENDATION"},
		SuggestedChanges: []string{"JUDGEVALIDATION"},
		Reviews: []council.Review{{Role: "security", Status: "complete", Findings: []council.Finding{
			{Class: "high", Location: "app/Service/Assistant/field/fieldBackend:42", Detail: "primeira linha\n- lista\n> citação\n```fence\nKeep app/Service/Assistant/field/keep as literal evidence", Remediation: "aplicar validação"},
			{Class: "medium", Location: "app/Service/Assistant/AssistantActionService:18", Detail: "segunda evidência", Remediation: "segunda correção"},
			{Class: "low", Location: "app/Service/Assistantish/other:7", Detail: "prefixo diferente", Remediation: "manter completo"},
		}}},
	}
	for i := 0; i < 12; i++ {
		report.Reviews[0].Findings = append(report.Reviews[0].Findings, council.Finding{
			Class: "low", Location: fmt.Sprintf("app/Service/Assistant/field/extra%d:1", i+1),
			Detail: fmt.Sprintf("extra evidence %d", i+1), Remediation: fmt.Sprintf("extra remediation %d", i+1),
		})
	}
	before := fmt.Sprintf("%#v", report)
	comment := council.RenderComment(report)
	terminal := council.RenderReport(report)
	for _, text := range []string{
		"**Caminhos abreviados:** A/ = app/Service/Assistant/; F/ = app/Service/Assistant/field/.",
		"**#1 · Gravidade alta · Local:** F/fieldBackend:42",
		"**Evidência/impacto:** primeira linha\n\\- lista\n&gt; citação\n\\`\\`\\`fence\nKeep app/Service/Assistant/field/keep as literal evidence",
		"**Correção:** aplicar validação",
		"**#2 · Gravidade média · Local:** A/AssistantActionService:18",
		"**#3 · Gravidade baixa · Local:** app/Service/Assistantish/other:7",
		"JUDGEBLOCKER", "JUDGERECOMMENDATION", "JUDGEVALIDATION", "extra evidence 12", "extra remediation 12",
	} {
		if !strings.Contains(comment, text) {
			t.Fatalf("compact comment omitted or misformatted %q", text)
		}
	}
	if strings.Contains(comment, "app/Service/Assistant/field/fieldBackend:42") || strings.Contains(comment, "app/Service/Assistant/AssistantActionService:18") {
		t.Fatal("comment did not replace only the exact location prefixes with aliases")
	}
	if !strings.Contains(terminal, "app/Service/Assistant/field/fieldBackend:42") || !strings.Contains(terminal, "app/Service/Assistant/AssistantActionService:18") || strings.Contains(terminal, "F/fieldBackend:42") {
		t.Fatal("terminal report must retain full, unaliased locations")
	}
	if len(comment) >= len(terminal) {
		t.Fatalf("comment layout is not smaller than terminal output: comment=%d terminal=%d", len(comment), len(terminal))
	}
	if before != fmt.Sprintf("%#v", report) {
		t.Fatal("render mutated report")
	}
}

func TestRenderCommentKeepsLiteralAliasLocationsDistinct(t *testing.T) {
	for _, tc := range []struct {
		name, fullLocation, literalLocation, retainedFullLocation, retainedAlias, usedLegend, disabledLegend string
	}{
		{
			"assistant", "app/Service/Assistant/file:1", "A/file:1",
			"app/Service/Assistant/field/other:2", "F/other:2",
			"F/ = app/Service/Assistant/field/", "A/ = app/Service/Assistant/",
		},
		{
			"field", "app/Service/Assistant/field/file:1", "F/file:1",
			"app/Service/Assistant/other:2", "A/other:2",
			"A/ = app/Service/Assistant/", "F/ = app/Service/Assistant/field/",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := council.Report{
				Verdict: "blocked",
				Reviews: []council.Review{{Role: "security", Status: "complete", Findings: []council.Finding{
					{Class: "high", Location: tc.fullLocation, Detail: "first evidence", Remediation: "first fix"},
					{Class: "high", Location: tc.literalLocation, Detail: "second evidence", Remediation: "second fix"},
					{Class: "medium", Location: tc.retainedFullLocation, Detail: "third evidence", Remediation: "third fix"},
				}}},
			}
			comment := council.RenderComment(report)
			first := fmt.Sprintf("**#1 · Gravidade alta · Local:** %s", tc.fullLocation)
			second := fmt.Sprintf("**#2 · Gravidade alta · Local:** %s", tc.literalLocation)
			third := fmt.Sprintf("**#3 · Gravidade média · Local:** %s", tc.retainedAlias)
			firstAt, secondAt, thirdAt := strings.Index(comment, first), strings.Index(comment, second), strings.Index(comment, third)
			if firstAt < 0 || secondAt < 0 || thirdAt < 0 || firstAt >= secondAt || secondAt >= thirdAt {
				t.Fatalf("locations were not preserved in order: first=%q second=%q third=%q\n%s", first, second, third, comment)
			}
			if !strings.Contains(comment, "**Caminhos abreviados:** "+tc.usedLegend+".") || strings.Contains(comment, tc.disabledLegend) {
				t.Fatalf("only the unambiguous alias should be emitted: want %q and not %q\n%s", tc.usedLegend, tc.disabledLegend, comment)
			}
		})
	}
}

func TestRenderCommentKeepsNormalizedLiteralAliasLocationsDistinct(t *testing.T) {
	for _, tc := range []struct{ name, fullLocation, alias string }{
		{"assistant", "app/Service/Assistant/file:1", "A/"},
		{"field", "app/Service/Assistant/field/file:1", "F/"},
	} {
		for _, prefix := range []string{" ", "\x1b[31m"} {
			t.Run(fmt.Sprintf("%s/%q", tc.name, prefix), func(t *testing.T) {
				report := council.Report{
					Verdict: "blocked",
					Reviews: []council.Review{{Role: "security", Status: "complete", Findings: []council.Finding{
						{Class: "high", Location: tc.fullLocation, Detail: "first evidence", Remediation: "first fix"},
						{Class: "high", Location: prefix + tc.alias + "file:1", Detail: "second evidence", Remediation: "second fix"},
					}}},
				}
				comment := council.RenderComment(report)
				full := fmt.Sprintf("**#1 · Gravidade alta · Local:** %s", tc.fullLocation)
				literal := fmt.Sprintf("**#2 · Gravidade alta · Local:** %sfile:1", tc.alias)
				if !strings.Contains(comment, full) || !strings.Contains(comment, literal) {
					t.Fatalf("normalized distinct locations were lost: full=%q literal=%q\n%s", full, literal, comment)
				}
				if strings.Contains(comment, tc.alias+" = ") {
					t.Fatalf("normalized literal location must disable alias %q\n%s", tc.alias, comment)
				}
			})
		}
	}
}

func TestRenderCommentS6(t *testing.T) {
	const sentinel = "FIMDOSACHADOSçã"
	report := council.Report{
		Verdict: "needs_review", Summary: "A correção está presente; falta validar a autorização.",
		Blockers: []string{"Bloqueio confirmado."}, Recommendations: []string{"Verificar a permissão."},
		SuggestedChanges: []string{"Executar os testes de autorização."},
	}
	for _, status := range []string{"complete", "incomplete"} {
		review := council.Review{Role: "security", Status: status, Limitations: "<details><summary>forjado</summary></details>"}
		for i := 0; i < 20; i++ {
			review.Findings = append(review.Findings, council.Finding{
				Class: "high", Location: fmt.Sprintf("ação.go:%d", i+1),
				Detail: strings.Repeat("Descrição íntegra. ", 1000) + sentinel,
				Remediation: "Validar a autorização.",
			})
		}
		report.Reviews = append(report.Reviews, review)
	}
	got := council.RenderComment(report)
	const open = "\n<details>\n<summary>Análise completa dos especialistas</summary>\n"
	const close = "\n</details>\n"
	if strings.Count(got, open) != 1 || strings.Count(got, "<details>") != 1 || strings.Count(got, close) != 1 || strings.Count(got, "<summary>") != 1 {
		t.Fatal("comment must have exactly one program-owned details/summary section")
	}
	front, detail, ok := strings.Cut(got, open)
	if !ok || !strings.HasPrefix(front, "## Veredito: Precisa de revisão\n") {
		t.Fatal("localized verdict must precede details")
	}
	for _, text := range []string{"A correção está presente; falta validar a autorização", "### Problemas bloqueantes", "Bloqueio confirmado", "### Recomendações", "Verificar a permissão", "### Próximos passos", "Executar os testes de autorização"} {
		if !strings.Contains(front, text) {
			t.Fatalf("missing front matter %q", text)
		}
	}
	if strings.Contains(front, "**Achado") || !strings.HasPrefix(detail, "\n### Análise dos especialistas\n") || !strings.HasSuffix(detail, close) {
		t.Fatal("specialists must be complete Markdown inside the details section")
	}
	if n := strings.Count(detail, sentinel); n != 40 {
		t.Fatalf("findings retained = %d, want 40", n)
	}
	for _, status := range []string{"Revisão completa", "Revisão incompleta"} {
		if !strings.Contains(detail, status) {
			t.Fatalf("missing real status %q", status)
		}
	}
	full := council.RenderReport(report)
	if strings.Contains(full, "<details>") {
		t.Fatal("terminal specialists must stay expanded")
	}
	if !strings.Contains(full, "\n\n**Local:**") || strings.Contains(got, "\n\n**Local:**") {
		t.Fatal("terminal findings must remain expanded while comment findings use compact formatting")
	}
}
