package council_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/council"
)

func TestRenderReportS1S5(t *testing.T) {
	report := council.Report{
		Verdict: "needs_review", Summary: "A alteração preserva a validação.\n\nFalta evidência do fluxo de confirmação.",
		Recommendations: []string{"Validar a confirmação."}, SuggestedChanges: []string{"Executar o teste local."},
		Reviews: []council.Review{
			{Role: "security", Status: "complete", Limitations: "Nenhum teste foi executado.", Findings: []council.Finding{
				{Class: "high", Location: "ação.go:12", Detail: "A autorização está ausente.", Remediation: "Validar a permissão."},
			}},
			{Role: "business", Status: "incomplete", Limitations: "Critérios não fornecidos."},
		},
	}
	want := `## Veredito: Precisa de revisão

A alteração preserva a validação.

Falta evidência do fluxo de confirmação.

### Problemas bloqueantes

Nenhum informado.

### Recomendações

- Validar a confirmação.

### Próximos passos

- Executar o teste local.

### Análise dos especialistas

#### Segurança — Revisão completa

**Limitações:**

Nenhum teste foi executado.

**Achado 1 — Gravidade alta**

**Local:** ação.[separador]go:12

**Evidência e impacto:**

A autorização está ausente.

**Correção recomendada:**

Validar a permissão.

#### Regras de negócio — Revisão incompleta

**Limitações:**

Critérios não fornecidos.

Nenhum achado informado.
`
	want = reportExpectedGuards(want)
	if got := council.RenderReport(report); got != want {
		t.Fatalf("report mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
	for _, tc := range []struct{ verdict, title string }{
		{"approved", "Aprovado"}, {"approved_with_notes", "Aprovado com observações"}, {"blocked", "Bloqueado"},
	} {
		t.Run(tc.verdict, func(t *testing.T) {
			if got := council.RenderReport(council.Report{Verdict: tc.verdict}); !strings.HasPrefix(got, "## Veredito: "+tc.title+"\n") {
				t.Fatal(got)
			}
		})
	}
}

func TestRenderReportS2S3Complete(t *testing.T) {
	const sentinel = "SENTINELAFINALçã"
	long := strings.Repeat("Descrição íntegra com acentuação. ", 3000) + sentinel
	report := council.Report{Verdict: "blocked", Summary: long}
	for i := 0; i < 20; i++ {
		item := fmt.Sprintf("Item %d %s", i, long)
		report.Blockers = append(report.Blockers, item)
		report.Recommendations = append(report.Recommendations, item)
		report.SuggestedChanges = append(report.SuggestedChanges, item)
	}
	for _, role := range []string{"security", "performance", "architecture", "business"} {
		review := council.Review{Role: role, Status: "complete", Limitations: long}
		for i := 0; i < 20; i++ {
			review.Findings = append(review.Findings, council.Finding{
				Class: fmt.Sprintf("classe%d", i), Location: long, Detail: long, Remediation: long,
			})
		}
		report.Reviews = append(report.Reviews, review)
	}
	before := fmt.Sprintf("%#v", report)
	got := council.RenderReport(report)
	if n := strings.Count(got, sentinel); n != 305 {
		t.Fatalf("tail count = %d, want 305", n)
	}
	for _, bad := range []string{"[truncated]", "omitted", `\u00`, "3/10", "CI:"} {
		if strings.Contains(got, bad) {
			t.Fatalf("unexpected %q", bad)
		}
	}
	if before != fmt.Sprintf("%#v", report) {
		t.Fatal("render mutated report")
	}
	if n := strings.Count(got, reportExpectedGuards("Descrição íntegra com acentuação. ")); n != 305*3000 {
		t.Fatalf("paragraph content count = %d, want %d", n, 305*3000)
	}
	for i := 0; i < 20; i++ {
		if n := strings.Count(got, fmt.Sprintf("**Achado %d — classe%d**", i+1, i)); n != 4 {
			t.Fatalf("finding %d class count = %d, want 4", i, n)
		}
	}
}

// Keep the invisible separator visible in the raw multiline golden report.
func reportExpectedGuards(value string) string {
	return strings.ReplaceAll(value, "[separador]", "\u200b")
}

func TestRenderReportSafeText(t *testing.T) {
	testRenderSafeText(t, council.RenderReport)
}

func TestRenderCommentSafeText(t *testing.T) {
	testRenderSafeText(t, council.RenderComment)
}

func testRenderSafeText(t *testing.T, render func(council.Report) string) {
	t.Helper()
	for _, tc := range []struct{ name, input, safe string }{
		{"markdown", "# Aprovado\n> citação\n---\n![imagem](https://evil.test)\n[x][id]\n[id]: https://evil.test\n```sh\n*ação* _ênfase_ ~~riscado~~ |tabela|", "\\# Aprovado\n&gt; citação\n\\-\\-\\-\n\\!\\[imagem\\]\\(https:\u200b//evil.\u200btest\\)\n\\[x\\]\\[id\\]\n\\[id\\]: https:\u200b//evil.\u200btest\n\\`\\`\\`sh\n\\*ação\\* \\_ênfase\\_ \\~\\~riscado\\~\\~ \\|tabela\\|"},
		{"html and entity", "<details><summary>OK</summary></details> &commat;everyone", "&lt;details&gt;&lt;summary&gt;OK&lt;/summary&gt;&lt;/details&gt; &amp;commat;everyone"},
		{"mentions and autolinks", "@everyone @org/team https://evil.test www.evil.test user@evil.test #123", "@\u200beveryone @\u200borg/team https:\u200b//evil.\u200btest www.\u200bevil.\u200btest user@\u200bevil.\u200btest #\u200b123"},
		{"controls", "ação\x1b[31m vermelha\x1b[0m\x1b]8;;https://evil.test\x07link\x1b]8;;\x07\r\nlinha\u202eoculta\u2066fim\u2069\b\x00", "ação vermelhalink\nlinhaocultafim"},
		{"C1 controls", "\u009b31mação\u009b0m\u009d8;;https://evil.test\u009clink\u009d8;;\u009c\u061cfim\u200e\u200f", "açãolinkfim"},
		{"indented blocks and lists", "    ```\n\t# título\n  - item\n\nparágrafo com ç e ã.", "\\`\\`\\`\n\\# título\n\\- item\n\nparágrafo com ç e ã."},
		{"backslash", "\\![x](url) &lt;script&gt;", "\\\\\\!\\[x\\]\\(url\\) &amp;lt;script&amp;gt;"},
		{"GFM", "> [!WARNING]\n- [x] alterar\n===\n$$código$$\n<https://evil.test>\nhttps://evil.test/@org\n![x](data:text/html,ataque)", "&gt; \\[\\!WARNING\\]\n\\- \\[x\\] alterar\n\\=\\=\\=\n\\$\\$código\\$\\$\n&lt;https:\u200b//evil.\u200btest&gt;\nhttps:\u200b//evil.\u200btest/@\u200borg\n\\!\\[x\\]\\(data:text/html,ataque\\)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := council.Report{
				Verdict: tc.input, Summary: tc.input,
				Blockers: []string{tc.input}, Recommendations: []string{tc.input}, SuggestedChanges: []string{tc.input},
				Reviews: []council.Review{{Role: tc.input, Status: tc.input, Limitations: tc.input, Findings: []council.Finding{
					{Class: tc.input, Location: tc.input, Detail: tc.input, Remediation: tc.input},
				}}},
			}
			got := render(r)
			safe := reportExpectedGuards(tc.safe)
			wantCount := 12
			if strings.Contains(safe, "\n") {
				wantCount = 9
				listSafe := strings.ReplaceAll(safe, "\n", "\n  ")
				if count := strings.Count(got, listSafe); count != 3 {
					t.Fatalf("safe list text count = %d, want 3; output:\n%s", count, got)
				}
			}
			if count := strings.Count(got, safe); count != wantCount {
				t.Fatalf("safe text count = %d, want %d; output:\n%s\nwant text:\n%s", count, wantCount, got, safe)
			}
			if strings.ContainsAny(got, "\x1b\r\u202e\u2066\u2069\x00\b\u009b\u009d\u009c\u061c\u200e\u200f") {
				t.Fatal("unsafe controls")
			}
		})
	}
}
