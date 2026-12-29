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
	"sync"
)

// Built-in skills ship embedded in the binary, so they work in every
// project with no install. skills/ste80-humanizer is a plain copy of
// Dodaios/ste80-humanizer v4.2.0 (MIT, see its LICENSE there): SKILL.md
// plus references/. There is no update mechanism; re-copy to upgrade.
// The upstream checker script and images are not vendored (and the Checker
// section in SKILL.md is removed): an embedded skill is pure prompt rules
// and should not ask the model to run missing scripts.

//go:embed skills/ste80-humanizer
var builtinSkills embed.FS

const (
	builtinSkillDir = "skills/ste80-humanizer"
	builtinSkillID  = "ste80-humanizer"
	skillBodyCap    = 32768
)

var (
	builtinSkillOnce  sync.Once
	builtinSkillDesc  string
	builtinSkillBody  string
	builtinSkillErr   error
	builtinSkillList  []string
	builtinSkillKnown map[string]bool
)

func loadBuiltinSkill() {
	builtinSkillOnce.Do(func() {
		raw, err := fs.ReadFile(builtinSkills, builtinSkillDir+"/SKILL.md")
		if err != nil {
			builtinSkillErr = err
			return
		}
		_, builtinSkillDesc, builtinSkillBody = parseSkillFrontmatter(string(raw))
		var files []string
		known := map[string]bool{}
		_ = fs.WalkDir(builtinSkills, builtinSkillDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel := strings.TrimPrefix(p, builtinSkillDir+"/")
			if rel == "SKILL.md" || rel == "LICENSE" {
				return nil
			}
			files = append(files, rel)
			known[rel] = true
			return nil
		})
		sort.Strings(files)
		builtinSkillList = files
		builtinSkillKnown = known
	})
}

// parseSkillFrontmatter splits a leading --- block into name/description
// and the body after the closing ---. Malformed or missing frontmatter
// returns the whole text as the body.
func parseSkillFrontmatter(text string) (name, description, body string) {
	first, rest, ok := strings.Cut(text, "\n")
	if !ok || strings.TrimSpace(first) != "---" {
		return "", "", text
	}
	var header []string
	for {
		line, next, hasNL := strings.Cut(rest, "\n")
		if strings.TrimSpace(line) == "---" {
			for _, h := range header {
				if strings.HasPrefix(h, " ") || strings.HasPrefix(h, "\t") {
					continue
				}
				key, value, ok := strings.Cut(h, ":")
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
			if !hasNL {
				return name, description, ""
			}
			return name, description, strings.TrimLeft(next, "\n")
		}
		if !hasNL {
			return "", "", text
		}
		header = append(header, line)
		rest = next
	}
}

// catalogSummary caps a frontmatter description to max runes, preferring a
// clean sentence boundary over cutting mid-sentence when one fits.
func catalogSummary(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	head := string(r[:max])
	if i := strings.LastIndex(head, ". "); i > max/2 {
		return head[:i+1]
	}
	return truncateRunes(string(r), max)
}

func builtinSkillFiles() []string {
	loadBuiltinSkill()
	return builtinSkillList
}

func builtinSkillMain() (description, body string, err error) {
	loadBuiltinSkill()
	return builtinSkillDesc, builtinSkillBody, builtinSkillErr
}

// SkillTool loads a built-in skill's instructions by ID. Read-only, so it
// runs in plan mode and in parallel batches like read.
func SkillTool() Tool {
	description, _, err := builtinSkillMain()
	if err != nil || description == "" {
		description = "Rewrite AI-sounding text in plain, clear sentences (STE80)."
	}
	catalog := "Load a skill's instructions by ID (skip for short coding replies). Available:\n" +
		builtinSkillID + ": " + catalogSummary(description, 120) + "\n" +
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
				loadBuiltinSkill()
				if !builtinSkillKnown[rel] {
					return "", fmt.Errorf("skill: unknown supporting file %q (available: %s)", rel, strings.Join(builtinSkillList, ", "))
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
