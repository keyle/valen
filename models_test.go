package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sashabaranov/go-openai"
)

func TestAvailableThinkingLevels(t *testing.T) {
	if got := AvailableThinkingLevels("glm-5.3-flash"); strings.Join(got, ",") != "low,high,max" {
		t.Fatalf("glm levels=%v", got)
	}
	if got := AvailableThinkingLevels("deepseek-v4-pro"); strings.Join(got, ",") != "high,max" {
		t.Fatalf("deepseek levels=%v", got)
	}
	if got := AvailableThinkingLevels("kimi-k3"); strings.Join(got, ",") != "max" {
		t.Fatalf("kimi-k3 levels=%v", got)
	}
	if got := AvailableThinkingLevels("kimi-k2.6"); strings.Join(got, ",") != "none,high" {
		t.Fatalf("kimi toggle levels=%v", got)
	}
	if got := AvailableThinkingLevels("mimo-v2.5"); len(got) != 0 {
		t.Fatalf("mimo has no adjustable thinking, got=%v", got)
	}
	if got := AvailableThinkingLevels("muse-spark-1.3-contributor"); strings.Join(got, ",") != "minimal,low,medium,high,xhigh" {
		t.Fatalf("muse levels=%v", got)
	}
	if got := AvailableThinkingLevels("gpt-5.6-luna"); strings.Join(got, ",") != "none,low,medium,high,xhigh,max" {
		t.Fatalf("gpt levels=%v", got)
	}
	if got := AvailableThinkingLevels("custom-thing"); len(got) == 0 {
		t.Fatal("unknown models should get the standard set")
	}
}

func TestValidThinkingLevel(t *testing.T) {
	if !validThinkingLevel("glm-5.3", "") || !validThinkingLevel("glm-5.3", "HIGH") {
		t.Fatal("empty and case-insensitive levels should validate")
	}
	if validThinkingLevel("glm-5.3", "none") {
		t.Fatal("none is not offered on effort models")
	}
	if !validThinkingLevel("kimi-k3", "max") {
		t.Fatal("max-only kimi-k3 should accept max")
	}
	if validThinkingLevel("kimi-k3", "high") {
		t.Fatal("high is not offered on max-only kimi-k3")
	}
	if validThinkingLevel("kimi-k2.6", "max") {
		t.Fatal("max is not offered on toggle models")
	}
}

func TestApplyThinkingToRequest(t *testing.T) {
	var req openai.ChatCompletionRequest
	applyThinkingToRequest(&req, "glm-5.3", "")
	if req.ReasoningEffort != "" || req.ChatTemplateKwargs != nil {
		t.Fatal("empty thinking must leave the request untouched")
	}
	applyThinkingToRequest(&req, "glm-5.3", "max")
	if req.ReasoningEffort != "max" {
		t.Fatalf("reasoning_effort=%q", req.ReasoningEffort)
	}
	var toggle openai.ChatCompletionRequest
	applyThinkingToRequest(&toggle, "kimi-k2.6", "none")
	if toggle.ChatTemplateKwargs["enable_thinking"] != false {
		t.Fatalf("kwargs=%v", toggle.ChatTemplateKwargs)
	}
	applyThinkingToRequest(&toggle, "kimi-k2.6", "high")
	if toggle.ChatTemplateKwargs["enable_thinking"] != true {
		t.Fatalf("kwargs=%v", toggle.ChatTemplateKwargs)
	}
	var fixed openai.ChatCompletionRequest
	applyThinkingToRequest(&fixed, "mimo-v2.5", "high")
	if fixed.ReasoningEffort != "" || fixed.ChatTemplateKwargs != nil {
		t.Fatalf("fixed no-control models must omit thinking, got %+v", fixed)
	}
}

func TestModelTransport(t *testing.T) {
	cases := map[string]string{
		"glm-5.3-flash": "chat", "kimi-k3": "chat", "hy3": "chat",
		"space-bunny-free": "chat", "mimo-v2.5": "chat",
		"gpt-5.6-luna": "responses", "gpt-6-luna": "responses", "grok-4.7": "responses",
		"grok-4.6":                   "responses",
		"muse-spark-1.3-contributor": "responses", "muse-spark-1.2-contributor": "responses",
		"minimax-m3": "messages", "minimax-m2.7": "messages",
		"qwen3.8-max": "messages", "qwen3.8-flash": "messages",
		"qwen3.7-plus":     "messages",
		"claude-haiku-5-5": "messages", "claude-sonnet-5-5": "messages",
		"openrouter/anthropic/claude-haiku-5.5": "chat",
		"zen/claude-haiku-5-5":                  "messages",
		"zen/gpt-6-luna":                        "responses",
		"zen/grok-4.7":                          "responses",
		"zen/qwen3.6-plus":                      "messages",
		"zen/qwen3.8-max":                       "chat",
		"zen/kimi-k3":                           "chat",
		"zen/big-pickle":                        "chat",
		"zen/gemini-3.8-flash":                  "gemini",
		"openai/gpt-6":                          "responses",
		"openai/o4-mini":                        "responses",
	}
	for id, want := range cases {
		if got := modelTransport(id); got != want {
			t.Fatalf("%s transport=%s want %s", id, got, want)
		}
	}
	if !chatCompatible("glm-5.3") || chatCompatible("gpt-5.6-luna") || chatCompatible("qwen3.8-flash") {
		t.Fatal("chat compatibility mismatch")
	}
}

