package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// Built-in skills ship embedded in the binary, so they work in every
// project with no install. skills/ste80-humanizer is a plain copy of
// Dodaios/ste80-humanizer v4.2.0 (MIT, see its LICENSE there): SKILL.md
// plus references/. There is no update mechanism; re-copy to upgrade.
// The upstream checker script and images are not vendored: an embedded
// skill cannot run scripts, and the prose rules are in SKILL.md itself.

//go:embed skills/ste80-humanizer
var builtinSkills embed.FS

const (
	builtinSkillDir = "skills/ste80-humanizer"
	builtinSkillID  = "ste80-humanizer"
	skillBodyCap    = 32768
)

// parseSkillFrontmatter splits a leading --- block into name/description
// and the body after the closing ---. Malformed or missing frontmatter
// returns the whole text as the body.
func parseSkillFrontmatter(text string) (name, description, body string) {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", "", text
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return "", "", text
	}
	for _, line := range lines[1:end] {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "name":
			name = strings.TrimSpace(value)
		case "description":
			description = strings.TrimSpace(value)
		}
	}
	return name, description, strings.TrimLeft(strings.Join(lines[end+1:], "\n"), "\n")
}

func builtinSkillFiles() []string {
	var files []string
	_ = fs.WalkDir(builtinSkills, builtinSkillDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(p, builtinSkillDir+"/")
		if rel == "SKILL.md" || rel == "LICENSE" {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	sort.Strings(files)
	return files
}

func builtinSkillMain() (description, body string, err error) {
	raw, err := fs.ReadFile(builtinSkills, builtinSkillDir+"/SKILL.md")
	if err != nil {
		return "", "", err
	}
	_, description, body = parseSkillFrontmatter(string(raw))
	return description, body, nil
}

// SkillTool loads a built-in skill's instructions by ID. Read-only, so it
// runs in plan mode and in parallel batches like read.
func SkillTool() Tool {
	description, _, err := builtinSkillMain()
	if err != nil || description == "" {
		description = "Rewrite AI-sounding text in plain, clear sentences (STE80)"
	}
	catalog := "Load a skill's instructions by ID. Available:\n" +
		builtinSkillID + ": " + truncateRunes(description, 120) + "\n" +
		"Preferred for rewriting/humanizing drafts, docs, articles, user-facing messages, or STE style (skip for short replies). " +
		"Call again with path to read a supporting file, e.g. references/ai-tells.md."
	return Tool{
		Name:        "skill",
		Description: catalog,
		Schema:      json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"skill ID, e.g. ste80-humanizer"},"path":{"type":"string","description":"optional supporting file relative to the skill dir, e.g. references/ai-tells.md"}},"required":["id"]}`),
		Fn: func(ctx context.Context, args string) (string, error) {
			var a struct {
				ID   string `json:"id"`
				Path string `json:"path"`
			}
			if err := json.Unmarshal([]byte(normalizeArgs(args)), &a); err != nil {
				return "", fmt.Errorf("bad arguments: %w", err)
			}
			id := strings.TrimSpace(a.ID)
			if id == "" {
				return "", fmt.Errorf("skill: id is required (available: %s)", builtinSkillID)
			}
			if !strings.EqualFold(id, builtinSkillID) {
				return "", fmt.Errorf("skill: unknown id %q (available: %s)", id, builtinSkillID)
			}
			if rel := strings.TrimSpace(a.Path); rel != "" {
				rel = path.Clean(rel)
				files := builtinSkillFiles()
				known := false
				for _, f := range files {
					if f == rel {
						known = true
						break
					}
				}
				if !known {
					return "", fmt.Errorf("skill: unknown supporting file %q (available: %s)", rel, strings.Join(files, ", "))
				}
				raw, err := fs.ReadFile(builtinSkills, builtinSkillDir+"/"+rel)
				if err != nil {
					return "", err
				}
				return "# skill file: " + builtinSkillID + "/" + rel + "\n" + truncate(string(raw), skillBodyCap), nil
			}
			_, body, err := builtinSkillMain()
			if err != nil {
				return "", err
			}
			out := "# skill: " + builtinSkillID + " (built in)\n" + truncate(body, skillBodyCap)
			if files := builtinSkillFiles(); len(files) > 0 {
				if len(files) > 10 {
					files = files[:10]
				}
				out += "\n[supporting files: " + strings.Join(files, ", ") + " — call skill with path to read one]"
			}
			return out, nil
		},
	}
}
