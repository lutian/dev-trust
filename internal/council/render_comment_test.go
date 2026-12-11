package council_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/council"
)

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
	expanded := strings.ReplaceAll(strings.ReplaceAll(got, open, ""), close, "")
	if full := council.RenderReport(report); expanded != full || strings.Contains(full, "<details>") {
		t.Fatal("comment and terminal must share all content, with terminal specialists expanded")
	}
}