func TestMatchGoModel(t *testing.T) {
	ids := []string{"glm-5.3", "glm-5.3-flash", "kimi-k3"}
	if got := matchGoModel(ids, "KIMI-K3"); len(got) != 1 || got[0] != "kimi-k3" {
		t.Fatalf("exact=%v", got)
	}
	if got := matchGoModel(ids, "glm"); len(got) != 2 {
		t.Fatalf("substring=%v", got)
	}
	if got := matchGoModel(ids, "nope"); len(got) != 0 {
		t.Fatalf("nomatch=%v", got)
	}
}

func TestLoadConfigThinkingValidation(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, "model = \"glm-5.3\"\nthinking = \"MAX\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Thinking != "max" {
		t.Fatalf("thinking=%q", cfg.Thinking)
	}
	if _, err := loadConfig(writeConfig(t, "model = \"glm-5.3\"\nthinking = \"none\"\n")); err == nil {
		t.Fatal("expected rejection of none on glm")
	}
}

func captureBody(t *testing.T, cfg Config, fn func(map[string]any)) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		fn(body)
		w.Header().Set("Content-Type", "application/json")
		w.Write(completion(nil, "ok"))
	}))
	defer srv.Close()
	cfg.BaseURL = srv.URL
	if err := chat(context.Background(), cfg, newClient(cfg, "key"), "key", nil, NewRegistry(), "hi", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestRunTurnSendsReasoningEffort(t *testing.T) {
	cfg := newTestConfig("https://unused")
	cfg.Model = "glm-5.3"
	cfg.Thinking = "max"
	captureBody(t, cfg, func(body map[string]any) {
		if body["reasoning_effort"] != "max" {
			t.Errorf("reasoning_effort=%v", body["reasoning_effort"])
		}
	})
}

func TestRunTurnOmitsThinkingByDefault(t *testing.T) {
	cfg := newTestConfig("https://unused")
	cfg.Model = "glm-5.3"
	captureBody(t, cfg, func(body map[string]any) {
		if _, ok := body["reasoning_effort"]; ok {
			t.Errorf("reasoning_effort should be omitted, got %v", body["reasoning_effort"])
		}
		if _, ok := body["chat_template_kwargs"]; ok {
			t.Errorf("chat_template_kwargs should be omitted, got %v", body["chat_template_kwargs"])
		}
	})
}

func TestRunTurnSendsEnableThinking(t *testing.T) {
	cfg := newTestConfig("https://unused")
	cfg.Model = "kimi-k2.6"
	cfg.Thinking = "none"
	captureBody(t, cfg, func(body map[string]any) {
		kwargs, ok := body["chat_template_kwargs"].(map[string]any)
		if !ok || kwargs["enable_thinking"] != false {
			t.Errorf("kwargs=%v", body["chat_template_kwargs"])
		}
	})
}

func TestParseThinkingLevelsFromError(t *testing.T) {
	got := parseThinkingLevelsFromError("Upstream request failed: [400] validation failed: effort must be one of: minimal low medium high xhigh max")
	if strings.Join(got, ",") != "minimal,low,medium,high,xhigh,max" {
		t.Fatalf("got=%v", got)
	}
	got = parseThinkingLevelsFromError(`error: pick one of these: "low", "high", "max"`)
	if strings.Join(got, ",") != "low,high,max" {
		t.Fatalf("quoted got=%v", got)
	}
	if got := parseThinkingLevelsFromError("connection refused"); got != nil {
		t.Fatalf("non-validation should be nil, got=%v", got)
	}
	if got := parseThinkingLevelsFromError("effort must be one of: high, max"); strings.Join(got, ",") != "high,max" {
		t.Fatalf("subset got=%v", got)
	}
}

func TestThinkingLevelsCacheRoundTrip(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if _, ok := cachedThinkingLevels("custom-xyz"); ok {
		t.Fatal("empty cache should miss")
	}
	if !maybeLearnThinkingLevels("custom-xyz", "effort must be one of: low medium high") {
		t.Fatal("should learn from 400")
	}
	lv, ok := cachedThinkingLevels("custom-xyz")
	if !ok || strings.Join(lv, ",") != "low,medium,high" {
		t.Fatalf("cached=%v ok=%v", lv, ok)
	}
	if got := AvailableThinkingLevels("custom-xyz"); strings.Join(got, ",") != "low,medium,high" {
		t.Fatalf("available should use cache, got=%v", got)
	}
}

func TestProbeThinkingLevelsUsesCacheAndTable(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	// Known models never hit the network (bad URL would fail if called).
	cfg := newTestConfig("https://unused.invalid")
	cfg.Model = "muse-spark-1.3-contributor"
	lv, err := probeThinkingLevels(context.Background(), cfg, "key", nil)
	if err != nil || strings.Join(lv, ",") != "minimal,low,medium,high,xhigh" {
		t.Fatalf("muse probe=%v err=%v", lv, err)
	}
	// Unknown model with a 400 listing levels learns and caches.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"error":{"message":"effort must be one of: low high max"}}`))
	}))
	defer srv.Close()
	cfg2 := newTestConfig(srv.URL)
	cfg2.Model = "future-thing-9"
	lv, err = probeThinkingLevels(context.Background(), cfg2, "key", srv.Client())
	if err != nil || strings.Join(lv, ",") != "low,high,max" {
		t.Fatalf("probe=%v err=%v", lv, err)
	}
	if cached, ok := cachedThinkingLevels("future-thing-9"); !ok || strings.Join(cached, ",") != "low,high,max" {
		t.Fatalf("not cached: %v %v", cached, ok)
	}
}

