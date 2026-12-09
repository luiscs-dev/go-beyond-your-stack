package skills

import (
	"encoding/json"
	"fmt"
	"strings"
	"sort"
	"pathfinder"
)

// ID uniquely identifies a skill in the taxonomy.
type ID int

// Skill represents a node in the skill taxonomy.
// ParentID is a pointer (*ID) rather than a value so JSON null (root skill)
// can be distinguished from a zero ID.
type Skill struct {
	ID       ID     `json:"id"`
	Name     string `json:"name"`
	ParentID *ID    `json:"parent_id"`
}

// Graph holds an indexed, validated skill taxonomy.
// Load and Parse return *Graph so callers share a single immutable index
// without copying its internal maps.
type Graph struct {
	// byID stores Skill by value because Skill is a small, immutable struct.
	byID     map[ID]Skill
	children map[ID][]ID
	names    map[string]ID
}

// Load parses the embedded skills.json taxonomy into a Graph.
func Load() (*Graph, error) {
	g, err := Parse(pathfinder.SkillsJSON)
	if err != nil {
		return nil, fmt.Errorf("load embedded skills: %w", err)
	}
	return g, nil
}

// Parse unmarshals JSON skill definitions and indexes them in two passes
// because input entries are not guaranteed to be ordered parent-first.
// It rejects duplicate IDs, dangling parent references, and cycles.
func Parse(data []byte) (*Graph, error) {
	var raw []Skill
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("unmarshal skills: %w", err)
	}

	byID := make(map[ID]Skill, len(raw))
	// Pass 1: index all skills by ID and reject duplicates.
	for _, s := range raw {
		if _, exists := byID[s.ID]; exists {
			return nil, fmt.Errorf("duplicate skill id %d", s.ID)
		}
		byID[s.ID] = s
	}

	children := make(map[ID][]ID)
	// Pass 2: validate parent references and build child adjacency lists.
	for _, s := range raw {
		if s.ParentID == nil {
			continue
		}
		parentID := *s.ParentID
		if _, exists := byID[parentID]; !exists {
			return nil, fmt.Errorf("skill %d (%s) references missing parent %d", s.ID, s.Name, parentID)
		}
		children[parentID] = append(children[parentID], s.ID)
	}

	if err := detectCycles(raw, byID); err != nil {
		return nil, err
	}

	names := buildNameIndex(raw)

	return &Graph{
		byID:     byID,
		children: children,
		names:    names,
	}, nil
}

func detectCycles(raw []Skill, byID map[ID]Skill) error {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[ID]int, len(raw))

	for _, s := range raw {
		if state[s.ID] == visited {
			continue
		}
		var path []ID
		cur := s.ID
		for {
			if state[cur] == visiting {
				return fmt.Errorf("cycle detected involving skill %d", cur)
			}
			if state[cur] == visited {
				break
			}
			state[cur] = visiting
			path = append(path, cur)

			skill := byID[cur]
			if skill.ParentID == nil {
				break
			}
			cur = *skill.ParentID
		}
		for _, id := range path {
			state[id] = visited
		}
	}
	return nil
}

func buildNameIndex(raw []Skill) map[string]ID {
	names := make(map[string]ID, len(raw)*2)
	for _, s := range raw {
		key := normalize(s.Name)
		if key != "" {
			names[key] = s.ID
		}
	}

	// Common shorthand aliases mapped to canonical skill names.
	// Exact skill names registered above take precedence.
	aliases := map[string]string{
		"js":       "javascript",
		"ts":       "typescript",
		"node":     "node.js",
		"nodejs":   "node.js",
		"react":    "react.js",
		"reactjs":  "react.js",
		"next":     "next.js",
		"nextjs":   "next.js",
		"postgres": "postgresql",
		"go":       "golang",
		"k8s":      "kubernetes",
		"dotnet":   ".net",
	}
	for alias, canonical := range aliases {
		if _, exists := names[alias]; exists {
			continue
		}
		if id, ok := names[canonical]; ok {
			names[alias] = id
		}
	}

	return names
}

func normalize(text string) string {
	return strings.ToLower(strings.TrimSpace(text))
}

// Skill returns the Skill for id by value and whether it exists.
// Returning Skill by value prevents callers from mutating graph state.
func (g *Graph) Skill(id ID) (Skill, bool) {
	s, ok := g.byID[id]
	return s, ok
}

// Ancestors returns the ancestor chain for id ordered from immediate parent
// up to the root skill.
func (g *Graph) Ancestors(id ID) []Skill {
	cur, ok := g.byID[id]
	if !ok {
		return nil
	}
	var out []Skill
	for cur.ParentID != nil {
		parent, ok := g.byID[*cur.ParentID]
		if !ok {
			break
		}
		out = append(out, parent)
		cur = parent
	}
	return out
}

// Children returns the direct child skills of id.
func (g *Graph) Children(id ID) []Skill {
	ids := g.children[id]
	if len(ids) == 0 {
		return nil
	}
	out := make([]Skill, 0, len(ids))
	for _, childID := range ids {
		out = append(out, g.byID[childID])
	}
	return out
}

// Resolve matches a free-text skill name or alias to its ID (case-insensitive).
func (g *Graph) Resolve(text string) (ID, bool) {
	id, ok := g.names[normalize(text)]
	return id, ok
}

// All returns every skill sorted by ID. The sort makes the order
// deterministic, because Go map iteration order is random. Callers get
// copies of the skills (Skill is returned by value), so they cannot
// change the graph.
func (g *Graph) All() []Skill {
	out := make([]Skill, 0, len(g.byID))
	for _, s := range g.byID {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}