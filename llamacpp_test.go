package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sashabaranov/go-openai"
)

func llamaTestConfig(base string) Config {
	cfg := newTestConfig("https://unused-go.invalid")
	cfg.Model = "llamacpp/marlin"
	cfg.LlamaCPPBaseURL = base
	cfg.MaxContextTokens = 12288
	cfg.MaxTokens = 4096
	return cfg
}

func TestLlamaCPPProviderAndWireID(t *testing.T) {
	if got := modelProvider("llamacpp/marlin"); got != ProviderLlamaCPP {
		t.Fatalf("provider=%q", got)
	}
	if got := modelProvider("LLAMACPP/Marlin"); got != ProviderLlamaCPP {
		t.Fatalf("case-insensitive provider=%q", got)
	}
	if got := wireModelID("llamacpp/marlin"); got != "marlin" {
		t.Fatalf("wire=%q", got)
	}
	// Case and vendor segments survive: the server alias is exact.
	if got := wireModelID("llamacpp/Org/Marlin-4B"); got != "Org/Marlin-4B" {
		t.Fatalf("wire vendor=%q", got)
	}
	if err := validateModelID("llamacpp/marlin"); err != nil {
		t.Fatalf("valid id rejected: %v", err)
	}
	if err := validateModelID("llamacpp/"); err == nil {
		t.Fatal("empty wire id must fail validation")
	}
	if err := validateModelID("llamacpp"); err != nil {
		t.Fatalf("bare llamacpp (no slash) rides Go and must pass: %v", err)
	}
}

func TestLlamaCPPForcedChatAndNoThinking(t *testing.T) {
	// Wire names that would reroute a bare/Go model must not reroute here.
	for _, id := range []string{"llamacpp/qwen3.5-4b", "llamacpp/gpt-oss-20b", "llamacpp/claude-thing"} {
		if got := modelTransport(id); got != "chat" {
			t.Fatalf("transport(%s)=%q, want chat", id, got)
		}
		if !chatCompatible(id) {
			t.Fatalf("transport(%s) must be chat-compatible", id)
		}
	}
	if got := thinkingFamily("llamacpp/qwen3.5-4b"); got != "" {
		t.Fatalf("thinkingFamily=%q, want none", got)
	}
	if lv := AvailableThinkingLevels("llamacpp/marlin"); len(lv) != 0 {
		t.Fatalf("levels=%v, want provider-default only", lv)
	}
	if validThinkingLevel("llamacpp/marlin", "medium") {
		t.Fatal("medium must not validate for llama.cpp")
	}
	if !validThinkingLevel("llamacpp/marlin", "") {
		t.Fatal("provider default must always validate")
	}
	req := openai.ChatCompletionRequest{}
	applyThinkingToRequest(&req, "llamacpp/marlin", "high")
	if req.ReasoningEffort != "" || len(req.ChatTemplateKwargs) != 0 {
		t.Fatalf("thinking leaked onto request: effort=%q kwargs=%v", req.ReasoningEffort, req.ChatTemplateKwargs)
	}
	cfg := llamaTestConfig("http://[IP_ADDRESS]:8080/v1")
	if got := compactionThinking(cfg); got != "" {
		t.Fatalf("compaction thinking=%q, want omitted", got)
	}
	if maybeLearnThinkingLevels("llamacpp/marlin", "reasoning_effort must be one of: low, high") {
		t.Fatal("llama.cpp must not learn thinking levels")
	}
	if _, err := probeThinkingLevels(context.Background(), cfg, "", nil); err == nil {
		t.Fatal("llama.cpp probe must be refused without network")
	}
}

func TestLlamaCPPBudgetsNeverInheritCloudDefaults(t *testing.T) {
	cfg := llamaTestConfig("http://[IP_ADDRESS]:8080/v1")
	if got := contextBudget(cfg); got != 12288 {
		t.Fatalf("explicit budget=%d", got)
	}
	if got := outputTokens(cfg); got != 4096 {
		t.Fatalf("explicit output=%d", got)
	}
	auto := cfg
	auto.MaxContextTokens = 0
	auto.MaxTokens = 0
	if got := modelContextWindow("llamacpp/qwen3.5-4b"); got != 0 {
		t.Fatalf("known window=%d, want 0 (server -c owns it)", got)
	}
	if got := contextBudget(auto); got != 16384 {
		t.Fatalf("auto budget=%d, want the small local fallback, not 300k", got)
	}
	if got := outputTokens(auto); got != 4096 {
		t.Fatalf("auto output=%d", got)
	}
	huge := cfg
	huge.MaxTokens = 65536
	if got := outputTokens(huge); got != 12288 {
		t.Fatalf("oversized output=%d, want capped at context budget", got)
	}
}

