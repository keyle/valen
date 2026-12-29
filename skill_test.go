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
}

func TestSkillCatalogAndRegistration(t *testing.T) {
	if !strings.Contains(SkillTool().Description, "ste80-humanizer:") {
		t.Fatalf("catalog missing ste80-humanizer: %q", SkillTool().Description)
	}
	r := NewRegistry()
	if unknown := r.LoadBuiltins([]string{"skill"}); len(unknown) != 0 || !r.Has("skill") {
		t.Fatalf("skill builtin not loadable: unknown=%v has=%v", unknown, r.Has("skill"))
	}
	for _, subset := range [][]string{taskExploreTools, taskGeneralTools} {
		found := false
		for _, name := range subset {
			if name == "skill" {
				found = true
			}
		}
		if !found {
			t.Fatalf("task subset missing skill: %v", subset)
		}
	}
}

func TestSkillLoadReference(t *testing.T) {
	out, err := SkillTool().Fn(context.Background(), `{"id":"STE80-Humanizer","path":"references/ste80-rules.md"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "# STE80 rules in detail") {
		t.Fatalf("reference body missing heading: %.120q", out)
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
	for _, want := range []string{"ste80-humanizer", "one idea per sentence", "identifiers stay exact", "Do not load it for short coding replies"} {
		if !strings.Contains(got, want) {
			t.Fatalf("system prompt missing prose rule %q", want)
		}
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
