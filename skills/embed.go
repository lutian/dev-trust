// Package skills embeds the agent skills dev-trust ships.
package skills

import "embed"

// FS holds every shipped skill at <name>/SKILL.md.
//
//go:embed trust-loop trust-feedback-loop trust-feature-map trust-architecture
var FS embed.FS
