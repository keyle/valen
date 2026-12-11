package main

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sashabaranov/go-openai"
)

func sinkTotal(t *testing.T, sink *costSink, want float64) {
	t.Helper()
	got, ok := sink.total()
	if !ok || math.Abs(got-want) > 1e-9 {
		t.Fatalf("sink total=%v ok=%v, want %v", got, ok, want)
	}
}

// TestCostSinkCorrectionReplaces: a corrected cost chunk for the same
// generation replaces the earlier figure, and generations seen without a
// cost stay listed for /generation reconciliation.
func TestCostSinkCorrectionReplaces(t *testing.T) {
	sink := newCostSink()
	sink.deposit("gen-a", 0.001)
	sink.deposit("gen-a", 0.0015)
	sink.deposit("gen-b", 0.002)
	sink.noteID("gen-c")
	sinkTotal(t, sink, 0.0035)
	missing := sink.missingIDs()
	if len(missing) != 1 || missing[0] != "gen-c" {
		t.Fatalf("missing=%v, want [gen-c]", missing)
	}
}

// TestSinkCountsSilentSubagentRounds: the headline leak. Subagent rounds
// run with a nil onEvent, so only the context sink can bill them; the
// turn total must carry main rounds and the subagent's round alike.
func TestSinkCountsSilentSubagentRounds(t *testing.T) {
	toolRound := "data: {\"id\":\"gen-main-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"call-1\",\"type\":\"function\",\"function\":{\"name\":\"task\",\"arguments\":" + jsonQuote(`{"prompt":"subtask marker please"}`) + "}}]},\"finish_reason\":null}]}\n\n" +
		"data: {\"id\":\"gen-main-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
		"data: {\"id\":\"gen-main-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15,\"cost\":0.001}}\n\n" +
		"data: [DONE]\n\n"
	subRound := "data: {\"id\":\"gen-sub\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"sub summary\"},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: {\"id\":\"gen-sub\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15,\"cost\":0.002}}\n\n" +
		"data: [DONE]\n\n"
	finalRound := "data: {\"id\":\"gen-main-2\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: {\"id\":\"gen-main-2\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15,\"cost\":0.0015}}\n\n" +
		"data: [DONE]\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		switch {
		case strings.Contains(string(body), "research subagent"):
			w.Write([]byte(subRound))
		case strings.Contains(string(body), "sub summary"):
			w.Write([]byte(finalRound))
		default:
			w.Write([]byte(toolRound))
		}
	}))
	defer srv.Close()
	oldBase := openRouterBaseURL
	openRouterBaseURL = srv.URL
	defer func() { openRouterBaseURL = oldBase }()

	cfg := orTestConfig(srv.URL)
	registry := NewRegistry()
	_ = registry.Add(TaskTool(func(ctx context.Context, prompt, kind string) (string, error) {
		return runTask(ctx, cfg, nil, "or-key", srv.Client(), prompt, kind)
	}))
	sink := newCostSink()
	ctx := withCostSink(context.Background(), sink)
	history := []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "delegate please"}}
	// Nil onEvent: even the main rounds run silent here, so the sink is
	// the only thing that can bill any of the three generations.
	if _, _, err := runTurn(ctx, cfg, nil, "or-key", srv.Client(), registry, &history, nil); err != nil {
		t.Fatal(err)
	}
	sinkTotal(t, sink, 0.0045)
	if missing := sink.missingIDs(); len(missing) != 0 {
		t.Fatalf("missing=%v, want none", missing)
	}
}

// TestSinkCountsCompactionSummary: summarizeHead also runs silent (nil
// onEvent); its billed cost must land in the sink via the shared ctx.
func TestSinkCountsCompactionSummary(t *testing.T) {
	round := "data: {\"id\":\"gen-sum\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"the summary\"},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: {\"id\":\"gen-sum\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15,\"cost\":0.005}}\n\n" +
		"data: [DONE]\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(round))
	}))
	defer srv.Close()
	oldBase := openRouterBaseURL
	openRouterBaseURL = srv.URL
	defer func() { openRouterBaseURL = oldBase }()

	sink := newCostSink()
	ctx := withCostSink(context.Background(), sink)
	cfg := orTestConfig(srv.URL)
	summary, err := summarizeHead(ctx, cfg, nil, "or-key", srv.Client(), "old head text", "")
	if err != nil || !strings.Contains(summary, "the summary") {
		t.Fatalf("summary=%q err=%v", summary, err)
	}
	sinkTotal(t, sink, 0.005)
}

// TestSinkCountsNonStreamingFallback: providers that reject stream:true
// fall back to a unary round, which used to report no cost at all.
func TestSinkCountsNonStreamingFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"gen-unary","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hi there"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0.0035}}`))
	}))
	defer srv.Close()
	oldBase := openRouterBaseURL
	openRouterBaseURL = srv.URL
	defer func() { openRouterBaseURL = oldBase }()

	sink := newCostSink()
	ctx := withCostSink(context.Background(), sink)
	cfg := orTestConfig(srv.URL)
	msg, _, err := chatRoundOnce(ctx, cfg, "or-key", srv.Client(), openai.ChatCompletionRequest{
		Model:    cfg.Model,
		Messages: []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}},
	})
	if err != nil || msg.Content != "hi there" {
		t.Fatalf("msg=%q err=%v", msg.Content, err)
	}
	sinkTotal(t, sink, 0.0035)
}

// TestSinkReconcilesCancelledGeneration: a round cancelled before its
// usage chunk leaves the generation in missingIDs; the /generation
// endpoint then supplies the exact billed amount after the fact.
func TestSinkReconcilesCancelledGeneration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/generation" {
			if r.URL.Query().Get("id") != "gen-cancel" {
				t.Errorf("generation id=%q", r.URL.Query().Get("id"))
			}
			if r.Header.Get("Authorization") != "Bearer or-key" || r.Header.Get("X-Title") != "valen" || r.Header.Get("User-Agent") != userAgent || r.Header.Get("HTTP-Referer") != "https://github.com/keyle/valen" {
				t.Errorf("generation headers auth=%q title=%q ua=%q referer=%q", r.Header.Get("Authorization"), r.Header.Get("X-Title"), r.Header.Get("User-Agent"), r.Header.Get("HTTP-Referer"))
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":{"id":"gen-cancel","total_cost":0.007}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		w.Write([]byte("data: {\"id\":\"gen-cancel\",\"provider\":\"Infermatic\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":null}]}\n\n"))
		if fl != nil {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	oldBase := openRouterBaseURL
	openRouterBaseURL = srv.URL
	defer func() { openRouterBaseURL = oldBase }()

	sink := newCostSink()
	ctx, cancel := context.WithCancel(withCostSink(context.Background(), sink))
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	cfg := orTestConfig(srv.URL)
	history := []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "hi"}}
	if _, _, err := runChatTurn(ctx, cfg, nil, "or-key", srv.Client(), NewRegistry(), &history, nil); err == nil {
		t.Fatal("cancelled round must return an error")
	}
	if _, ok := sink.total(); ok {
		t.Fatal("cancelled round reported a cost from the stream")
	}
	missing := sink.missingIDs()
	if len(missing) != 1 || missing[0] != "gen-cancel" {
		t.Fatalf("missing=%v, want [gen-cancel]", missing)
	}
	reconcileSinkCosts(srv.Client(), srv.URL, "or-key", sink)
	sinkTotal(t, sink, 0.007)
}
