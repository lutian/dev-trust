package council

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const (
	assistantLocationPrefix      = "app/Service/Assistant/"
	fieldAssistantLocationPrefix = assistantLocationPrefix + "field/"
	assistantLocationAlias       = "A/"
	fieldAssistantLocationAlias  = "F/"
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
	var gaps, compactGaps, steps, compactSteps []string
	for _, review := range report.Reviews {
		if review.Status != "incomplete" || review.Limitations == "" {
			continue
		}
		role := reportLabel(review.Role)
		gaps = append(gaps, fmt.Sprintf("Revisão de %s incompleta: %s", role, review.Limitations))
		compactGaps = append(compactGaps, fmt.Sprintf("Revisão de %s incompleta; a limitação completa está em Análise dos especialistas.", role))
		steps = append(steps, fmt.Sprintf("Resolva a limitação da revisão de %s e execute a validação novamente: %s", role, review.Limitations))
		compactSteps = append(compactSteps, fmt.Sprintf("Resolva a limitação da revisão de %s detalhada em Análise dos especialistas e execute a validação novamente.", role))
	}
	if len(gaps) > 0 {
		gapSuffix := "\n" + strings.Join(gaps, "\n")
		if strings.HasSuffix(report.Summary, gapSuffix) {
			report.Summary = strings.TrimSuffix(report.Summary, gapSuffix) + "\n" + strings.Join(compactGaps, "\n")
		}
		if len(report.SuggestedChanges) >= len(steps) {
			start := len(report.SuggestedChanges) - len(steps)
			matchesGeneratedSteps := true
			for i, step := range steps {
				if report.SuggestedChanges[start+i] != step {
					matchesGeneratedSteps = false
					break
				}
			}
			if matchesGeneratedSteps {
				changes := make([]string, 0, len(report.SuggestedChanges))
				changes = append(changes, report.SuggestedChanges[:start]...)
				changes = append(changes, compactSteps...)
				report.SuggestedChanges = changes
			}
		}
	}
	return renderReport(report, true)
}

func compactCommentLocation(location string) (string, string) {
	if strings.HasPrefix(location, fieldAssistantLocationPrefix) {
		return fieldAssistantLocationAlias + strings.TrimPrefix(location, fieldAssistantLocationPrefix), "F"
	}
	if strings.HasPrefix(location, assistantLocationPrefix) {
		return assistantLocationAlias + strings.TrimPrefix(location, assistantLocationPrefix), "A"
	}
	return location, ""
}

func renderReport(report Report, compactComment bool) string {
	usesAssistantAlias, usesFieldAlias := false, false
	if compactComment {
		var hasAssistantPath, hasFieldPath, hasLiteralAssistantAlias, hasLiteralFieldAlias bool
		for _, review := range report.Reviews {
			for _, finding := range review.Findings {
				location := finding.Location
				_, alias := compactCommentLocation(location)
				hasAssistantPath = hasAssistantPath || alias == "A"
				hasFieldPath = hasFieldPath || alias == "F"
				// Collision checks must use the same normalization as emitted text.
				displayedLocation := reportText(location)
				hasLiteralAssistantAlias = hasLiteralAssistantAlias || strings.Contains(displayedLocation, assistantLocationAlias)
				hasLiteralFieldAlias = hasLiteralFieldAlias || strings.Contains(displayedLocation, fieldAssistantLocationAlias)
			}
		}
		usesAssistantAlias = hasAssistantPath && !hasLiteralAssistantAlias
		usesFieldAlias = hasFieldPath && !hasLiteralFieldAlias
	}
	var out strings.Builder
	fmt.Fprintf(&out, "## Veredito: %s\n", reportLabel(report.Verdict))
	if report.JudgeModel != "" {
		// Model IDs come from the built-in provider settings, not reviewer prose.
		out.WriteString("\nNotas por modelo invocado: ")
		for _, review := range report.Reviews {
			fmt.Fprintf(&out, "%s — `%s` %d/10 · ", reportLabel(review.Role), review.Model, review.Score)
		}
		fmt.Fprintf(&out, "Juiz — `%s` %d/10\n", report.JudgeModel, report.JudgeScore)
	}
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
		if compactComment {
			fmt.Fprintf(&out, "\n### %s\n", section.title)
		} else {
			fmt.Fprintf(&out, "\n### %s\n\n", section.title)
		}
		if len(section.items) == 0 {
			out.WriteString("Nenhum informado.\n")
		}
		for _, item := range section.items {
			text := strings.ReplaceAll(reportText(item), "\n", "\n  ")
			fmt.Fprintf(&out, "- %s\n", text)
		}
	}
	if compactComment {
		out.WriteString("\n<details>\n<summary>Análise completa dos especialistas</summary>\n")
	}
	out.WriteString("\n### Análise dos especialistas\n")
	if compactComment && (usesAssistantAlias || usesFieldAlias) {
		var aliases []string
		if usesAssistantAlias {
			aliases = append(aliases, assistantLocationAlias+" = "+assistantLocationPrefix)
		}
		if usesFieldAlias {
			aliases = append(aliases, fieldAssistantLocationAlias+" = "+fieldAssistantLocationPrefix)
		}
		fmt.Fprintf(&out, "\n**Caminhos abreviados:** %s.\n", strings.Join(aliases, "; "))
	}
	if len(report.Reviews) == 0 {
		out.WriteString("\nNenhuma análise de especialista informada.\n")
	}
	for _, review := range report.Reviews {
		fmt.Fprintf(&out, "\n#### %s — %s\n", reportLabel(review.Role), reportLabel(review.Status))
		if review.Limitations != "" {
			if compactComment {
				fmt.Fprintf(&out, "\n**Limitações:** %s\n", reportText(review.Limitations))
			} else {
				fmt.Fprintf(&out, "\n**Limitações:**\n\n%s\n", reportText(review.Limitations))
			}
		}
		if len(review.Findings) == 0 {
			out.WriteString("\nNenhum achado informado.\n")
		}
		for i, finding := range review.Findings {
			if compactComment {
				location := finding.Location
				candidate, alias := compactCommentLocation(location)
				if (alias == "A" && usesAssistantAlias) || (alias == "F" && usesFieldAlias) {
					location = candidate
				}
				fmt.Fprintf(&out, "\n**#%d · %s · Local:** %s\n**Evidência/impacto:** %s\n**Correção:** %s\n",
					i+1, reportLabel(finding.Class), reportText(location), reportText(finding.Detail), reportText(finding.Remediation))
			} else {
				fmt.Fprintf(&out, "\n**Achado %d — %s**\n\n**Local:** %s\n\n**Evidência e impacto:**\n\n%s\n\n**Correção recomendada:**\n\n%s\n",
					i+1, reportLabel(finding.Class), reportText(finding.Location), reportText(finding.Detail), reportText(finding.Remediation))
			}
		}
	}
	if compactComment {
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