func TestMessagesThinkingBudgets(t *testing.T) {
	if got := messagesThinking("none"); got["type"] != "disabled" {
		t.Fatalf("none=%v", got)
	}
	if got := messagesThinking("low"); got["type"] != "enabled" {
		t.Fatalf("low=%v", got)
	}
	if got := messagesThinking("bogus"); got != nil {
		t.Fatalf("unknown should omit, got=%v", got)
	}
}

func TestModelProviderForms(t *testing.T) {
	for id, want := range map[string]string{
		"glm-5.3-flash":                    ProviderGo,
		"muse-spark-1.3-contributor":       ProviderGo,
		"openrouter/moonshotai/kimi-k3":    ProviderOpenRouter,
		"OpenRouter/anthropic/claude-x":    ProviderOpenRouter,
		"  openrouter/z-ai/glm-5.3-flash ": ProviderOpenRouter,
		"openai/gpt-6":                     ProviderOpenAI,
		"  OpenAI/o4-mini ":                ProviderOpenAI,
	} {
		if got := modelProvider(id); got != want {
			t.Fatalf("%q provider=%s want %s", id, got, want)
		}
	}
	if got := wireModelID("openrouter/moonshotai/kimi-k3"); got != "moonshotai/kimi-k3" {
		t.Fatalf("wire=%q", got)
	}
	if got := wireModelID("glm-5.3-flash"); got != "glm-5.3-flash" {
		t.Fatalf("go wire must pass through: %q", got)
	}
	if got := wireModelID("openai/gpt-6"); got != "gpt-6" {
		t.Fatalf("openai wire=%q", got)
	}
	if got := displayModelID("glm-5.3-flash"); got != "go/glm-5.3-flash" {
		t.Fatalf("go display must prefix: %q", got)
	}
	if got := displayModelID("openrouter/moonshotai/kimi-k3"); got != "openrouter/moonshotai/kimi-k3" {
		t.Fatalf("openrouter display must stay: %q", got)
	}
	for id, want := range map[string]string{
		"openrouter/moonshotai/kimi-k3": "kimi-k3",
		"openrouter/z-ai/glm-5.3":       "glm-5.3",
		"glm-5.3-flash":                 "glm-5.3-flash",
		"openai/gpt-6":                  "gpt-6",
	} {
		if got := modelBaseID(id); got != want {
			t.Fatalf("%q base=%q want %q", id, got, want)
		}
	}
}

func TestAvailableThinkingLevelsOpenRouter(t *testing.T) {
	// Known families resolve through the vendor segment …
	if got := AvailableThinkingLevels("openrouter/moonshotai/kimi-k3"); strings.Join(got, ",") != "max" {
		t.Fatalf("kimi-k3 levels=%v", got)
	}
	if got := AvailableThinkingLevels("openrouter/moonshotai/kimi-k2.6"); strings.Join(got, ",") != "none,high" {
		t.Fatalf("kimi-k2.6 levels=%v", got)
	}
	// … unknown vendors fall back to the standard vocabulary until a 400
	// teaches the valid list.
	if got := AvailableThinkingLevels("openrouter/anthropic/claude-opus-5.5"); len(got) == 0 {
		t.Fatal("unknown openrouter models should get the standard set")
	}
	if got := modelTransport("openrouter/anthropic/claude-opus-5.5"); got != "chat" {
		t.Fatalf("openrouter transport=%s want chat", got)
	}
}

func TestLoadConfigProviderValidation(t *testing.T) {
	if _, err := loadConfig(writeConfig(t, "model = \"openrouter/moonshotai/kimi-k3\"\nthinking = \"max\"\n")); err != nil {
		t.Fatalf("openrouter model must load: %v", err)
	}
	if _, err := loadConfig(writeConfig(t, "model = \"anthropic/claude-x\"\n")); err == nil {
		t.Fatal("bare vendor/model without the openrouter/ prefix must be rejected")
	}
}

