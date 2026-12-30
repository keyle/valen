package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/keyle/valen/internal/guard"
)

const (
	defaultBaseURL               = "https://opencode.ai/zen/go/v1"
	openCodeKeyEnv               = "OPENCODE_API_KEY"
	openRouterKeyEnv             = "OPENROUTER_API_KEY"
	openAIKeyEnv                 = "OPENAI_API_KEY"
	llamaCPPKeyEnv               = "LLAMACPP_API_KEY"
	defaultMaxRounds             = 300
	defaultMaxTokens             = 65536
	defaultRequestTimeoutSeconds = 300
	// defaultShellTimeoutSeconds bounds one `shell` command.
	defaultShellTimeoutSeconds = 300
	// defaultSavedSessions bounds saved JSONL sessions per project folder; the
	// oldest are pruned when a new session starts.
	defaultSavedSessions = 250
	// defaultMaxContextTokens is the fail-fast ceiling for models with no
	// known window (see modelContextWindow): stateless transports resend
	// all of history every round, so burn compounds as rounds × history.
	// Explicit max_context_tokens always wins; 0 means per-model auto.
	defaultMaxContextTokens = 300000
)

// defaultProviderIgnore is the OpenRouter provider blacklist applied when
// provider_ignore is absent: BaseTen is skipped by default.
var defaultProviderIgnore = []string{"baseten"}

