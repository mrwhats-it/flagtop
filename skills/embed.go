// Package skills bundles the flagtop Agent Skill into the binary, so
// `flagtop skill install` works after a plain `go install`.
package skills

import _ "embed"

// FlagtopSkill is the contents of skills/flagtop/SKILL.md.
//
//go:embed flagtop/SKILL.md
var FlagtopSkill []byte