func TestMatchGoModelProviderForms(t *testing.T) {
	ids := []string{"kimi-k3", "openrouter/moonshotai/kimi-k3", "glm-5.3-flash"}
	if got := matchGoModel(ids, "kimi-k3"); len(got) != 1 || got[0] != "kimi-k3" {
		t.Fatalf("bare exact must win: %v", got)
	}
	if got := matchGoModel(ids, "openrouter/moonshotai/kimi-k3"); len(got) != 1 || got[0] != "openrouter/moonshotai/kimi-k3" {
		t.Fatalf("prefixed exact must resolve stored: %v", got)
	}
	// Substring sees display and wire forms: "moonshotai" only matches the
	// OpenRouter row, "go/kimi" only the Go row via its display form.
	if got := matchGoModel(ids, "moonshotai"); len(got) != 1 || got[0] != "openrouter/moonshotai/kimi-k3" {
		t.Fatalf("vendor substring=%v", got)
	}
	if got := matchGoModel(ids, "go/kimi"); len(got) != 1 || got[0] != "kimi-k3" {
		t.Fatalf("display substring=%v", got)
	}
}

func TestFetchOpenRouterModels(t *testing.T) {
	var gotAuth, gotTitle, gotUA, gotReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		gotAuth, gotTitle, gotUA, gotReferer = r.Header.Get("Authorization"), r.Header.Get("X-Title"), r.Header.Get("User-Agent"), r.Header.Get("HTTP-Referer")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[
			{"id":"moonshotai/kimi-k3"},
			{"id":"b-model"},
			{"id":"a-model"},
			{"id":"x/y:batch"},
			{"id":"~alias"},
			{"id":""},
			{"id":"keep/free"}
		]}`)
	}))
	defer srv.Close()
	ids, err := fetchOpenRouterModels(context.Background(), srv.Client(), srv.URL, "or-key")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids, ",") != "openrouter/a-model,openrouter/b-model,openrouter/keep/free,openrouter/moonshotai/kimi-k3" {
		t.Fatalf("ids=%v", ids)
	}
	if gotAuth != "Bearer or-key" || gotTitle != "valen" || gotUA != userAgent || gotReferer != "https://github.com/keyle/valen" {
		t.Fatalf("headers auth=%q title=%q ua=%q referer=%q", gotAuth, gotTitle, gotUA, gotReferer)
	}
	if len(prefixedOpenRouterFallback()) == 0 {
		t.Fatal("fallback list must not be empty")
	}
	for _, id := range prefixedOpenRouterFallback() {
		if modelProvider(id) != ProviderOpenRouter {
			t.Fatalf("fallback %q must be stored prefixed", id)
		}
	}
}

// TestOpenRouterAuthFailureBlamesRightKey: a 401 on OpenRouter traffic must
// name the OpenRouter key (and the transport in details), never the Go
// opencode_key. Regression: the turn path once labeled everything "chat".
func TestOpenRouterAuthFailureBlamesRightKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"message":"No auth credentials found","code":401}}`))
	}))
	defer srv.Close()

	oldBase := openRouterBaseURL
	openRouterBaseURL = srv.URL
	defer func() { openRouterBaseURL = oldBase }()

	cfg := newTestConfig(srv.URL)
	cfg.Model = "openrouter/moonshotai/kimi-k3"
	cfg.OpenRouterKey = "bad-key"
	err := chat(context.Background(), cfg, newClient(cfg, "go-key"), "go-key", srv.Client(), NewRegistry(), "hi", io.Discard, io.Discard)
	if err == nil {
		t.Fatal("expected 401")
	}
	fe := friendlyError(err)
	if !strings.Contains(fe.Title, "openrouter_key") {
		t.Fatalf("title blames wrong key: %q", fe.Title)
	}
	if strings.Contains(fe.Title, "opencode_key") && !strings.Contains(fe.Title, "openrouter_") {
		t.Fatalf("title still points at the Go env: %q", fe.Title)
	}
	if !strings.Contains(fe.Details, "openrouter") {
		t.Fatalf("details must name the transport: %q", fe.Details)
	}
}

