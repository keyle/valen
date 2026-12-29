// Package prompts owns the agent guidelines: one embedded file per model
// family (opencode-adapted, valen-tuned), family routing, the <env> header,
// and the plan-mode overlay plus read-only ctx marking.
package prompts

import (
	"context"
	_ "embed"
	"fmt"
	"runtime"
	"strings"
	"time"
)

var (
	//go:embed prompt_meta.txt
	meta string
	//go:embed prompt_default.txt
	def string
	//go:embed prompt_anthropic.txt
	anthropic string
	//go:embed prompt_beast.txt
	beast string
	//go:embed prompt_codex.txt
	codex string
	//go:embed prompt_copilot.txt
	copilot string
	//go:embed prompt_gemini.txt
	gemini string
	//go:embed prompt_gpt.txt
	gpt string
	//go:embed prompt_gpt_astra.txt
	gptAstra string
	//go:embed prompt_kimi.txt
	kimi string
	//go:embed prompt_trinity.txt
	trinity string
	//go:embed prompt_plan.txt
	plan string
	//go:embed prompt_build_switch.txt
	buildSwitch string
)

// ForModel selects the agent guidelines per model family, mirroring
// opencode's system.ts routing: muse→meta, claude→anthropic, old
// reasoning (gpt-4/o1/o3)→beast, gpt-6→astra, gpt/grok→gpt, codex→codex,
// copilot→copilot, gemini→gemini, kimi→kimi, trinity→trinity, else default.
func ForModel(model string) string {
	l := strings.ToLower(strings.TrimSpace(model))
	// Provider and vendor prefixes never decide the family: "openai/gpt-6",
	// "openrouter/openai/gpt-6" and "zen/gpt-6" all route on "gpt-6".
	for _, p := range []string{"openrouter/", "openai/", "zen/"} {
		l = strings.TrimPrefix(l, p)
	}
	switch {
	case strings.Contains(l, "muse"):
		return meta
	case strings.Contains(l, "claude"), strings.Contains(l, "anthropic"):
		return anthropic
	case strings.Contains(l, "trinity"):
		return trinity
	case strings.Contains(l, "codex"):
		return codex
	case strings.Contains(l, "copilot"):
		return copilot
	case strings.Contains(l, "gpt-4"), hasOSeries(l):
		return beast
	case strings.Contains(l, "gpt-6"):
		return gptAstra
	case strings.Contains(l, "gpt"), strings.Contains(l, "grok"), strings.Contains(l, "chatgpt"):
		return gpt
	case strings.Contains(l, "gemini"):
		return gemini
	case strings.Contains(l, "kimi"):
		return kimi
	default:
		return def
	}
}

// hasOSeries matches opencode's o1/o3/o4 routing without catching substrings
// like "mimo" or "protocol": token-boundary match on o-series variants.
func hasOSeries(l string) bool {
	for _, tok := range strings.FieldsFunc(l, func(r rune) bool {
		return r == '-' || r == '_' || r == '/' || r == ' ' || r == ':'
	}) {
		if tok == "o1" || tok == "o3" || tok == "o4" ||
			strings.HasPrefix(tok, "o1-") || strings.HasPrefix(tok, "o3-") || strings.HasPrefix(tok, "o4-") {
			return true
		}
	}
	return strings.HasPrefix(l, "o1") || strings.HasPrefix(l, "o3") || strings.HasPrefix(l, "o4")
}

// FriendlyName mirrors opencode's {{MODEL_NAME}} for the muse family.
func FriendlyName(model string) string {
	if strings.Contains(strings.ToLower(model), "muse-glimmer") {
		return "Muse Glimmer"
	}
	if strings.Contains(strings.ToLower(model), "muse") {
		return "Muse Spark"
	}
	return model
}

// SystemPrompt builds the full system message: a small env header (like
// opencode's environment block) plus the family prompt file, with the plan
// overlay appended in plan mode.
func SystemPrompt(model string, planMode bool, cwd string) string {
	body := ForModel(model)
	body = strings.ReplaceAll(body, "{{MODEL_NAME}}", FriendlyName(model))
	body = strings.ReplaceAll(body, "{{MODEL_ID}}", model)
	if planMode {
		body += "\n\n" + plan
	}
	body += "\n\n" + outsideRule + "\n\n" + proseRule + "\n" + ProseSkillHint
	header := fmt.Sprintf("You are powered by the model named %s. The exact model ID is %s.\n<env>\n  Working directory: %s\n  Platform: %s\n  Today's date: %s\n</env>\n\n",
		FriendlyName(model), model, cwd, runtime.GOOS, time.Now().Format("Mon Jan 02 2006"))
	return header + body
}

