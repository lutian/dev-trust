// Package skills embeds the agent skills dev-trust ships.
package skills

import "embed"

// FS holds every shipped skill at <name>/SKILL.md.
//
//go:embed trust-loop trust-feedback-loop trust-feature-map trust-architecture
var FS embed.FS

// ShippedVersions lists the sha256 of every SKILL.md text dev-trust has
// shipped, one "<hash>  <skill>" per line, so a project copy of an earlier
// version is still dev-trust's own text.
//
//go:embed shipped-versions.txt
var ShippedVersions string