// TestOpenRouterGateSurfacesProviderMessage: when OpenRouter refuses with a
// requirement (attestation, guardrail), the transcript title must carry the
// provider's message — it names the fix — instead of a generic line.
func TestOpenRouterGateSurfacesProviderMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"error":{"message":"This model requires you to complete the following before use: 18+ age confirmation. Confirm at https://openrouter.ai/settings/preferences.","code":403}}`))
	}))
	defer srv.Close()

	oldBase := openRouterBaseURL
	openRouterBaseURL = srv.URL
	defer func() { openRouterBaseURL = oldBase }()

	cfg := newTestConfig(srv.URL)
	cfg.Model = "openrouter/meta/muse-spark-1.3-contributor"
	cfg.OpenRouterKey = "good-key"
	err := chat(context.Background(), cfg, newClient(cfg, "go-key"), "go-key", srv.Client(), NewRegistry(), "hi", io.Discard, io.Discard)
	if err == nil {
		t.Fatal("expected 403")
	}
	fe := friendlyError(err)
	if !strings.Contains(fe.Title, "18+ age confirmation") || !strings.Contains(fe.Title, "openrouter.ai/settings/preferences") {
		t.Fatalf("transcript must show the provider message: %q", fe.Title)
	}
	if strings.Contains(fe.Title, "rejected the key") {
		t.Fatalf("must not blame the key: %q", fe.Title)
	}
}

// TestOpenRouterChatWire pins the OpenRouter request shape: stripped
// vendor/model on the wire, OpenRouter key (not the Go key), no Go session
// header, app attribution headers, and the configured effort as
// reasoning_effort.
func TestOpenRouterChatWire(t *testing.T) {
	var gotBody map[string]any
	var gotAuth, gotSession, gotTitle, gotReferer, gotUA string
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/generation" {
			// Post-turn cost reconciliation for generations that never
			// streamed a cost; answer it without touching the wire
			// assertions below.
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":{"total_cost":0}}`))
			return
		}
		gotPath = r.URL.Path
		gotAuth, gotSession, gotTitle, gotReferer, gotUA = r.Header.Get("Authorization"), r.Header.Get("x-opencode-session"), r.Header.Get("X-Title"), r.Header.Get("HTTP-Referer"), r.Header.Get("User-Agent")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(completion(nil, "ok"))
	}))
	defer srv.Close()

	oldBase := openRouterBaseURL
	openRouterBaseURL = srv.URL
	defer func() { openRouterBaseURL = oldBase }()

	cfg := newTestConfig(srv.URL)
	cfg.Model = "openrouter/moonshotai/kimi-k3"
	cfg.Thinking = "max"
	cfg.OpenRouterKey = "or-key"
	if err := chat(context.Background(), cfg, newClient(cfg, "go-key"), "go-key", srv.Client(), NewRegistry(), "hi", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/chat/completions" {
		t.Fatalf("path=%s", gotPath)
	}
	if gotBody["model"] != "moonshotai/kimi-k3" {
		t.Fatalf("wire model=%v", gotBody["model"])
	}
	if gotBody["reasoning_effort"] != "max" {
		t.Fatalf("reasoning_effort=%v", gotBody["reasoning_effort"])
	}
	if gotAuth != "Bearer or-key" {
		t.Fatalf("auth=%q (Go key must never ride OpenRouter traffic)", gotAuth)
	}
	if gotSession != "" {
		t.Fatalf("session=%q (Go routing header must not leak to OpenRouter)", gotSession)
	}
	if gotTitle != "valen" {
		t.Fatalf("title=%q", gotTitle)
	}
	if gotReferer != "https://github.com/keyle/valen" {
		t.Fatalf("referer=%q", gotReferer)
	}
	if gotUA != userAgent {
		t.Fatalf("ua=%q", gotUA)
	}
}

func TestModelContextWindowFamilies(t *testing.T) {
	cases := map[string]int{
		"google/gemini-3.8-flash":                1000000,
		"openrouter/anthropic/claude-sonnet-5.5": 500000,
		"gpt-6-luna":                             400000,
		"grok-4.7":                               256000,
		"qwen3.8-max":                            256000,
		"kimi-k3":                                256000,
		"openrouter/moonshotai/kimi-k3":          256000,
		"glm-5.3-flash":                          200000,
		"minimax-m3":                             200000,
		"deepseek-v4-pro":                        128000,
		"muse-spark-1.3-contributor":             0,
		"space-bunny-free":                       0,
		"custom-thing":                           0,
	}
	for id, want := range cases {
		if got := modelContextWindow(id); got != want {
			t.Errorf("window(%q)=%d, want %d", id, got, want)
		}
	}
}

func TestContextBudgetExplicitWins(t *testing.T) {
	auto := Config{Model: "kimi-k3"}
	if got := contextBudget(auto); got != 256000 {
		t.Fatalf("auto budget for kimi-k3=%d, want 256000", got)
	}
	unknown := Config{Model: "custom-thing"}
	if got := contextBudget(unknown); got != defaultMaxContextTokens {
		t.Fatalf("unknown model budget=%d, want default %d", got, defaultMaxContextTokens)
	}
	explicit := Config{Model: "kimi-k3", MaxContextTokens: 12345}
	if got := contextBudget(explicit); got != 12345 {
		t.Fatalf("explicit budget=%d, want 12345", got)
	}
}

func TestIsMaxRoundsStop(t *testing.T) {
	if isMaxRoundsStop(nil) {
		t.Fatal("nil is not a rounds stop")
	}
	if !isMaxRoundsStop(fmt.Errorf("stopped after 300 rounds without a final answer")) {
		t.Fatal("round backstop must match")
	}
	if !isMaxRoundsStop(fmt.Errorf("stopped after 600 rounds across 2 compacted windows without a final answer")) {
		t.Fatal("extended stop must match")
	}
	if isMaxRoundsStop(fmt.Errorf("context too large: est. 1 tokens exceeds budget 2")) {
		t.Fatal("budget error must not match")
	}
}

