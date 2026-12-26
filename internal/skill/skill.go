// Package skill embeds the agent skill printed by "dbf skill".
package skill

import _ "embed"

//go:embed SKILL.md
var content string

// Content returns the complete SKILL.md document, including its frontmatter.
func Content() string {
	return content
}
