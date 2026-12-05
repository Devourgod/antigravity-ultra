package skills

import (
	"os"
	"path/filepath"
	"strings"
)

type Skill struct {
	Name        string
	Description string
	Path        string
	Body        string
}

// Load reads every <dir>/<name>/SKILL.md. Missing directories are ignored.
func Load(dir string) []Skill {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Skill
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name(), "SKILL.md")
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		body := string(data)
		name, desc := e.Name(), ""
		if meta, rest, ok := splitFrontmatter(body); ok {
			body = rest
			for _, line := range strings.Split(meta, "\n") {
				key, val, found := strings.Cut(line, ":")
				if !found {
					continue
				}
				switch strings.TrimSpace(key) {
				case "name":
					if v := strings.TrimSpace(val); v != "" {
						name = v
					}
				case "description":
					desc = strings.TrimSpace(val)
				}
			}
		}
		out = append(out, Skill{Name: name, Description: desc, Path: path, Body: body})
	}
	return out
}

func splitFrontmatter(body string) (meta, rest string, ok bool) {
	text := strings.TrimLeft(body, "\ufeff")
	if !strings.HasPrefix(text, "---") {
		return "", body, false
	}
	rest = strings.TrimPrefix(text, "---")
	rest = strings.TrimPrefix(rest, "\r\n")
	rest = strings.TrimPrefix(rest, "\n")
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return "", body, false
	}
	meta = rest[:idx]
	after := rest[idx+4:]
	after = strings.TrimPrefix(after, "\r\n")
	after = strings.TrimPrefix(after, "\n")
	return meta, after, true
}

func LoadAll(dirs ...string) []Skill {
	seen := map[string]bool{}
	var out []Skill
	for _, dir := range dirs {
		for _, s := range Load(dir) {
			if seen[s.Name] {
				continue
			}
			seen[s.Name] = true
			out = append(out, s)
		}
	}
	return out
}

func Find(dirs []string, name string) (Skill, bool) {
	for _, s := range LoadAll(dirs...) {
		if s.Name == name {
			return s, true
		}
	}
	return Skill{}, false
}