func TestZenProviderRouting(t *testing.T) {
	if modelProvider("ZEN/claude-haiku-5-5") != ProviderZen || modelProvider("claude-haiku-5-5") != ProviderGo {
		t.Fatal("provider mismatch")
	}
	if got := wireModelID("zen/claude-haiku-5-5"); got != "claude-haiku-5-5" {
		t.Fatalf("wire=%q", got)
	}
	cfg := Config{Model: "zen/claude-haiku-5-5", BaseURL: defaultBaseURL}
	if providerBaseURL(cfg) != zenBaseURL {
		t.Fatalf("zen base=%q", providerBaseURL(cfg))
	}
	cfg.Model = "claude-haiku-5-5"
	if providerBaseURL(cfg) != defaultBaseURL {
		t.Fatalf("go base=%q", providerBaseURL(cfg))
	}
	if err := validateModelID("zen/gpt-6-luna"); err != nil {
		t.Fatal(err)
	}
	if err := validateModelID("foo/bar"); err == nil {
		t.Fatal("unknown prefix must fail")
	}
}

func TestFetchZenModelsDropsGeminiAndPrefixes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"gemini-3.8-flash"},{"id":"claude-haiku-5-5"},{"id":"big-pickle"}]}`)
	}))
	defer srv.Close()
	ids, err := fetchZenModels(context.Background(), srv.Client(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != "zen/big-pickle" || ids[1] != "zen/claude-haiku-5-5" {
		t.Fatalf("ids=%v", ids)
	}
}

func TestOpenAIProviderRouting(t *testing.T) {
	if got := wireModelID("openai/gpt-6"); got != "gpt-6" {
		t.Fatalf("wire=%q", got)
	}
	if got := displayModelID("openai/gpt-6"); got != "openai/gpt-6" {
		t.Fatalf("display=%q", got)
	}
	if got := modelBaseID("openai/gpt-6"); got != "gpt-6" {
		t.Fatalf("base=%q", got)
	}
	cfg := Config{Model: "openai/gpt-6", BaseURL: defaultBaseURL}
	if providerBaseURL(cfg) != openAIBaseURL {
		t.Fatalf("openai base=%q", providerBaseURL(cfg))
	}
	if err := validateModelID("openai/o4-mini"); err != nil {
		t.Fatal(err)
	}
}

func TestFetchOpenAIModelsDropsNonChatAndPrefixes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"gpt-6"},{"id":"o4-mini"},{"id":"text-embedding-3-large"},{"id":"gpt-4o-audio-preview"},{"id":"dall-e-3"},{"id":"whisper-1"}]}`)
	}))
	defer srv.Close()
	ids, err := fetchOpenAIModels(context.Background(), srv.Client(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != "openai/gpt-6" || ids[1] != "openai/o4-mini" {
		t.Fatalf("ids=%v", ids)
	}
}

// TestOpenAITurnUsesResponsesEndpointAndKey: an openai/ model posts to
// {openai}/responses with the bare model ID, the OpenAI key, and no Go
// session header.
func TestOpenAITurnUsesResponsesEndpointAndKey(t *testing.T) {
	var path, auth, model, session string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth, session = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("x-opencode-session")
		var body struct {
			Model string `json:"model"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		model = body.Model
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"r","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
	}))
	defer srv.Close()
	old := openAIBaseURL
	openAIBaseURL = srv.URL
	defer func() { openAIBaseURL = old }()

	cfg := newTestConfig("http://[IP_ADDRESS]:1")
	cfg.Model = "openai/gpt-6"
	cfg.OpenAIKey = "sk-test"
	if err := chat(context.Background(), cfg, newClient(cfg, ""), "", srv.Client(), NewRegistry(), "hi", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if path != "/responses" || model != "gpt-6" || auth != "Bearer sk-test" {
		t.Fatalf("path=%q model=%q auth=%q", path, model, auth)
	}
	if session != "" {
		t.Fatalf("OpenAI must not get the Go session header: %q", session)
	}
}

// TestZenTurnUsesZenEndpointAndWireModel: a zen/ Anthropic model posts to
// {zen}/messages with the bare model ID and the shared OpenCode key.
func TestZenTurnUsesZenEndpointAndWireModel(t *testing.T) {
	var path, auth, model string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		if auth == "" {
			auth = "x-api-key=" + r.Header.Get("x-api-key")
		}
		var body struct {
			Model string `json:"model"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		model = body.Model
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"message":"nope"}}`))
	}))
	defer srv.Close()
	old := zenBaseURL
	zenBaseURL = srv.URL
	defer func() { zenBaseURL = old }()

	cfg := newTestConfig("http://[IP_ADDRESS]:1")
	cfg.Model = "zen/claude-haiku-5-5"
	_ = chat(context.Background(), cfg, newClient(cfg, "k"), "k", srv.Client(), NewRegistry(), "hi", io.Discard, io.Discard)
	if path != "/messages" || model != "claude-haiku-5-5" || !strings.Contains(auth, "k") {
		t.Fatalf("path=%q model=%q auth=%q", path, model, auth)
	}
}

// TestOpenRouterReasoningRoundTrip: OpenRouter streams `reasoning` (not
// `reasoning_content`); it must be captured and echoed back on the next round
// or thinking-mode upstreams 400 ("reasoning_content must be passed back").
func TestOpenRouterReasoningRoundTrip(t *testing.T) {
	var second map[string]any
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"reasoning":"plan"}}]}`+"\n\n")
			io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		} else {
			json.NewDecoder(r.Body).Decode(&second)
			io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\n")
		}
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	oldBase := openRouterBaseURL
	openRouterBaseURL = srv.URL
	defer func() { openRouterBaseURL = oldBase }()

	reg := NewRegistry()
	_ = reg.Add(Tool{Name: "read", Fn: func(context.Context, string) (string, error) { return "ok", nil }})
	cfg := newTestConfig(srv.URL)
	cfg.Model = "openrouter/deepseek/deepseek-v4"
	cfg.OpenRouterKey = "k"
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}
	if _, _, err := runTurn(context.Background(), cfg, nil, "", srv.Client(), reg, &history, nil); err != nil {
		t.Fatal(err)
	}
	msgs, _ := second["messages"].([]any)
	var asst map[string]any
	for _, m := range msgs {
		if mm := m.(map[string]any); mm["role"] == "assistant" {
			asst = mm
		}
	}
	if asst == nil || asst["reasoning_content"] != "plan" || asst["reasoning"] != "plan" {
		t.Fatalf("reasoning not passed back: %v", asst)
	}
}

