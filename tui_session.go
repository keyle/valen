package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/sashabaranov/go-openai"
)

// startFreshSession mints a brand-new blank session: a fresh ses-<nano> ID
// with its own JSONL, reseeded history, and all pending/live state dropped
// so memory and token history release. The old session file stays on disk,
// resumable via /sessions. Blocked while busy so an in-flight turn can't
// commit into (or be orphaned by) the fresh session.
func (m *tuiModel) startFreshSession() {
	if m.busy {
		m.notice = "Working… press esc twice to cancel."
		m.noticeErr = false
		return
	}
	m.cfg.SessionID = newSessionID()
	s, err := newSession(m.cfg)
	if err != nil {
		m.notice = "New session failed: " + err.Error()
		m.noticeErr = true
		return
	}
	m.session = s
	m.history = seedHistory(m.cfg)
	resetTodos()
	// SessionID is stamped per-request by headerTransport, so rebuild the
	// clients around the new ID; otherwise turns would keep attributing
	// to the old session server-side.
	m.httpClient = newHTTPClient(m.cfg)
	m.apiKey = effectiveOpenCodeKey(m.cfg, m.apiKey)
	m.cfg.OpenRouterKey = effectiveOpenRouterKey(m.cfg)
	m.cfg.OpenAIKey = effectiveOpenAIKey(m.cfg)
	m.cfg.LlamaCPPKey = effectiveLlamaCPPKey(m.cfg)
	m.client = newClient(m.cfg, m.apiKey)
	m.pendingPrompt = ""
	m.lastTurnDur = 0
	m.orMeta = nil
	m.orSpent, m.orSpentSet = 0, false
	m.pendingCost, m.pendingCostSet = 0, false
	m.pendingTools = nil
	m.pendingSteers = nil
	m.pendingText = ""
	m.pendingThinking = ""
	m.pendingThinkIdx = 0
	m.toolStatus = ""
	m.cancel = nil
	m.queued, m.queueParked = nil, false
	m.chatCache, m.chatCacheTurns = nil, 0
	m.clearInput()
	m.notice = "New session " + m.session.ID + " — blank."
	m.noticeErr = false
	m.show(viewChat)
}

// compactCmd runs a manual compaction off the UI thread: prune older tool
// output locally, then summarize the head with the cheap [compaction] model.
// Send-side only — the session JSONL keeps every turn.
func (m *tuiModel) compactCmd() tea.Cmd {
	if m.busy {
		m.notice = "Working… press esc twice to cancel."
		m.noticeErr = false
		return nil
	}
	if len(m.history) < 3 {
		m.notice = "Nothing to compact — history already small."
		m.noticeErr = false
		return nil
	}
	base := m.ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(base)
	m.cancel = cancel
	m.busy = true
	m.input.Placeholder = inputPlaceholder(m.cfg.Plan, true)
	m.toolStatus = "Compacting…"
	m.notice = ""
	m.pinBottom()

	cfg := m.cfg
	client := m.client
	apiKey := m.apiKey
	httpClient := m.httpClient
	h := append([]openai.ChatCompletionMessage(nil), m.history...)
	before := estimateTokens(h)
	return func() tea.Msg {
		pruned := pruneOldToolOutputs(h)
		sink := newCostSink()
		ctx = withCostSink(ctx, sink)
		summary, ok, err := compactHistory(ctx, cfg, client, apiKey, httpClient, &h)
		reconcileSinkCosts(httpClient, openRouterBaseURL, effectiveOpenRouterKey(cfg), sink)
		cost, hasCost := sink.total()
		return compactDoneMsg{
			summary: summary, err: err, history: h,
			before: before, after: estimateTokens(h),
			pruned: pruned, compacted: ok, model: compactionModel(cfg), cost: cost, hasCost: hasCost,
		}
	}
}

func slugify(s string) string {
	var b strings.Builder
	sep := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if sep && b.Len() > 0 {
				b.WriteByte('-')
			}
			sep = false
			b.WriteRune(unicode.ToLower(r))
		} else {
			sep = true
		}
	}
	return b.String()
}

// exportTranscript writes prompts (including steers) and replies to
// valen-<slug>.md in the working folder; thinking and tool records stay in
// the JSONL log.
func (m *tuiModel) exportTranscript() (string, bool) {
	if m.session == nil {
		return "No session to save.", true
	}
	if len(m.session.Turns) == 0 {
		return "Nothing to save yet.", true
	}
	var firstPrompt string
	for _, t := range m.session.Turns {
		if strings.TrimSpace(t.Prompt) != "" {
			firstPrompt = sessionTitle(t.Prompt)
			break
		}
	}
	var title, slug string
	for _, cand := range []string{m.session.Title, firstPrompt, m.session.ID} {
		if title == "" {
			title = strings.Join(strings.Fields(cand), " ")
		}
		if slug == "" {
			slug = slugify(cand)
		}
	}
	name := "valen-" + slug + ".md"
	path := filepath.Join(getFileRoot(), name)
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	for _, t := range m.session.Turns {
		if p := strings.TrimSpace(t.Prompt); p != "" {
			head := "You"
			if t.Plan {
				head = "You (PLAN)"
			}
			if !t.At.IsZero() {
				head += " · " + t.At.Format("2006-01-02 15:04")
			}
			fmt.Fprintf(&b, "## %s\n\n%s\n\n", head, p)
		}
		for _, st := range t.Steers {
			if text := strings.TrimSpace(st.Text); text != "" {
				head := "You (steer)"
				if st.Plan {
					head = "You (PLAN, steer)"
				}
				fmt.Fprintf(&b, "### %s\n\n%s\n\n", head, text)
			}
		}
		if r := strings.TrimSpace(t.Reply); r != "" {
			fmt.Fprintf(&b, "## Assistant\n\n%s\n\n", r)
		}
		if t.Error != nil {
			fmt.Fprintf(&b, "> error: %s\n\n", t.Error.Title)
		}
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "Save failed: " + err.Error(), true
	}
	return "Saved " + name, false
}
