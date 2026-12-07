package pathfinder

import _ "embed"

// SkillsJSON holds the embedded base skill graph from skills.json.
//
//go:embed skills.json
var SkillsJSON []byte