// normalizeProviderList lowercases, trims and dedupes provider slugs. A nil
// input stays nil so "unset" keeps its default; an explicit [] clears it.
func normalizeProviderList(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// Config mirrors valen.toml. See SPEC.md for the full schema.
type Config struct {
	Model    string `toml:"model"`
	Thinking string `toml:"thinking"`
	// Routing selects OpenRouter's provider affinity/sorting variant (floor/
	// nitro/exacto; empty = none). OpenRouter only: loadConfig clears it for
	// Go/Zen/OpenAI models, and the suffix rides the wire model only, so the
	// stored model never carries it. Affinity is the documented spelling of
	// the same setting; loadConfig folds it into Routing and rejects
	// conflicting values.
	Routing  string `toml:"routing"`
	Affinity string `toml:"affinity"`
	// ProviderIgnore / ProviderOnly are OpenRouter's `provider.ignore` /
	// `provider.only` routing lists (ignored on Go/Zen). ProviderIgnore
	// nil keeps the default ["baseten"]; an explicit empty list clears it.
	// The two are mutually exclusive, so ProviderOnly wins when set.
	ProviderIgnore []string `toml:"provider_ignore"`
	ProviderOnly   []string `toml:"provider_only"`
	// ZDR / DataCollection are OpenRouter's per-request privacy filters
	// (`provider.zdr` / `provider.data_collection`). ZDR nil means true:
	// only zero-retention endpoints are eligible. DataCollection nil means
	// false: providers that may store or train on prompts are denied.
	// OpenRouter only; ignored on Go/Zen/OpenAI.
	ZDR            *bool  `toml:"zdr"`
	DataCollection *bool  `toml:"data_collection"`
	BaseURL        string `toml:"base_url"`
	// OpenCodeKey / OpenRouterKey / OpenAIKey / LlamaCPPKey are the API keys
	// themselves. Empty by default: the OPENCODE_API_KEY / OPENROUTER_API_KEY /
	// OPENAI_API_KEY / LLAMACPP_API_KEY env vars are used instead.
	// persistModelSelection only writes model/thinking lines, and nothing logs
	// these. LlamaCPPKey is optional: a keyless local llama-server needs none.
	OpenCodeKey   string `toml:"opencode_key"`
	OpenRouterKey string `toml:"openrouter_key"`
	OpenAIKey     string `toml:"openai_key"`
	LlamaCPPKey   string `toml:"llamacpp_key"`
	// LlamaCPPBaseURL is the local llama-server's OpenAI-compatible base
	// (e.g. "http://127.0.0.1:9797/v1"), used only by llamacpp/… models so
	// local traffic never replaces the Go base_url.
	LlamaCPPBaseURL       string `toml:"llamacpp_base_url"`
	SessionID             string `toml:"session_id"`
	UserAgent             string `toml:"user_agent"`
	SavedSessions         int    `toml:"saved_sessions"`
	System                string `toml:"system"`
	MaxRounds             int    `toml:"max_rounds"`
	MaxContextTokens      int    `toml:"max_context_tokens"`
	MaxTokens             int    `toml:"max_tokens"`
	RequestTimeoutSeconds int    `toml:"request_timeout_seconds"`
	// ShellTimeoutSeconds bounds each `shell` command; <= 0 means 5m.
	ShellTimeoutSeconds int `toml:"shell_timeout_seconds"`
	// MaxStagnantRounds bounds consecutive identical tool batches, not research.
	MaxStagnantRounds int `toml:"max_stagnant_rounds"`
	// Plan starts the session in plan mode: read-only investigation
	// (write/edit/mutating shell blocked, task explore-only) with the plan
	// overlay appended to the system prompt. The TUI /plan command toggles
	// the same flag at runtime without persisting it.
	Plan        bool             `toml:"plan"`
	Temperature *float32         `toml:"temperature"`
	Tools       []string         `toml:"tools"`
	MCPServers  []MCPServer      `toml:"mcp"`
	Compaction  CompactionConfig `toml:"compaction"`
	TUI         TUIConfig        `toml:"tui"`
	Sandbox     SandboxConfig    `toml:"sandbox"`
	Input       InputConfig      `toml:"input"`
	// Attachments caps what one attached file may carry; every key has a
	// built-in default (see attach.go).
	Attachments AttachmentConfig `toml:"attachments"`
	// ExtraBody is merged into each chat-transport request body, for provider
	// options valen has no field for (e.g. repetition_penalty). Keys valen
	// sets itself are rejected at load time.
	ExtraBody map[string]any `toml:"extra_body"`
	// noSkill is runtime-only (set by --no-skill, --one-shot-task, and
	// task(explore)) so effectiveSystem omits the skill-tool hint and
	// subagents do not register skill.
	noSkill bool
}

// CompactionConfig mirrors the [compaction] table: summary-mode only,
// send-side (disk JSONL stays lossless). Model selects the summarizer:
// empty means the session model; set a cheap flash model to keep large
// sessions cheap for the big model. Thinking selects the summarizer effort
// explicitly (default "medium" when the model accepts it, else the cheapest
// level); the main-turn effort stays in top-level `thinking`. Routing
// (alias Affinity) is the summarizer's OpenRouter provider-sorting variant,
// independent of the session model's top-level affinity.
type CompactionConfig struct {
	Auto       *bool  `toml:"auto"`
	KeepTokens int    `toml:"keep_tokens"`
	Buffer     int    `toml:"buffer"`
	Model      string `toml:"model"`
	Thinking   string `toml:"thinking"`
	Routing    string `toml:"routing"`
	Affinity   string `toml:"affinity"`
}

// TUIConfig mirrors the [tui] table: transcript rendering and the
// attention bell (TUI only). Sound nil means on: ring the terminal bell
// when a question appears or a turn finishes, repeating every
// bell_spacing_seconds for up to bell_limit_seconds until the user
// interacts. MaxLines nil means the 1000-line default; 0 or less disables
// trimming. When the rendered committed transcript exceeds the cap, older
// turns collapse their reasoning (prompts, tool lines and replies stay
// whole) and, if needed, the oldest turns drop from scrollback. History on
// disk stays lossless and the recall views still expand everything.
// Theme selects the colour palette: "terminal" (default, the terminal's
// own default fg + ANSI 16 colours, so a Ghostty/terminal theme file
// drives the hues; bright variants on a dark background, normal on a
// light one) or "monokai" (the historic fixed dark Monokai chrome/markdown).
type TUIConfig struct {
	Theme    string `toml:"theme"`
	MaxLines *int   `toml:"max_lines"`
	Sound    *bool  `toml:"sound"`
	// BellLimitSeconds bounds the unattended repeat window, default 600.
	// BellSpacingSeconds is the gap between repeats, default 20. <= 0 keeps
	// the default.
	BellLimitSeconds   int `toml:"bell_limit_seconds"`
	BellSpacingSeconds int `toml:"bell_spacing_seconds"`
	// SelectScrollMs paces the drag auto-scroll: one viewport line per
	// interval. <= 0 means the 50ms default.
	SelectScrollMs int `toml:"select_scroll_ms"`
}

// tuiTheme is the canonical [tui] theme: empty means the default terminal.
func tuiTheme(cfg Config) string {
	switch strings.ToLower(strings.TrimSpace(cfg.TUI.Theme)) {
	case "monokai":
		return "monokai"
	}
	return "terminal"
}

func validTUITheme(theme string) bool {
	switch strings.ToLower(strings.TrimSpace(theme)) {
	case "", "monokai", "terminal":
		return true
	}
	return false
}

// savedSessions is the saved-session budget per project folder, default 250.
func savedSessions(cfg Config) int {
	if cfg.SavedSessions <= 0 {
		return defaultSavedSessions
	}
	return cfg.SavedSessions
}

// defaultSelectScrollMs paces the transcript selection drag auto-scroll.
const defaultSelectScrollMs = 50

// defaultBellLimitSeconds bounds how long an unattended bell repeats;
// defaultBellSpacingSeconds is the gap between repeats.
const (
	defaultBellLimitSeconds   = 600
	defaultBellSpacingSeconds = 20
)

// tuiSelScrollInterval is the drag auto-scroll tick: the configured
// select_scroll_ms, else 50ms.
func tuiSelScrollInterval(cfg Config) time.Duration {
	ms := cfg.TUI.SelectScrollMs
	if ms <= 0 {
		ms = defaultSelectScrollMs
	}
	return time.Duration(ms) * time.Millisecond
}

// defaultTUIMaxLines bounds the rendered committed transcript so the
// viewport never re-parses an ever-growing scrollback (the TUI slowdown
// after long sessions). Reasoning collapses first; prompts/tools/replies survive.
const defaultTUIMaxLines = 1000

// tuiMaxLines is the transcript line budget: the default when unset, else
// the configured value (0 or less means unlimited).
func tuiMaxLines(cfg Config) int {
	if cfg.TUI.MaxLines == nil {
		return defaultTUIMaxLines
	}
	return *cfg.TUI.MaxLines
}

// tuiSound reports whether the attention bell is on, default on.
func tuiSound(cfg Config) bool {
	return cfg.TUI.Sound == nil || *cfg.TUI.Sound
}

// tuiBellLimit is how long an unattended bell keeps repeating, default 10 min.
func tuiBellLimit(cfg Config) time.Duration {
	s := cfg.TUI.BellLimitSeconds
	if s <= 0 {
		s = defaultBellLimitSeconds
	}
	return time.Duration(s) * time.Second
}

// tuiBellSpacing is the gap between repeat bells, default 20s.
func tuiBellSpacing(cfg Config) time.Duration {
	s := cfg.TUI.BellSpacingSeconds
	if s <= 0 {
		s = defaultBellSpacingSeconds
	}
	return time.Duration(s) * time.Second
}

// InputConfig mirrors the [input] table: chatbox chrome (TUI only).
// Blink nil means on; Height <= 0 means the 3-line default.
type InputConfig struct {
	Blink  *bool `toml:"blink"`
	Height int   `toml:"height"`
}

// defaultInputHeight is the chatbox height in lines.
const defaultInputHeight = 3

// inputHeight is the chatbox height in lines, default 3.
func inputHeight(cfg Config) int {
	if cfg.Input.Height <= 0 {
		return defaultInputHeight
	}
	return cfg.Input.Height
}

// inputBlink reports whether the chatbox block cursor blinks, default on.
func inputBlink(cfg Config) bool {
	return cfg.Input.Blink == nil || *cfg.Input.Blink
}

type MCPServer struct {
	Name string            `toml:"name"`
	Cmd  string            `toml:"cmd"`
	Args []string          `toml:"args"`
	Env  map[string]string `toml:"env"`
}

// routingAlias folds the `affinity` config key onto the canonical `routing`
// field. Both name the same OpenRouter provider-sorting mode; setting both to
// different modes is an error so the effective mode is never ambiguous.
func routingAlias(routing, affinity string) (string, error) {
	r, a := normalizeRouting(routing), normalizeRouting(affinity)
	if r != "" && a != "" && r != a {
		return "", fmt.Errorf("routing %q and affinity %q are aliases; set only one", r, a)
	}
	if r == "" {
		return a, nil
	}
	return r, nil
}

// resolveCompactionAffinity folds the [compaction] affinity alias onto its
// routing field and validates the result, mirroring the top-level pair.
func resolveCompactionAffinity(routing, affinity string) (string, error) {
	r, err := routingAlias(routing, affinity)
	if err != nil {
		return "", err
	}
	r = normalizeRouting(r)
	if !validRouting(r) {
		return "", fmt.Errorf("compaction affinity %q is not valid (try: none, floor, nitro, exacto)", r)
	}
	return r, nil
}

func loadConfig(path string) (Config, error) {
	var cfg Config
	md, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		return cfg, fmt.Errorf("decode %s: %w", path, err)
	}
	if bad := md.Undecoded(); len(bad) > 0 {
		names := make([]string, len(bad))
		for i, k := range bad {
			names[i] = k.String()
		}
		return cfg, fmt.Errorf("decode %s: unknown key(s): %s", path, strings.Join(names, ", "))
	}
	if cfg.Model == "" {
		return cfg, errors.New("model is required")
	}
	if err := validateModelID(cfg.Model); err != nil {
		return cfg, err
	}
	if !validTUITheme(cfg.TUI.Theme) {
		return cfg, fmt.Errorf("tui theme %q is not valid (try: monokai, terminal)", cfg.TUI.Theme)
	}
	cfg.TUI.Theme = tuiTheme(cfg)
	cfg.Thinking = strings.ToLower(strings.TrimSpace(cfg.Thinking))
	cfg.LlamaCPPBaseURL = strings.TrimRight(strings.TrimSpace(cfg.LlamaCPPBaseURL), "/")
	if modelProvider(cfg.Model) == ProviderLlamaCPP {
		// A local llama-server has no cloud defaults to inherit: the base
		// URL and both token budgets must be explicit, or the Go defaults
		// (300k context / 65k output) would silently exceed the server's
		// -c window. Thinking is likewise server-owned: omit it, or use
		// [extra_body] for templates that accept a reasoning field.
		if cfg.LlamaCPPBaseURL == "" {
			return cfg, fmt.Errorf("llamacpp_base_url is not set (required by llamacpp model %q; set it to your llama-server base, e.g. \"http://[IP_ADDRESS]:9797/v1\")", cfg.Model)
		}
		if cfg.Thinking != "" {
			return cfg, fmt.Errorf("thinking %q is not supported for llama.cpp model %q (omit thinking; the server/chat template owns it, or use [extra_body])", cfg.Thinking, cfg.Model)
		}
		if cfg.MaxContextTokens <= 0 {
			return cfg, fmt.Errorf("max_context_tokens is required for llamacpp model %q (set it below your llama-server -c, e.g. 12288 for -c 16384)", cfg.Model)
		}
		if cfg.MaxTokens <= 0 {
			return cfg, fmt.Errorf("max_tokens is required for llamacpp model %q (set an explicit output cap, e.g. 4096)", cfg.Model)
		}
	}
	if !validThinkingLevel(cfg.Model, cfg.Thinking) {
		return cfg, fmt.Errorf("thinking %q is not available for model %q (try: %s)", cfg.Thinking, cfg.Model, strings.Join(AvailableThinkingLevels(cfg.Model), ", "))
	}
	routing, err := routingAlias(cfg.Routing, cfg.Affinity)
	if err != nil {
		return cfg, err
	}
	cfg.Routing, cfg.Affinity = routing, ""
	if !validRouting(cfg.Routing) {
		return cfg, fmt.Errorf("affinity %q is not valid (try: none, floor, nitro, exacto)", cfg.Routing)
	}
	cfg.Routing = effectiveRouting(cfg.Model, cfg.Routing)
	cfg.ProviderIgnore = normalizeProviderList(cfg.ProviderIgnore)
	cfg.ProviderOnly = normalizeProviderList(cfg.ProviderOnly)
	if len(cfg.ProviderIgnore) > 0 && len(cfg.ProviderOnly) > 0 {
		return cfg, errors.New("provider_ignore and provider_only are mutually exclusive")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBaseURL
	}
	if cfg.MaxRounds == 0 {
		cfg.MaxRounds = defaultMaxRounds
	}
	// MaxContextTokens 0 means auto: contextBudget resolves the model's own
	// window (modelContextWindow) or the safe default. Explicit values
	// always win and survive /models switches.
	if cfg.MaxTokens == 0 {
		cfg.MaxTokens = defaultMaxTokens
	}
	if cfg.RequestTimeoutSeconds <= 0 {
		cfg.RequestTimeoutSeconds = defaultRequestTimeoutSeconds
	}
	if cfg.ShellTimeoutSeconds <= 0 {
		cfg.ShellTimeoutSeconds = defaultShellTimeoutSeconds
	}
	if cfg.MaxStagnantRounds <= 0 {
		cfg.MaxStagnantRounds = guard.DefaultMaxStagnantRounds
	}
	cfg.Compaction.Model = strings.TrimSpace(cfg.Compaction.Model)
	cfg.Compaction.Thinking = strings.ToLower(strings.TrimSpace(cfg.Compaction.Thinking))
	routing, err = resolveCompactionAffinity(cfg.Compaction.Routing, cfg.Compaction.Affinity)
	if err != nil {
		return cfg, err
	}
	cfg.Compaction.Routing, cfg.Compaction.Affinity = routing, ""
	if err := validateExplicitCompactionThinking(compactionModel(cfg), cfg.Compaction.Thinking); err != nil {
		return cfg, err
	}
	cfg.Compaction = normalizeCompactionConfig(cfg.Compaction, contextBudget(cfg))
	cfg.Input.Height = inputHeight(cfg)
	cfg.Attachments = normalizeAttachmentConfig(cfg.Attachments)
	if err := cfg.Sandbox.validate(); err != nil {
		return cfg, err
	}
	if err := validateExtraBody(cfg); err != nil {
		return cfg, err
	}
	if cfg.SessionID == "" {
		cfg.SessionID = newSessionID()
	}
	cfg.SavedSessions = savedSessions(cfg)
	for _, s := range cfg.MCPServers {
		if s.Name == "" || s.Cmd == "" {
			return cfg, errors.New("mcp server requires name and cmd")
		}
	}
	return cfg, nil
}

// extraBodyReserved are request fields valen builds itself. extra_body must
// not replace them: the loop, the tool list and the OpenRouter routing object
// depend on them.
var extraBodyReserved = map[string]bool{
	"model": true, "messages": true, "stream": true, "stream_options": true,
	"tools": true, "tool_choice": true, "provider": true,
}

// validateExtraBody rejects extra_body on transports that do not merge it, so
// a setting is never silently ignored, and rejects reserved keys.
func validateExtraBody(cfg Config) error {
	if len(cfg.ExtraBody) == 0 {
		return nil
	}
	if t := modelTransport(cfg.Model); t != "chat" {
		return fmt.Errorf("extra_body is only sent on chat-transport models; %q uses %s", cfg.Model, t)
	}
	for k := range cfg.ExtraBody {
		if extraBodyReserved[k] {
			return fmt.Errorf("extra_body may not set %q: valen sets it", k)
		}
	}
	return nil
}
