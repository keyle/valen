package main

import (
	"context"
	"strings"
	"testing"

	"github.com/keyle/valen/internal/prompts"
)

func TestSkillLoadsBuiltin(t *testing.T) {
	out, err := SkillTool().Fn(context.Background(), `{"id":"ste80-humanizer"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# skill: ste80-humanizer (built in)", "# STE80 Humanizer", "references/ai-tells.md", "references/ste80-rules.md"} {
		if !strings.Contains(out, want) {
			t.Fatalf("skill body missing %q", want)
		}
	}
	if strings.Contains(out, "name: ste80-humanizer") {
		t.Fatal("frontmatter must be stripped from the skill body")
	}
	if strings.Contains(out, "ste_check.py") {
		t.Fatal("unvendored checker script instructions must be omitted")
	}
}

func TestSkillCatalogAndRegistration(t *testing.T) {
	desc := SkillTool().Description
	if !strings.Contains(desc, "ste80-humanizer:") {
		t.Fatalf("catalog missing ste80-humanizer: %q", desc)
	}
	if strings.Contains(desc, "Also …") {
		t.Fatalf("catalog truncated mid-sentence: %q", desc)
	}
	r := NewRegistry()
	if unknown := r.LoadBuiltins([]string{"skill"}); len(unknown) != 0 || !r.Has("skill") {
		t.Fatalf("skill builtin not loadable: unknown=%v has=%v", unknown, r.Has("skill"))
	}
	has := func(subset []string, name string) bool {
		for _, s := range subset {
			if s == name {
				return true
			}
		}
		return false
	}
	if !has(taskGeneralTools, "skill") {
		t.Fatalf("task general subset missing skill: %v", taskGeneralTools)
	}
	if has(taskExploreTools, "skill") {
		t.Fatalf("task explore subset should omit skill: %v", taskExploreTools)
	}
}

func TestSkillLoadReference(t *testing.T) {
	r := NewRegistry()
	r.LoadBuiltins([]string{"skill"})
	out := r.Run(context.Background(), "skill", `{"id":"STE80-Humanizer","path":"references/ste80-rules.md"}`)
	if !strings.Contains(out, "# STE80 rules in detail") {
		t.Fatalf("reference body missing heading: %.120q", out)
	}
	// ai-tells.md exceeds the 16k default tool output cap; Registry.Run must
	// honor skillBodyCap so §26 at the tail is not truncated away.
	tells := r.Run(context.Background(), "skill", `{"id":"ste80-humanizer","path":"references/ai-tells.md"}`)
	if !strings.Contains(tells, "### §26. Re-explaining what the reader knows") || strings.Contains(tells, "...[truncated") {
		t.Fatalf("ai-tells.md was truncated through Registry.Run (len=%d)", len(tells))
	}
}

func TestSkillRejectsUnknownAndTraversal(t *testing.T) {
	for _, args := range []string{
		`{"id":"nope"}`,
		`{}`,
		`{"id":"ste80-humanizer","path":"../SKILL.md"}`,
		`{"id":"ste80-humanizer","path":"references/nope.md"}`,
		`{"id":"ste80-humanizer","path":"/etc/passwd"}`,
	} {
		if _, err := SkillTool().Fn(context.Background(), args); err == nil {
			t.Fatalf("args %s must fail", args)
		}
	}
}

func TestSystemPromptHasProseRule(t *testing.T) {
	got := prompts.SystemPrompt("glm-5.3-flash", false, "/work")
	for _, want := range []string{"ste80-humanizer", "one idea per sentence", "identifiers stay exact", "writing substantial explanations or plan write-ups", "Do not load it for short coding replies", "research-heavy investigation"} {
		if !strings.Contains(got, want) {
			t.Fatalf("system prompt missing prose rule %q", want)
		}
	}
	noSkill := effectiveSystem(Config{Model: "glm-5.3-flash", noSkill: true})
	if !strings.Contains(noSkill, "one idea per sentence") {
		t.Fatal("noSkill must keep the plain-prose rule")
	}
	if strings.Contains(noSkill, "ste80-humanizer") {
		t.Fatal("noSkill must omit the skill tool hint")
	}
	if got := toolSummary("skill", `{"id":"ste80-humanizer"}`, 80); got != "ste80-humanizer" {
		t.Fatalf("toolSummary(skill) = %q", got)
	}
	if got := toolSummary("skill", `{"id":"ste80-humanizer","path":"references/ai-tells.md"}`, 80); got != "ste80-humanizer/references/ai-tells.md" {
		t.Fatalf("toolSummary(skill+path) = %q", got)
	}
}

func TestParseSkillFrontmatter(t *testing.T) {
	name, desc, body := parseSkillFrontmatter("---\nname: X\ndescription: a: b\nmetadata:\n  version: \"1\"\n---\n\nbody\n")
	if name != "X" || desc != "a: b" || strings.TrimSpace(body) != "body" {
		t.Fatalf("frontmatter parse = %q %q %q", name, desc, body)
	}
	if _, _, body := parseSkillFrontmatter("plain\n"); body != "plain\n" {
		t.Fatalf("missing frontmatter must keep whole body, got %q", body)
	}
}