func TestLlamaCPPConfigLoadRequiresBaseAndBudgets(t *testing.T) {
	write := func(body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "valen.toml")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ok := "model = \"llamacpp/marlin\"\nllamacpp_base_url = \"http://[IP_ADDRESS]:8080/v1\"\nmax_context_tokens = 12288\nmax_tokens = 4096\n"
	cfg, err := loadConfig(write(ok))
	if err != nil {
		t.Fatalf("valid llamacpp config rejected: %v", err)
	}
	if cfg.LlamaCPPBaseURL != "http://[IP_ADDRESS]:8080/v1" || providerBaseURL(cfg) != "http://[IP_ADDRESS]:8080/v1" {
		t.Fatalf("base url=%q provider=%q", cfg.LlamaCPPBaseURL, providerBaseURL(cfg))
	}
	cases := map[string]string{
		"missing base url":    "model = \"llamacpp/marlin\"\nmax_context_tokens = 12288\nmax_tokens = 4096\n",
		"missing context cap": "model = \"llamacpp/marlin\"\nllamacpp_base_url = \"http://[IP_ADDRESS]:8080/v1\"\nmax_tokens = 4096\n",
		"missing output cap":  "model = \"llamacpp/marlin\"\nllamacpp_base_url = \"http://[IP_ADDRESS]:8080/v1\"\nmax_context_tokens = 12288\n",
		"thinking set":        ok + "thinking = \"high\"\n",
	}
	for name, body := range cases {
		if _, err := loadConfig(write(body)); err == nil {
			t.Fatalf("%s: must fail load", name)
		}
	}
}

func TestLlamaCPPKeyIsOptional(t *testing.T) {
	t.Setenv(llamaCPPKeyEnv, "")
	t.Setenv(openCodeKeyEnv, "")
	cfg := llamaTestConfig("http://[IP_ADDRESS]:8080/v1")
	if got := effectiveAPIKey(cfg, "go-key-that-must-not-leak"); got != "" {
		t.Fatalf("keyless llamacpp key=%q, want empty (no dummy, no Go key)", got)
	}
	if err := missingKeyError(cfg, ""); err != nil {
		t.Fatalf("keyless llamacpp must pass: %v", err)
	}
	t.Setenv(llamaCPPKeyEnv, " env-secret ")
	if got := effectiveLlamaCPPKey(cfg); got != "env-secret" {
		t.Fatalf("env key=%q", got)
	}
	cfg.LlamaCPPKey = " cfg-secret "
	if got := effectiveLlamaCPPKey(cfg); got != "cfg-secret" {
		t.Fatalf("cfg key must win, got %q", got)
	}
	noBase := llamaTestConfig("")
	if err := missingKeyError(noBase, ""); err == nil || !strings.Contains(err.Error(), "llamacpp_base_url") {
		t.Fatalf("missing base err=%v", err)
	}
	if fe := friendlyError(missingKeyError(noBase, "")); !strings.Contains(fe.Title, "llama.cpp base URL") {
		t.Fatalf("friendly title=%q must not blame the OpenCode key", fe.Title)
	}
}

func TestLlamaCPPChatTarget(t *testing.T) {
	t.Setenv(llamaCPPKeyEnv, "")
	cfg := llamaTestConfig("http://[IP_ADDRESS]:8080/v1")
	cfg.SessionID = "ses-local"
	url, headers, sendCfg, client := chatTarget(cfg, "", nil)
	if url != "http://[IP_ADDRESS]:8080/v1/chat/completions" {
		t.Fatalf("url=%q (must not use cfg.BaseURL)", url)
	}
	if sendCfg.SessionID != "" {
		t.Fatalf("session not cleared: %q", sendCfg.SessionID)
	}
	if headers != nil {
		t.Fatalf("keyless headers=%v, want nil (no Authorization)", headers)
	}
	if client != upstreamHTTPClient {
		t.Fatal("llama.cpp must ride the sessionless upstream client")
	}
	if got := chatTransportLabel(cfg); got != "llamacpp" {
		t.Fatalf("label=%q", got)
	}
	cfg.LlamaCPPKey = "secret"
	_, headers, _, _ = chatTarget(cfg, "ignored-go-key", nil)
	if headers["Authorization"] != "Bearer secret" {
		t.Fatalf("headers=%v", headers)
	}
	if providerHTTPClient(cfg, nil) != upstreamHTTPClient {
		t.Fatal("providerHTTPClient must be sessionless for llama.cpp")
	}
}

func TestFetchLlamaCPPModels(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/models" {
			t.Errorf("path=%s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"marlin"},{"id":"Org/Other-Model"},{"id":"  "}]}`)
	}))
	defer srv.Close()

	ids, err := fetchLlamaCPPModels(context.Background(), srv.Client(), srv.URL+"/v1", "")
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "" {
		t.Fatalf("keyless fetch sent auth %q", gotAuth)
	}
	want := []string{"llamacpp/Org/Other-Model", "llamacpp/marlin"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("ids=%v want %v (case/vanilla preserved, sorted)", ids, want)
	}
	if _, err := fetchLlamaCPPModels(context.Background(), srv.Client(), srv.URL+"/v1", "k"); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer k" {
		t.Fatalf("keyed fetch auth=%q", gotAuth)
	}
}