// TestDeepSeekToolCallReasoningPadded: DeepSeek thinking mode 400s when an
// assistant tool-call message lacks reasoning_content; go-openai omits empty
// strings, so the wire body must carry an explicit "".
func TestDeepSeekToolCallReasoningPadded(t *testing.T) {
	cfg := newTestConfig("http://x")
	cfg.Model, cfg.Thinking = "deepseek-v4.1-flash", "high"
	calls := []openai.ToolCall{{ID: "c1", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "read", Arguments: "{}"}}}
	req := openai.ChatCompletionRequest{Model: "m", Messages: []openai.ChatCompletionMessage{
		{Role: "user", Content: "hi"},
		{Role: "assistant", ToolCalls: calls},
		{Role: "tool", ToolCallID: "c1", Content: "ok"},
		{Role: "assistant", Content: "done"},
	}}
	raw, _ := json.Marshal(chatWireBody(cfg, req, nil))
	var got struct {
		Messages []map[string]any `json:"messages"`
	}
	json.Unmarshal(raw, &got)
	if v, ok := got.Messages[1]["reasoning_content"]; !ok || v != "" {
		t.Fatalf("tool-call message missing reasoning_content: %v", got.Messages[1])
	}
	if _, ok := got.Messages[3]["reasoning_content"]; ok {
		t.Fatalf("plain reply must stay untouched: %v", got.Messages[3])
	}
	cfg.Thinking = "none"
	if _, ok := chatWireBody(cfg, req, nil).(openai.ChatCompletionRequest); !ok {
		t.Fatal("thinking none must leave the request untouched")
	}
	cfg.Model, cfg.Thinking = "glm-5.3-flash", "high"
	if _, ok := chatWireBody(cfg, req, nil).(openai.ChatCompletionRequest); !ok {
		t.Fatal("non-deepseek must be untouched")
	}
}

