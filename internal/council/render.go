package council

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

var reportTerminalSequence = regexp.MustCompile(`(?:\x1b\[|\x{009b})[0-?]*[ -/]*[@-~]|(?:\x1b\]|\x{009d})[^\x07\x1b\x{009c}]*(?:\x07|\x1b\\|\x{009c})|\x1b[@-_]`)

// RenderReport formats the complete Council decision for display and publication.
// Model-authored fields are text, never trusted Markdown or terminal commands.
func RenderReport(report Report) string {
	return renderReport(report, false)
}

// RenderComment formats a complete review for a visually concise PR comment.
// Specialist evidence is collapsed, never shortened or omitted.
func RenderComment(report Report) string {
	return renderReport(report, true)
}

func renderReport(report Report, collapseSpecialists bool) string {
	var out strings.Builder
	fmt.Fprintf(&out, "## Veredito: %s\n", reportLabel(report.Verdict))
	if report.Summary != "" {
		fmt.Fprintf(&out, "\n%s\n", reportText(report.Summary))
	}
	for _, section := range []struct {
		title string
		items []string
	}{
		{"Problemas bloqueantes", report.Blockers},
		{"Recomendações", report.Recommendations},
		{"Próximos passos", report.SuggestedChanges},
	} {
		fmt.Fprintf(&out, "\n### %s\n\n", section.title)
		if len(section.items) == 0 {
			out.WriteString("Nenhum informado.\n")
		}
		for _, item := range section.items {
			text := strings.ReplaceAll(reportText(item), "\n", "\n  ")
			fmt.Fprintf(&out, "- %s\n", text)
		}
	}
	if collapseSpecialists {
		out.WriteString("\n<details>\n<summary>Análise completa dos especialistas</summary>\n")
	}
	out.WriteString("\n### Análise dos especialistas\n")
	if len(report.Reviews) == 0 {
		out.WriteString("\nNenhuma análise de especialista informada.\n")
	}
	for _, review := range report.Reviews {
		fmt.Fprintf(&out, "\n#### %s — %s\n", reportLabel(review.Role), reportLabel(review.Status))
		if review.Limitations != "" {
			fmt.Fprintf(&out, "\n**Limitações:**\n\n%s\n", reportText(review.Limitations))
		}
		if len(review.Findings) == 0 {
			out.WriteString("\nNenhum achado informado.\n")
		}
		for i, finding := range review.Findings {
			fmt.Fprintf(&out, "\n**Achado %d — %s**\n\n**Local:** %s\n\n**Evidência e impacto:**\n\n%s\n\n**Correção recomendada:**\n\n%s\n",
				i+1, reportLabel(finding.Class), reportText(finding.Location), reportText(finding.Detail), reportText(finding.Remediation))
		}
	}
	if collapseSpecialists {
		out.WriteString("\n</details>\n")
	}
	return out.String()
}

func reportLabel(value string) string {
	switch value {
	case "approved":
		return "Aprovado"
	case "approved_with_notes":
		return "Aprovado com observações"
	case "needs_review":
		return "Precisa de revisão"
	case "blocked":
		return "Bloqueado"
	case "security":
		return "Segurança"
	case "performance":
		return "Desempenho"
	case "architecture":
		return "Arquitetura"
	case "business":
		return "Regras de negócio"
	case "complete":
		return "Revisão completa"
	case "incomplete":
		return "Revisão incompleta"
	case "critical":
		return "Gravidade crítica"
	case "high":
		return "Gravidade alta"
	case "medium":
		return "Gravidade média"
	case "low":
		return "Gravidade baixa"
	case "refactor_recommended":
		return "Refatoração recomendada"
	case "optional_improvement":
		return "Melhoria opcional"
	case "requirement_failure":
		return "Falha de requisito"
	case "rule_gap":
		return "Lacuna de regra"
	case "ambiguity":
		return "Ambiguidade"
	default:
		return reportText(value)
	}
}

func reportText(value string) string {
	value = reportTerminalSequence.ReplaceAllString(value, "")
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.Map(func(r rune) rune {
		switch {
		case r == '\r' || r == '\u2028' || r == '\u2029':
			return '\n'
		case r == '\t':
			return ' '
		case r == '\n':
			return r
		case unicode.IsControl(r), r == '\u061c', r == '\u200e', r == '\u200f', r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u206f':
			return -1
		default:
			return r
		}
	}, value)
	lines := strings.Split(value, "\n")
	for i, line := range lines {
		var out strings.Builder
		runes := []rune(strings.TrimSpace(line))
		for i, r := range runes {
			var next rune
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			switch r {
			case '&':
				out.WriteString("&amp;")
			case '<':
				out.WriteString("&lt;")
			case '>':
				out.WriteString("&gt;")
			case '@':
				out.WriteString("@\u200b")
			case '.':
				out.WriteRune(r)
				if unicode.IsLetter(next) || unicode.IsDigit(next) {
					out.WriteRune('\u200b')
				}
			case ':':
				out.WriteRune(r)
				if next == '/' {
					out.WriteRune('\u200b')
				}
			case '#':
				if unicode.IsDigit(next) {
					out.WriteString("#\u200b")
				} else {
					out.WriteString("\\#")
				}
			default:
				if strings.ContainsRune("\\`*_{}[]()+-!|~=$", r) {
					out.WriteByte('\\')
				}
				out.WriteRune(r)
			}
		}
		lines[i] = out.String()
	}
	// Zero-width separators prevent linkification and notifications even when a
	// publisher recognizes mentions, references or URLs after rendering Markdown.
	return strings.Join(lines, "\n")
}