// twoRoundServer answers round 1 with a read tool call and round 2 with a
// final answer, in streamed or unary shape. It records every request body
// and header so tests can assert the second round replays the tool call
// and its result.
func twoRoundServer(t *testing.T, streamed bool) (*httptest.Server, *[]map[string]any, *[]http.Header) {
	t.Helper()
	var bodies []map[string]any
	var heads []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path=%s, want llama.cpp base + /chat/completions", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		h := r.Header.Clone()
		heads = append(heads, h)
		round := len(bodies)
		if streamed {
			w.Header().Set("Content-Type", "text/event-stream")
			if round == 1 {
				_, _ = w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"))
			} else {
				_, _ = w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}]}` + "\n\n"))
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if round == 1 {
			var first []byte
			msg := map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "read", "arguments": "{}"}}}}
			first, _ = json.Marshal(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": "tool_calls"}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}})
			_, _ = w.Write(first)
			return
		}
		_, _ = w.Write(completion(nil, "done"))
	}))
	t.Cleanup(srv.Close)
	return srv, &bodies, &heads
}

func assertTwoRound(t *testing.T, bodies []map[string]any, heads []http.Header, streamed bool) {
	t.Helper()
	if len(bodies) != 2 {
		t.Fatalf("requests=%d, want 2 (tool call then result replay)", len(bodies))
	}
	for i, h := range heads {
		if got := h.Get("x-opencode-session"); got != "" {
			t.Fatalf("request %d sent Go session header %q to llama.cpp", i+1, got)
		}
		if got := h.Get("Authorization"); got != "" {
			t.Fatalf("request %d sent unexpected auth %q (keyless server)", i+1, got)
		}
	}
	first := bodies[0]
	if first["model"] != "marlin" {
		t.Fatalf("wire model=%v, want marlin (prefix stripped)", first["model"])
	}
	if _, ok := first["reasoning_effort"]; ok {
		t.Fatalf("reasoning_effort must be omitted for llama.cpp: %v", first["reasoning_effort"])
	}
	if streamed && first["stream"] != true {
		t.Fatalf("streamed round must send stream=true, got %v", first["stream"])
	}
	msgs, _ := bodies[1]["messages"].([]any)
	var asst, tool map[string]any
	for _, m := range msgs {
		mm := m.(map[string]any)
		switch mm["role"] {
		case "assistant":
			asst = mm
		case "tool":
			tool = mm
		}
	}
	if asst == nil {
		t.Fatal("second round missing assistant tool_call replay")
	}
	calls, _ := asst["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("assistant replay tool_calls=%v", asst["tool_calls"])
	}
	if tool == nil || tool["content"] != "ok" || tool["tool_call_id"] != "c1" {
		t.Fatalf("second round missing tool result: %v", tool)
	}
}

func runLlamaTwoRound(t *testing.T, streamed bool) []map[string]any {
	t.Helper()
	t.Setenv(llamaCPPKeyEnv, "")
	t.Setenv(openCodeKeyEnv, "")
	srv, bodies, heads := twoRoundServer(t, streamed)
	reg := NewRegistry()
	_ = reg.Add(Tool{Name: "read", Fn: func(context.Context, string) (string, error) { return "ok", nil }})
	cfg := llamaTestConfig(srv.URL + "/v1")
	cfg.SessionID = "ses-local"
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}
	msg, _, err := runTurn(context.Background(), cfg, nil, "", srv.Client(), reg, &history, nil)
	if err != nil || msg.Content != "done" {
		t.Fatalf("reply=%+v err=%v", msg, err)
	}
	assertTwoRound(t, *bodies, *heads, streamed)
	return *bodies
}

func TestLlamaCPPToolLoopStreamed(t *testing.T) { runLlamaTwoRound(t, true) }

func TestLlamaCPPToolLoopUnary(t *testing.T) { runLlamaTwoRound(t, false) }

func TestLlamaCPPPickerRetainsRowsWhenGoDown(t *testing.T) {
	cfg := llamaTestConfig("http://[IP_ADDRESS]:8080/v1")
	m := newTestModel(t, cfg)
	m.modelLoadFilter = ""
	_, _ = m.Update(modelsLoadedMsg{ids: []string{"llamacpp/marlin"}, err: errors.New("go down")})
	foundLlama, foundGo := false, false
	for _, c := range m.modelCatalog {
		if c.id == "llamacpp/marlin" {
			foundLlama = true
		}
		if c.id == "glm-5.3-flash" {
			foundGo = true
		}
	}
	if !foundLlama || !foundGo {
		t.Fatalf("picker must keep live llama.cpp rows plus Go fallback, catalog=%v", m.modelCatalog)
	}
	if cmd := m.fetchQuotaCmd(); cmd != nil {
		t.Fatal("llama.cpp must not poll any quota (Go usage included)")
	}
	// Stale cache rows without a base URL are hidden, never sent to Go.
	filtered := visibleCachedModels([]string{"llamacpp/marlin", "glm-5.3-flash"}, Config{})
	if len(filtered) != 1 || filtered[0] != "glm-5.3-flash" {
		t.Fatalf("visibleCachedModels=%v", filtered)
	}
	kept := visibleCachedModels([]string{"llamacpp/marlin"}, cfg)
	if len(kept) != 1 {
		t.Fatalf("visibleCachedModels with base=%v", kept)
	}
}