// TestOpenRouterProviderWireBody: the provider object carries the default
// BaseTen blacklist plus the strict privacy filters, honors an explicit
// ignore/only and privacy overrides, and never rides Go/Zen requests.
func TestOpenRouterProviderWireBody(t *testing.T) {
	req := openai.ChatCompletionRequest{Model: "m", Messages: []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}}
	cfg := newTestConfig("http://x")
	cfg.Model = "openrouter/moonshotai/kimi-k3"
	setORPrivacyRelaxed(false)
	t.Cleanup(func() { setORPrivacyRelaxed(false) })

	read := func() (ignore, only []string, zdr bool, collection string) {
		t.Helper()
		raw, _ := json.Marshal(chatWireBody(cfg, req, nil))
		var got struct {
			Provider struct {
				Ignore         []string `json:"ignore"`
				Only           []string `json:"only"`
				ZDR            bool     `json:"zdr"`
				DataCollection string   `json:"data_collection"`
			} `json:"provider"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got.Provider.Ignore, got.Provider.Only, got.Provider.ZDR, got.Provider.DataCollection
	}

	ignore, only, zdr, collection := read()
	if len(ignore) != 1 || ignore[0] != "baseten" || only != nil {
		t.Fatalf("default provider ignore=%v only=%v", ignore, only)
	}
	if !zdr || collection != "deny" {
		t.Fatalf("default privacy zdr=%v data_collection=%q", zdr, collection)
	}

	cfg.ProviderIgnore = []string{} // explicit [] clears the blacklist
	ignore, only, zdr, collection = read()
	if ignore != nil || only != nil {
		t.Fatalf("explicit empty ignore must clear the blacklist: ignore=%v only=%v", ignore, only)
	}
	if !zdr || collection != "deny" {
		t.Fatalf("privacy filters must still ride the request: zdr=%v data_collection=%q", zdr, collection)
	}

	cfg.ProviderIgnore = []string{"deepinfra"}
	ignore, _, _, _ = read()
	if len(ignore) != 1 || ignore[0] != "deepinfra" {
		t.Fatalf("custom ignore=%v", ignore)
	}

	cfg.ProviderIgnore = nil
	cfg.ProviderOnly = []string{"anthropic"}
	ignore, only, _, _ = read()
	if len(only) != 1 || only[0] != "anthropic" || ignore != nil {
		t.Fatalf("only provider ignore=%v only=%v", ignore, only)
	}

	off, on := false, true
	cfg.ZDR, cfg.DataCollection = &off, &on
	_, _, zdr, collection = read()
	if zdr || collection != "allow" {
		t.Fatalf("explicit privacy overrides zdr=%v data_collection=%q", zdr, collection)
	}

	setORPrivacyRelaxed(true)
	cfg.ZDR, cfg.DataCollection = nil, nil
	_, _, zdr, collection = read()
	if zdr || collection != "allow" {
		t.Fatalf("session relaxation zdr=%v data_collection=%q", zdr, collection)
	}

	cfg.ProviderOnly = nil
	cfg.Model = "glm-5.3"
	if _, ok := chatWireBody(cfg, req, nil).(openai.ChatCompletionRequest); !ok {
		t.Fatal("Go models must not get a provider object")
	}
}

func TestRoutingWireSuffix(t *testing.T) {
	const or = "openrouter/moonshotai/kimi-k3"
	cases := []struct {
		id, routing, want string
	}{
		{or, "floor", "moonshotai/kimi-k3:floor"},
		{or, "nitro", "moonshotai/kimi-k3:nitro"},
		{or, "exacto", "moonshotai/kimi-k3:exacto"},
		{or, "NONE", "moonshotai/kimi-k3"},
		{or, "", "moonshotai/kimi-k3"},
		{"glm-5.3", "floor", "glm-5.3"},
		{"zen/claude-haiku-5-5", "nitro", "claude-haiku-5-5"},
		{"openai/gpt-6", "nitro", "gpt-6"},
		{"  openrouter/anthropic/claude-sonnet-5.5 ", "Floor", "anthropic/claude-sonnet-5.5:floor"},
	}
	for _, c := range cases {
		if got := wireModelID(c.id, c.routing); got != c.want {
			t.Errorf("wireModelID(%q,%q)=%q want %q", c.id, c.routing, got, c.want)
		}
	}
	// No routing argument keeps the bare ID for family/transport lookups.
	if got := wireModelID(or); got != "moonshotai/kimi-k3" {
		t.Fatalf("bare wireModelID=%q", got)
	}
}

func TestRoutingHelpers(t *testing.T) {
	for _, r := range []string{"", "none", "NONE", "floor", "nitro", "exacto", " floor "} {
		if !validRouting(r) {
			t.Errorf("validRouting(%q) should be true", r)
		}
	}
	for _, r := range []string{"cheap", "auto", "exacto2", "0"} {
		if validRouting(r) {
			t.Errorf("validRouting(%q) should be false", r)
		}
	}
	if got := normalizeRouting("NONE"); got != "" {
		t.Errorf("normalizeRouting(NONE)=%q want empty", got)
	}
	if got := routingLabel(""); got != "none" {
		t.Errorf("routingLabel(empty)=%q", got)
	}
	// Cycle wraps none → floor → nitro → exacto → none; unknown lands on floor.
	seq := []string{"", "floor", "nitro", "exacto", ""}
	cur := ""
	for i := 1; i < len(seq); i++ {
		cur = cycleRouting(cur)
		if cur != seq[i] {
			t.Fatalf("cycle step %d = %q want %q", i, cur, seq[i])
		}
	}
	if got := cycleRouting("bogus"); got != "floor" {
		t.Fatalf("cycleRouting(bogus)=%q", got)
	}
	for _, bad := range []string{"none", "high", "cheap"} {
		if isRoutingToken(bad) {
			t.Errorf("isRoutingToken(%q) must be false so it reads as thinking", bad)
		}
	}
	for _, ok := range []string{"floor", "nitro", "exacto"} {
		if !isRoutingToken(ok) {
			t.Errorf("isRoutingToken(%q) must be true", ok)
		}
	}
}
