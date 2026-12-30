package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

func sessionLabel(s *Session) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(s.Title)
}

// fk renders token counts in thousands for the status row: 999 stays raw,
// 275654 becomes 276k.
func fk(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%dk", (n+500)/1000)
}

// parseRoundProgress reads "Round %d/%d" loop-event text for the status row.
func parseRoundProgress(s string) (cur, max int, ok bool) {
	if _, err := fmt.Sscanf(strings.TrimSpace(s), "Round %d/%d", &cur, &max); err != nil || cur <= 0 || max <= 0 {
		return 0, 0, false
	}
	return cur, max, true
}
func (m *tuiModel) historyItems() []historyItem {
	var items []historyItem
	if m.session != nil {
		for i := range m.session.Turns {
			t := m.session.Turns[i]
			items = append(items, historyItem{turnIdx: i, label: truncatePlain(t.Prompt, 64), when: t.At, tokens: t.Usage.Total})
		}
		paths, _ := listSessions()
		for _, p := range paths {
			if p == m.session.Path {
				continue
			}
			info, err := os.Stat(p)
			if err != nil {
				continue
			}
			items = append(items, historyItem{isFile: true, path: p, label: "(saved) " + filepath.Base(p), when: info.ModTime()})
		}
	}
	return items
}
func (m *tuiModel) renderHistoryList() string {
	items := m.historyItems()
	if len(items) == 0 {
		return emptyStyle.Render("No turns yet — your conversation will appear here.")
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(items) {
		m.cursor = len(items) - 1
	}
	var b strings.Builder
	b.WriteString(metaStyle.Render("History — enter opens · esc back") + "\n\n")
	cw := m.contentWidth()
	for i, it := range items {
		line := fmt.Sprintf("%2d  %s  %s", i+1, it.when.Format("15:04:05"), it.label)
		if it.tokens > 0 {
			line += fmt.Sprintf("  (%d tok)", it.tokens)
		}
		line = truncateRunes(line, cw)
		if i == m.cursor {
			b.WriteString(selectedStyle.Width(cw).Render(" "+line) + "\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
	return b.String()
}
func (m *tuiModel) toolItems() []toolItem {
	var items []toolItem
	if m.session == nil {
		return items
	}
	for i := range m.session.Turns {
		for _, tr := range m.session.Turns[i].Tools {
			items = append(items, toolItem{turnIdx: i, record: tr})
		}
	}
	return items
}
func (m *tuiModel) renderToolsList() string {
	items := m.toolItems()
	if len(items) == 0 {
		return emptyStyle.Render("No tool calls yet.")
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(items) {
		m.cursor = len(items) - 1
	}
	var b strings.Builder
	b.WriteString(metaStyle.Render("Tools — enter opens full output · esc back") + "\n\n")
	cw := m.contentWidth()
	for i, it := range items {
		status := "ok"
		if strings.HasPrefix(strings.TrimSpace(it.record.Output), "error:") {
			status = "error"
		}
		line := fmt.Sprintf("%2d  %s  %s  [%s]", i+1, toolDisplayName(it.record.Name, it.record.Backend), truncateRunes(it.record.Args, 48), status)
		line = truncateRunes(line, cw)
		if i == m.cursor {
			b.WriteString(selectedStyle.Width(cw).Render(" "+line) + "\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
	return b.String()
}

// sessionItems returns the visible sessions list, loading it on first use.
// The visible list is the full cache narrowed by sessionFilter (see
// filteredSessionItems): unfiltered it is the cache itself.
func (m *tuiModel) sessionItems() []sessionItem {
	if m.sessionCache == nil {
		m.sessionCache = m.loadSessionItems()
	}
	return m.filteredSessionItems()
}

// filteredSessionItems rebuilds the visible rows from the full cache and
// the current search text. Matching is a case-insensitive substring over
// the title, model and session id, so typing a prompt word, a model name
// or a ses- id all find the conversation. Keeping the cache intact lets
// clearing the query reveal sessions hidden by earlier filtering.
func (m *tuiModel) filteredSessionItems() []sessionItem {
	q := strings.TrimSpace(m.sessionFilter)
	if q == "" {
		return m.sessionCache
	}
	lower := strings.ToLower(q)
	out := make([]sessionItem, 0, len(m.sessionCache))
	for _, it := range m.sessionCache {
		hay := it.title + " " + it.model + " " + it.effort + " " +
			strings.TrimSuffix(filepath.Base(it.path), ".jsonl")
		if strings.Contains(strings.ToLower(hay), lower) {
			out = append(out, it)
		}
	}
	return out
}

// loadSessionItems rescans the project's session folder from the metadata
// sidecars alone: title, model, effort and turn count are kept there so
// opening the sessions view never parses the JSONLs. It runs when the view
// opens and after deletes, never on cursor moves.
func (m *tuiModel) loadSessionItems() []sessionItem {
	paths, _ := listSessions()
	items := []sessionItem{}
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		it := sessionItem{path: p, when: info.ModTime()}
		meta, metaErr := loadSessionMeta(metaPath(p))
		if metaErr == nil {
			it.title, it.model, it.effort = meta.Title, meta.Model, meta.Effort
			it.turns = meta.Turns
		}
		// Legacy JSONLs predate the sidecar (or the turn count in it): scan
		// for the missing fields only, then write them back so later
		// listings read metadata alone.
		if metaErr != nil || it.title == "" || it.turns == 0 {
			if summary, err := scanSessionSummary(p); err == nil && summary.turns > 0 {
				it.turns = summary.turns
				if it.title == "" {
					it.title = sessionTitle(summary.prompt)
				}
				if it.title != "" && (metaErr != nil || meta.Title == "" || meta.Turns == 0) {
					model, effort := it.model, it.effort
					if model == "" {
						model = summary.model
					}
					if effort == "" {
						effort = summary.effort
					}
					_ = saveSessionMeta(metaPath(p), SessionMeta{Title: it.title, Model: model, Effort: effort, Turns: it.turns})
					it.model, it.effort = model, effort
				}
			}
		}
		if it.title == "" {
			it.title = strings.TrimSuffix(filepath.Base(p), ".jsonl")
		}
		items = append(items, it)
	}
	return items
}

// deleteSelectedSession removes the session log at the sessions-view cursor
// and refreshes the list. The live conversation keeps its in-memory turns; a
// later turn recreates the file if the current session was the one deleted.
func (m *tuiModel) deleteSelectedSession() {
	items := m.sessionItems()
	if m.cursor < 0 || m.cursor >= len(items) {
		return
	}
	it := items[m.cursor]
	if err := deleteSessionFiles(it.path); err != nil {
		m.notice = "Could not delete session: " + err.Error()
		m.noticeErr = true
		m.refreshViewport()
		return
	}
	label := it.title
	if label == "" {
		label = strings.TrimSuffix(filepath.Base(it.path), ".jsonl")
	}
	m.notice = "Deleted session " + label + "."
	m.noticeErr = false
	m.sessionCache = m.loadSessionItems()
	// The cursor indexes the filtered list, so clamp against the rows
	// still visible after the delete.
	if n := len(m.sessionItems()); n == 0 {
		m.cursor = 0
	} else if m.cursor >= n {
		m.cursor = n - 1
	}
	m.refreshViewport()
}

// sessionRenameWidth is the textinput's inner width: the same fixed box
// geometry used by the model picker's filter.
func (m *tuiModel) sessionRenameWidth() int {
	boxW := m.contentWidth() - 2
	if boxW < 14 {
		boxW = 14
	}
	tiW := boxW - 3
	if tiW < 12 {
		tiW = 12
	}
	return tiW
}

// startSessionRename opens the inline title editor prefilled with the
// selected session's current title.
func (m *tuiModel) startSessionRename() {
	items := m.sessionItems()
	if m.cursor < 0 || m.cursor >= len(items) {
		return
	}
	// Width must be current before SetValue: the textinput computes its
	// scroll offsets against Width, and a stale narrower value would show a
	// tail scrolled out of the box until the first keystroke.
	m.sessionRename.Width = m.sessionRenameWidth()
	m.renaming = true
	m.sessionSearch.Blur()
	m.sessionRename.SetValue(items[m.cursor].title)
	m.sessionRename.CursorEnd()
	m.sessionRename.Focus()
	m.refreshViewport()
}

// cancelSessionRename drops the draft and closes the editor.
func (m *tuiModel) cancelSessionRename() {
	m.renaming = false
	m.sessionRename.Blur()
	if m.mode == viewSessions {
		m.sessionSearch.Focus()
	}
	m.refreshViewport()
}

// commitSessionRename writes the draft title to the selected session's meta
// sidecar and refreshes the list. A blank draft keeps the current title.
func (m *tuiModel) commitSessionRename() {
	items := m.sessionItems()
	if m.cursor < 0 || m.cursor >= len(items) {
		m.cancelSessionRename()
		return
	}
	it := items[m.cursor]
	title := strings.TrimSpace(m.sessionRename.Value())
	if title == "" {
		title = it.title
	}
	meta, _ := loadSessionMeta(metaPath(it.path))
	meta.Title = title
	if meta.Model == "" {
		meta.Model = it.model
	}
	if meta.Effort == "" {
		meta.Effort = it.effort
	}
	if err := saveSessionMeta(metaPath(it.path), meta); err != nil {
		m.notice = "Could not rename session: " + err.Error()
		m.noticeErr = true
		m.cancelSessionRename()
		return
	}
	if m.session != nil && m.session.Path == it.path {
		m.session.Title = title
	}
	m.notice = "Renamed session to " + title + "."
	m.noticeErr = false
	m.sessionCache = m.loadSessionItems()
	// Keep the cursor on the renamed session when it still matches the
	// filter (its new title may no longer contain the query).
	for i, s := range m.sessionItems() {
		if s.path == it.path {
			m.cursor = i
			break
		}
	}
	if n := len(m.sessionItems()); n == 0 {
		m.cursor = 0
	} else if m.cursor >= n {
		m.cursor = n - 1
	}
	m.cancelSessionRename()
}

// resumeSessionPath loads path into the current TUI state: turns become the
// transcript and history is rebuilt so the resumed conversation continues.
func (m *tuiModel) resumeSessionPath(path string) {
	if m.busy {
		m.notice = "Working... press esc twice to cancel before resuming."
		m.noticeErr = false
		return
	}
	turns, err := loadSession(path)
	if err != nil {
		m.notice = "Could not load session: " + err.Error()
		m.noticeErr = true
		return
	}
	m.session = &Session{Path: path, ID: strings.TrimSuffix(filepath.Base(path), ".jsonl"), Turns: turns}
	m.cfg.SessionID = m.session.ID
	m.httpClient = newHTTPClient(m.cfg)
	m.apiKey = effectiveOpenCodeKey(m.cfg, m.apiKey)
	m.cfg.OpenRouterKey = effectiveOpenRouterKey(m.cfg)
	m.cfg.OpenAIKey = effectiveOpenAIKey(m.cfg)
	m.cfg.LlamaCPPKey = effectiveLlamaCPPKey(m.cfg)
	m.client = newClient(m.cfg, m.apiKey)
	for _, t := range turns {
		m.session.TotalUsage.Prompt += t.Usage.Prompt
		m.session.TotalUsage.Completion += t.Usage.Completion
		m.session.TotalUsage.Total += t.Usage.Total
	}
	m.history = historyFromTurns(m.cfg, turns)
	restoreTodosFromTurns(turns)
	if meta, err := loadSessionMeta(metaPath(path)); err == nil {
		m.session.Title, m.session.Model, m.session.Effort = meta.Title, meta.Model, meta.Effort
	}
	m.pendingPrompt, m.pendingText, m.pendingThinking, m.toolStatus = "", "", "", ""
	// Restore the footer's OpenRouter metadata from the log so a resumed
	// session looks like the turn had just finished: the last turn's provider
	// and throughput, the cumulative billed cost, and the model's rates.
	m.orMeta = nil
	m.orSpent, m.orSpentSet = 0, false
	m.pendingCost, m.pendingCostSet = 0, false
	for _, t := range turns {
		if t.Cost != 0 {
			m.orSpent += t.Cost
			m.orSpentSet = true
		}
		if (t.InPrice != 0 || t.OutPrice != 0) && t.Model != "" {
			if m.orPricing == nil {
				m.orPricing = map[string]orPricing{}
			}
			m.orPricing[t.Model] = orPricing{prompt: t.InPrice, completion: t.OutPrice}
		}
	}
	if n := len(turns); n > 0 {
		m.orMeta = turns[n-1].ORMeta
	}
	m.pendingTools = nil
	m.pendingSteers = nil
	m.cancel = nil
	m.queued, m.queueParked = nil, false
	m.chatCache, m.chatCacheTurns = nil, 0
	m.notice = "Resumed " + m.session.ID + " (" + itoa(len(turns)) + " turns)."
	m.noticeErr = false
	m.show(viewChat)
}
func itoa(n int) string { return fmt.Sprintf("%d", n) }

// errEntry is one row of the errors view: a turn error or a retried failure.
type errEntry struct {
	at             time.Time
	title, details string
}

// errorEntries merges turn errors and retried provider failures by time.
func (m *tuiModel) errorEntries() []errEntry {
	es := append([]errEntry(nil), m.retryErrs...)
	if m.session != nil {
		for _, t := range m.session.Turns {
			if t.Error != nil {
				es = append(es, errEntry{t.At, t.Error.Title, t.Error.Details})
			}
		}
	}
	sort.SliceStable(es, func(i, j int) bool { return es[i].at.Before(es[j].at) })
	return es
}
func (m *tuiModel) renderErrorsList() string {
	idx := m.errorEntries()
	if len(idx) == 0 {
		return emptyStyle.Render("No errors — friendly messages will land here, never kill the loop.")
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(idx) {
		m.cursor = len(idx) - 1
	}
	var b strings.Builder
	b.WriteString(metaStyle.Render("Errors — enter opens details · esc back") + "\n\n")
	cw := m.contentWidth()
	for i, e := range idx {
		line := truncateRunes(fmt.Sprintf("%2d  %s  %s", i+1, e.at.Format("15:04:05"), singleLine(e.title, 200)), cw)
		if i == m.cursor {
			b.WriteString(selectedStyle.Width(cw).Render(" "+line) + "\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
	return b.String()
}
func (m *tuiModel) renderModelsList() string {
	cw := m.contentWidth()
	// Fixed full-width search box: the outer border is pinned to the content
	// width so typing never resizes it. textinput.View() renders one cell
	// wider once non-empty (the cursor), so the input width leaves one cell
	// of slack for the typed state; lipgloss pads the rest.
	boxW := cw - 2
	if boxW < 14 {
		boxW = 14
	}
	tiW := boxW - 3
	if tiW < 12 {
		tiW = 12
	}
	m.modelSearch.Width = tiW
	searchBox := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(mkBorder).Padding(0, 1).Width(boxW).Render(m.modelSearch.View())

	var b strings.Builder
	b.WriteString(searchBox + "\n\n")
	b.WriteString(metaStyle.Render("Models — ↑/↓ select · enter switches · ctrl+f favourites · type to filter · esc back") + "\n\n")
	if len(m.modelChoices) == 0 {
		query := strings.TrimSpace(m.modelFilter)
		if query == "" {
			b.WriteString(emptyStyle.Render("No models to show."))
		} else {
			b.WriteString(emptyStyle.Render(fmt.Sprintf("No models match %q.", query)))
		}
		return b.String()
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.modelChoices) {
		m.cursor = len(m.modelChoices) - 1
	}
	for i, c := range m.modelChoices {
		star := " "
		starCell := " "
		if m.isFavourite(c.id) {
			star = "★"
			starCell = favStyle.Render("★")
		}
		line := displayModelID(c.id)
		if c.current {
			line += "  ● current"
		}
		if c.transport != "chat" {
			line += fmt.Sprintf("  [/%s]", c.transport)
		}
		line = truncateRunes(line, cw-6)
		if i == m.cursor {
			b.WriteString(selectedStyle.Width(cw).Render(fmt.Sprintf(" %2d %s %s", i+1, star, line)) + "\n")
		} else {
			b.WriteString(fmt.Sprintf("  %2d %s %s\n", i+1, starCell, boldModelName(c.id, line)))
		}
	}
	b.WriteString("\n" + metaStyle.Render("★ favourites stay on top. Transports are marked: /chat, /responses and /messages all converse."))
	return b.String()
}

// boldModelName renders the model name inside a picker row bright and bold,
// leaving the provider prefix and trailing markers (● current, transport) in
// the terminal default. line must already be truncated: truncateRunes counts
// ANSI escapes, so the style is applied after the fact.
func boldModelName(id, line string) string {
	full := displayModelID(id)
	prefix := ""
	if i := strings.LastIndex(full, "/"); i >= 0 {
		prefix = full[:i+1]
	}
	if !strings.HasPrefix(line, prefix) {
		return line
	}
	rest := line[len(prefix):]
	end := strings.Index(rest, "  ")
	if end < 0 {
		end = len(rest)
	}
	if end == 0 {
		return line
	}
	return prefix + modelNameStyle.Render(rest[:end]) + rest[end:]
}
func effortLabel(level string) string {
	if level == "" {
		return "default (provider)"
	}
	return level
}
func (m *tuiModel) renderEffortList() string {
	if len(m.effortLevels) == 0 {
		return emptyStyle.Render("No thinking levels for this model.")
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.effortLevels) {
		m.cursor = len(m.effortLevels) - 1
	}
	var b strings.Builder
	b.WriteString(metaStyle.Render(fmt.Sprintf("Thinking for %s — enter sets · esc back", m.cfg.Model)) + "\n\n")
	cw := m.contentWidth()
	for i, l := range m.effortLevels {
		line := truncateRunes(effortLabel(l), cw-4)
		if l == m.cfg.Thinking {
			line += "  ● current"
		}
		if i == m.cursor {
			b.WriteString(selectedStyle.Width(cw).Render(fmt.Sprintf(" %2d  %s", i+1, line)) + "\n")
		} else {
			b.WriteString(fmt.Sprintf("  %2d  %s\n", i+1, line))
		}
	}
	return b.String()
}
func (m *tuiModel) renderSlotsList() string {
	m.loadSlots()
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(slotKeys) {
		m.cursor = len(slotKeys) - 1
	}
	var b strings.Builder
	b.WriteString(metaStyle.Render("Favourite slots — enter switches · esc back") + "\n\n")
	cw := m.contentWidth()
	for i := 0; i < len(slotKeys); i++ {
		key := string(slotKeys[i])
		line := "alt+" + key
		if s, ok := m.slots[key]; ok {
			line += fmt.Sprintf("  %s · %s%s", displayModelID(s.model), effortLabel(s.thinking), slotRoutingSuffix(s.model, s.routing))
			if s.model == m.cfg.Model && s.thinking == m.cfg.Thinking && effectiveRouting(s.model, s.routing) == effectiveRouting(m.cfg.Model, m.cfg.Routing) {
				line += "  ● current"
			}
		} else {
			line += "  " + metaStyle.Render("empty")
		}
		line = truncateRunes(line, cw)
		if i == m.cursor {
			b.WriteString(selectedStyle.Width(cw).Render(" "+line) + "\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
	b.WriteString("\n" + metaStyle.Render("x to unbind the selected slot") + "\n" +
		metaStyle.Render("alt+1,2,3…0 to select a saved model") + "\n" +
		metaStyle.Render("shift+alt+1,2,3…0 to save the current model to that slot"))
	return b.String()
}

func (m *tuiModel) renderHelp() string {
	return emptyStyle.Width(m.contentWidth()).Render(`Conversation first: your message shows instantly, the reply streams into the same thread.
`) + "\n" + helpBody()
}

// helpKeyStyle paints the shortcut column of the help tables.
var helpKeyStyle = lipgloss.NewStyle().Foreground(mkCyan).Bold(true)

// helpTable renders key → action rows, padding the left column to the widest
// entry so the actions line up.
func helpTable(rows [][2]string) string {
	w := 0
	for _, r := range rows {
		if n := lipgloss.Width(r[0]); n > w {
			w = n
		}
	}
	var b strings.Builder
	for _, r := range rows {
		b.WriteString("  " + helpKeyStyle.Render(r[0]))
		b.WriteString(strings.Repeat(" ", w-lipgloss.Width(r[0])) + "  ")
		b.WriteString(r[1] + "\n")
	}
	return b.String()
}

func helpBody() string {
	var b strings.Builder
	b.WriteString(metaStyle.Render("Keys") + "\n")
	b.WriteString(helpTable([][2]string{
		{"enter", "send the prompt (while working: steer, lands after the current step)"},
		{"ctrl+enter", "queue the message for a later turn (while working)"},
		{"shift+enter · alt+enter · ctrl+j", "insert a newline"},
		{"tab", "switch work/plan mode (cyan box = plan)"},
		{"esc", "cancel the turn or go back"},
		{"↑ ↓", "move in lists"},
		{"↑ (empty chatbox)", "reload the last prompt"},
		{"pgup · pgdn · wheel", "scroll (wheel/pgup pauses autoscroll until you reach the bottom)"},
		{"drag / shift+drag", "select transcript text (copies on release; shift+drag keeps native selection)"},
		{"ctrl+h · ctrl+g", "this help"},
		{"ctrl+r", "history"},
		{"ctrl+l", "sessions"},
		{"ctrl+u", "tools"},
		{"ctrl+x", "errors"},
		{"ctrl+o", "toggle thinking display"},
		{"ctrl+b", "toggle details"},
		{"ctrl+p · ctrl+m", "model picker"},
		{"ctrl+n", "new session"},
		{"ctrl+t", "cycle thinking level"},
		{"ctrl+y", "cycle OpenRouter routing (none→floor→nitro→exacto)"},
		{"ctrl+s", "favourite slots"},
		{"ctrl+q", "quit"},
		{"ctrl+c · ctrl+d", "cancel the turn · quit"},
		{"ctrl+f", "toggle a favourite in the model picker"},
		{"alt+r · alt+x", "sessions view: rename the selected title · delete it (type to filter, like /models)"},
		{"@", "file picker — type to fuzzy-match files and folders, ↑↓ move, enter inserts @path and attaches it, esc closes"},
		{"ctrl+v", "paste a clipboard image as an attachment (or a file path as a chip)"},
		{"alt+1…alt+0", "jump to a favourite slot"},
		{"alt+shift+1…0", "save model+thinking+routing to a slot"},
	}))
	b.WriteString("\n" + metaStyle.Render("Modes") + "\n")
	b.WriteString(helpTable([][2]string{
		{"WORK", "green chatbox — the agent reads, edits, writes and runs commands"},
		{"PLAN (cyan chatbox)", "read-only — replies with a plan; write/edit/shell/MCP blocked, task explore-only"},
	}))
	b.WriteString("  switch with tab or /plan (or start with -plan); scrollback labels each message \"You (PLAN)\" in cyan.\n")

	b.WriteString("\n" + metaStyle.Render("Commands") + "\n")
	b.WriteString(helpTable([][2]string{
		{"/help", "this help (/h, /?)"},
		{"/history", "browse tool and command activity"},
		{"/sessions", "resume a saved session (/resume, /continue)"},
		{"/tools", "full tool output"},
		{"/slots", "favourite slots — enter switches · x unbinds"},
		{"/errors", "error log"},
		{"/models [filter]", "list and switch models (provider-prefixed)"},
		{"/effort [level]", "thinking level for the current model (/thinking)"},
		{"/route", "OpenRouter provider routing; a no-op on Go/Zen"},
		{"/plan", "toggle plan mode (same as tab)"},
		{"/allow-all [on|off]", "auto-approve every access prompt this session"},
		{"/compact", "prune + summarize older history (/summarize)"},
		{"/copy", "copy the last reply to the clipboard"},
		{"/save", "save prompts + replies as markdown (valen-<slug>.md)"},
		{"/new", "start a fresh session"},
		{"/clear", "clear the input"},
		{"/quit", "quit (also :q)"},
	}))
	b.WriteString("  /models picker: ↑↓ select · enter switches · ctrl+f stars a favourite · type filters.\n")
	b.WriteString("  Sessions picker: ↑↓ select · enter resumes · alt+r renames · alt+x deletes · type filters.\n")
	b.WriteString("  /copy also by clicking the underlined \"copy response\" under the reply.\n")
	b.WriteString("  /copy and \"copy response\" copy the reply as markdown source; drag-selecting transcript text copies the rendered text you see. Both are useful.\n")

	b.WriteString("\n" + metaStyle.Render("Notes") + "\n")
	b.WriteString(`  AskUserQuestion: ↑↓/jk move · enter select · space toggles multi-select · type your own · enter confirms.
`)
	b.WriteString(`  /allow-all skips file/folder, network and destructive-command prompts until /allow-all off; deny rules and .env secrets still apply.
`)
	b.WriteString(`  Go plan usage (5h / 7d / 30d) shows in the footer: dim, yellow past 80%, pink at the cap.
`)
	b.WriteString(`  State lives in ~/.config/valen/state.json (models), favourites.yaml (★ at the top of the picker) and slots.yaml.
`)
	b.WriteString(`  Slots need Option/Alt sent as Meta (macOS Terminal: "Use Option as Meta key"; iTerm2: Left Option = Esc+).
`)
	b.WriteString(`  Thinking levels depend on the model (see /effort); ctrl+t cycles low→high and wraps.
`)
	b.WriteString(`  Thinking shows by default (ctrl+o hides); tools render inline, ctrl+u shows full output.
`)
	b.WriteString(`  Chatbox chrome: valen.toml [input] blink=false parks the cursor steady, height=N sets the box lines.
  Theme: valen.toml [tui] theme="monokai" keeps the fixed dark Monokai palette; default "terminal" uses the terminal's own fg + ANSI colours (Ghostty theme drives the hues).
  Selecting text: drag to select (auto-copies on release); dragging past the top/bottom edge auto-scrolls one line per [tui] select_scroll_ms (default 50ms).
  shift+drag keeps the terminal's own selection; ctrl+click opens a link.`)
	return b.String()
}
func (m *tuiModel) renderDetail() string {
	return m.wrapPlain("‹ "+m.detailTitle+" · esc back ›") + "\n\n" + m.wrapPlain(m.detailBody) + "\n"
}
func renderSessionFileText(m *tuiModel, path string) string {
	turns, err := loadSession(path)
	if err != nil {
		return "Could not load: " + err.Error()
	}
	var b strings.Builder
	for i := range turns {
		b.WriteString(m.renderTurnFull(&turns[i]))
		b.WriteString("\n---\n\n")
	}
	return b.String()
}

// padCell fits s into a fixed display-width column, truncating with an
// ellipsis and padding with spaces so later columns line up.
func padCell(s string, w int) string {
	if lipgloss.Width(s) > w {
		s = truncateRunes(s, w-1)
	}
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}

func (m *tuiModel) renderSessionsList() string {
	cw := m.contentWidth()
	items := m.sessionItems()
	var b strings.Builder
	// Fixed full-width search box, same geometry as the model picker's
	// filter: pinned to the content width so typing never resizes it.
	boxW := cw - 2
	if boxW < 14 {
		boxW = 14
	}
	tiW := boxW - 3
	if tiW < 12 {
		tiW = 12
	}
	m.sessionSearch.Width = tiW
	searchBox := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(mkBorder).Padding(0, 1).Width(boxW).Render(m.sessionSearch.View())
	b.WriteString(searchBox + "\n\n")
	if m.renaming {
		// Same fixed-width box as the model picker's filter so typing never
		// resizes it.
		m.sessionRename.Width = m.sessionRenameWidth()
		box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(mkBorder).Padding(0, 1).Width(boxW).Render(m.sessionRename.View())
		b.WriteString(box + "\n\n")
	}
	b.WriteString(metaStyle.Render("Sessions — ↑/↓ select · enter resumes · alt+r renames · alt+x deletes · type to filter · esc back") + "\n\n")
	if len(items) == 0 {
		if q := strings.TrimSpace(m.sessionFilter); q != "" && len(m.sessionCache) > 0 {
			return b.String() + emptyStyle.Render(fmt.Sprintf("No sessions match %q.", q))
		}
		return b.String() + emptyStyle.Render("No saved sessions yet.")
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(items) {
		m.cursor = len(items) - 1
	}
	// Fixed columns: index, datetime, model, turns, current marker and the
	// four two-space gaps. The title takes the remaining view width.
	const (
		modelCol  = 26
		turnsCol  = 5
		markerCol = 10
	)
	titleCol := cw - (2 + 8 + 11 + modelCol + turnsCol + markerCol)
	if titleCol < 8 {
		titleCol = 8
	}
	for i, it := range items {
		tag := it.model
		if i := strings.LastIndex(tag, "/"); i >= 0 {
			tag = tag[i+1:]
		}
		if tag != "" {
			tag = "[" + tag + "]"
		}
		turns := ""
		if it.turns > 0 {
			turns = fmt.Sprintf("(%d)", it.turns)
		}
		line := fmt.Sprintf("%2d  %s  %s  %s  %*s", i+1, it.when.Format("01-02 15:04"),
			padCell(it.title, titleCol), padCell(tag, modelCol), turnsCol, turns)
		cur := ""
		if m.session != nil && it.path == m.session.Path {
			cur = "  ● current"
		}
		line = truncateRunes(line+cur, cw)
		if i == m.cursor {
			b.WriteString(selectedStyle.Width(cw).Render(" "+line) + "\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
	return b.String()
}