// outsideRule covers what code cannot: shell commands that reach outside the
// workdir. File tools are gated in files.go; shell is gated in shellgate.go
// (destructive/network labels plus outside-path folders) with the OS sandbox
// as the boundary.
const outsideRule = `# Boundaries — Folders Outside the Workdir
- Sibling git worktrees of this repo (see ` + "`git worktree list`" + `) are in scope: read, edit, and run commands there freely. Create worktrees and scratch files under /tmp/valen (` + "`git worktree add /tmp/valen/<repo>-<topic> -b <branch>`" + `): file tools and shell can read, write, and create there without asking; other /tmp paths still ask.
- If ` + "`git worktree add`" + ` fails with "Operation not permitted" because the repo tracks a secret the sandbox blocks (e.g. ` + "`.env*`" + `), create it with ` + "`--no-checkout`" + `, exclude that path (` + "`git -C <wt> sparse-checkout set --no-cone '/*' '!/<file>'`" + `), then ` + "`git -C <wt> checkout`" + `.
- Shell is sandboxed by the OS: it may write only inside the workdir, extra ` + "`-dir`" + ` roots, sibling worktrees, /tmp/valen, folders the user approved, the private temp dir and tool caches. $HOME is blocked until approved — explicit use asks once per folder, like git push does. A write elsewhere fails with "Operation not permitted" or "Read-only file system".
- Shell has no network by default. For downloads, git fetch/push or curl, pass network=true on the shell call; the user is asked once per session. A headless caller can grant it for the whole run with ` + "`--network`" + `. Commands such as git push, git reset --hard, git clean, rm -r and sudo also ask once per session; headless callers can pre-approve them with ` + "`--exec`" + `. If denied, stop and name the access needed.
- Prefer targeted ` + "`go test -run ...`" + ` for the code you changed; a full ` + "`go test ./...`" + ` needs network=true because httptest tests bind a loopback port and the sandbox denies the bind even though loopback egress is allowed. Individual ` + "`-run`" + ` tests that start no server work offline. Pass network=true up front instead of retrying.
- .env files cannot be read or written; ask the user for the values you need. Templates (.env.example) stay readable.
- Safe commands (go vet, gofmt, ls inside the workdir) never ask. Do not request access you do not need: stay in the workdir, /tmp/valen and sibling worktrees, and inspect other folders with glob/read rather than shell. To work in another folder, first call glob or read on it (the user is asked once per folder), then shell may read/write there. If denied, do not work around it.
- Never read or modify secrets or dotfiles in the home directory (shell rc files, tokens) without asking. $HOME reads are blocked by the sandbox; an approved folder is re-allowed.`

// proseRule applies STE80-style plain writing by default without pulling the
// 15 KiB skill into ordinary turns. ProseSkillHint points the model at the
// built-in ste80-humanizer skill when the skill tool is registered. Code,
// commands, paths and identifiers stay exact either way.
const proseRule = `# Prose
- Write reader-facing prose plainly: short active sentences, one idea per sentence, common words, no chatbot filler, staged closers, stacked hedges, forced triads, em-dash overuse, or AI buzzwords. Keep every fact, number, name and degree of certainty exact. Code, commands, paths and identifiers stay exact.`

// ProseSkillHint advertises the built-in ste80-humanizer skill. Omitted via
// WithoutSkillHint when the skill tool is disabled (--no-skill, --one-shot-task,
// task(explore)).
const ProseSkillHint = `- The built-in skill ` + "`ste80-humanizer`" + ` (via the ` + "`skill`" + ` tool) is available and preferred when writing substantial explanations or plan write-ups, rewriting or humanizing text, drafting docs, articles or user-facing messages, or writing in STE style. Do not load it for short coding replies or research-heavy investigation.`

// WithoutSkillHint drops ProseSkillHint from a system prompt while keeping the
// plain-prose rule intact.
func WithoutSkillHint(prompt string) string {
	return strings.ReplaceAll(prompt, "\n"+ProseSkillHint, "")
}

// NoQuestionRule is appended to the system prompt when AskUserQuestion is
// unavailable (--no-question, --one-shot-task): nobody can answer, so the
// model keeps working on its best judgment and only stops for a hard blocker,
// naming the access that would unblock it.
const NoQuestionRule = `# No-question mode — continue unless totally blocked
- AskUserQuestion is unavailable in this run: nobody can answer. Do not stop to ask for confirmation, preferences or missing details; choose the most reasonable assumption, continue the task, and state the assumption in your answer.
- If an access check fails, do not retry the same call. Read the ` + "`[sandbox: ...]`" + ` line, name the exact folder, network access or command that is blocked, and finish everything that does not need it.
- Only end the turn without completing the task when no reasonable assumption or alternative path exists. Report the blocker in plain English so the caller can re-run with more access.`

// BuildSwitch is the notice shown when leaving plan mode.
func BuildSwitch() string {
	return strings.TrimSpace(buildSwitch)
}

type planCtxKey struct{}

// WithPlanMode marks ctx read-only so tool Fns can refuse mutations.
func WithPlanMode(ctx context.Context) context.Context {
	return context.WithValue(ctx, planCtxKey{}, true)
}

// IsPlanMode reports whether ctx carries the plan-mode read-only mark.
func IsPlanMode(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(planCtxKey{}).(bool)
	return v
}

// Refusal is the tool output when plan mode blocks a mutation. Returned
// as a Go error so Registry.Run formats it as tool output (not a turn
// failure) — the model sees it and replans instead of the turn dying.
func Refusal(tool string) string {
	return fmt.Sprintf("plan mode is read-only — %s is blocked. Investigate with read/glob/grep/web/task(explore), present the plan as your reply, and let the user exit plan mode to execute.", tool)
}
