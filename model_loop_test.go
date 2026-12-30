package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sashabaranov/go-openai"
)

func TestModelLoopFreshReadsAndNativeReplayOnWire(t *testing.T) {
	t.Setenv(openCodeKeyEnv, "test-key")
	for _, transport := range []string{"chat", "messages", "responses"} {
		for _, mode := range []string{"stream", "unary", "rejected"} {
			t.Run(transport+"/"+mode, func(t *testing.T) {
				calls := make([]openai.ToolCall, 4)
				for i := range calls {
					calls[i] = openaiToolCall(fmt.Sprintf("call-%d", i), "read")
					calls[i].Function.Arguments = fmt.Sprintf(`{"path":"file-%d"}`, i)
				}
				msg := openai.ChatCompletionMessage{Role: "assistant", Content: "checking", ReasoningContent: "native plan", ToolCalls: calls}
				var first, final []byte
				var firstStream, finalStream string
				model, capField, path := "m", "max_tokens", "/chat/completions"
				switch transport {
				case "chat":
					callMaps := make([]map[string]any, len(calls))
					for i, call := range calls {
						callMaps[i] = map[string]any{
							"id": call.ID, "type": "function", "function": call.Function,
							"extra_content": map[string]any{"google": map[string]any{"thought_signature": fmt.Sprintf("sig-%d", i)}},
						}
					}
					firstMsg := map[string]any{
						"role": "assistant", "content": "checking", "reasoning_content": "native plan",
						"reasoning_details": []any{map[string]any{"type": "reasoning.text", "text": "native plan", "signature": "signed-plan", "format": "google-gemini-v1"}},
						"tool_calls":        callMaps,
					}
					first, _ = json.Marshal(map[string]any{"choices": []any{map[string]any{"message": firstMsg, "finish_reason": "tool_calls"}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}})
					final = completion(nil, "done")
					deltaCalls := make([]map[string]any, len(calls))
					for i, call := range calls {
						deltaCalls[i] = map[string]any{"index": i, "id": call.ID, "type": "function", "function": call.Function, "extra_content": map[string]any{"google": map[string]any{"thought_signature": fmt.Sprintf("sig-%d", i)}}}
					}
					chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "checking", "reasoning_content": "native plan", "reasoning_details": []any{map[string]any{"type": "reasoning.text", "text": "native plan", "signature": "signed-plan", "format": "google-gemini-v1"}}, "tool_calls": deltaCalls}, "finish_reason": "tool_calls"}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}})
					firstStream, finalStream = "data: "+string(chunk)+"\n\ndata: [DONE]\n\n", chatTextStream("done")
				case "messages":
					model, path = "minimax-m2.7", "/messages"
					blocks := []messagesBlock{{Type: "thinking", Thinking: "native plan", Signature: "signed-plan"}, {Type: "redacted_thinking", Data: "opaque-plan"}, {Type: "text", Text: "checking"}}
					for _, call := range calls {
						blocks = append(blocks, messagesBlock{Type: "tool_use", ID: call.ID, Name: call.Function.Name, Input: json.RawMessage(call.Function.Arguments)})
					}
					first, _ = json.Marshal(map[string]any{"content": blocks, "stop_reason": "tool_use", "usage": map[string]int{"input_tokens": 10, "output_tokens": 5}})
					final = messagesTextResp("done")
					for i, block := range blocks {
						start, _ := json.Marshal(map[string]any{"type": "content_block_start", "index": i, "content_block": block})
						firstStream += "data: " + string(start) + "\n\n" + fmt.Sprintf("data: {\"type\":\"content_block_stop\",\"index\":%d}\n\n", i)
					}
					firstStream = "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":10}}}\n\n" + firstStream + "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":5}}\n\ndata: {\"type\":\"message_stop\"}\n\n"
					// A provider may ignore the streaming flag on a later round.
					finalStream = string(final)
				case "responses":
					model, capField, path = "gpt-6-luna", "max_output_tokens", "/responses"
					items := []responsesOutputItem{{Type: "reasoning", ID: "rs-1", EncryptedContent: "opaque-plan", Summary: []responsesSummaryPart{{Type: "summary_text", Text: "native plan"}}}, {Type: "message", Role: "assistant", Phase: "commentary", Content: []responsesContent{{Type: "output_text", Text: "checking"}}}}
					for _, call := range calls {
						items = append(items, responsesOutputItem{Type: "function_call", CallID: call.ID, Name: call.Function.Name, Arguments: call.Function.Arguments})
					}
					first, _ = json.Marshal(map[string]any{"status": "completed", "output": items, "usage": map[string]int{"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}})
					final = responsesTextResp("done")
					firstStream = "data: {\"type\":\"response.completed\",\"response\":" + string(first) + "}\n\n"
					finalStream = "data: {\"type\":\"response.completed\",\"response\":" + string(final) + "}\n\n"
				}
				var requests []map[string]any
				accepted := 0
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != path {
						t.Errorf("path=%s, want %s", r.URL.Path, path)
					}
					var req map[string]any
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					requests = append(requests, req)
					if mode == "rejected" && req["stream"] == true {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = w.Write([]byte(`{"error":{"message":"stream not supported"}}`))
						return
					}
					accepted++
					body := final
					if accepted == 1 {
						body = first
					}
					if mode == "stream" {
						w.Header().Set("Content-Type", "text/event-stream")
						body = []byte(finalStream)
						if accepted == 1 {
							body = []byte(firstStream)
						}
					}
					_, _ = w.Write(body)
				}))
				defer srv.Close()
				output := "File large.go (500 lines, showing 1-500):\n" + strings.Repeat("x", maxToolOutput-200) + "\nFRESH_READ_TAIL"
				r := NewRegistry()
				var executed atomic.Int32
				_ = r.Add(Tool{Name: "read", Fn: func(context.Context, string) (string, error) { executed.Add(1); return output, nil }})
				cfg := newTestConfig(srv.URL)
				cfg.Model, cfg.MaxRounds, cfg.MaxStagnantRounds, cfg.MaxTokens = model, 2, 1, 64
				if transport == "responses" {
					cfg.Thinking = "none"
				}
				history := guardTestHistory()
				msg, usage, err := runTurn(context.Background(), cfg, nil, "", srv.Client(), r, &history, nil)
				if err != nil || msg.Content != "done" || executed.Load() != 4 || usage.PromptTokens != 20 || usage.CompletionTokens != 10 {
					t.Fatalf("reply=%+v usage=%+v executed=%d err=%v", msg, usage, executed.Load(), err)
				}
				wantRequests := 2
				if mode == "rejected" {
					wantRequests = 3
				}
				if len(requests) != wantRequests {
					t.Fatalf("requests=%d, want %d", len(requests), wantRequests)
				}
				for _, req := range requests {
					if req[capField] != float64(64) {
						t.Fatalf("configured output cap ignored: %v", req[capField])
					}
					if transport == "responses" && req["reasoning"].(map[string]any)["effort"] != "none" {
						t.Fatalf("GPT none omitted: %v", req["reasoning"])
					}
				}
				wire, _ := json.Marshal(requests[len(requests)-1])
				if strings.Count(string(wire), "FRESH_READ_TAIL") != 4 || strings.Count(string(wire), strings.Repeat("x", maxToolOutput-200)) != 4 {
					t.Fatal("four fresh reads were truncated or pruned on wire")
				}
				if transport == "chat" {
					if history[2].ReasoningContent != "native plan" || strings.Contains(history[2].Content, "<think>") || !strings.Contains(string(wire), `"reasoning_content":"native plan"`) {
						t.Fatalf("chat reasoning was flattened or lost: %+v", history[2])
					}
				} else if !strings.Contains(string(wire), "opaque-plan") || (transport == "messages" && !strings.Contains(string(wire), "signed-plan")) || (transport == "responses" && !strings.Contains(string(wire), `"phase":"commentary"`)) {
					t.Fatalf("native continuation lost: %s", wire)
				}
				if transport == "chat" {
					for _, want := range []string{`"reasoning_details"`, `"signature":"signed-plan"`, `"thought_signature":"sig-0"`, `"thought_signature":"sig-3"`} {
						if !strings.Contains(string(wire), want) {
							t.Fatalf("chat native continuation lost %s: %s", want, wire)
						}
					}
				}
				// A fresh execution closure must not retain native metadata.
				history = append(history, openai.ChatCompletionMessage{Role: "user", Content: "next"})
				if _, _, err := runTurn(context.Background(), cfg, nil, "", srv.Client(), r, &history, nil); err != nil {
					t.Fatal(err)
				}
				wire, _ = json.Marshal(requests[len(requests)-1])
				if transport == "chat" {
					if strings.Contains(string(wire), "reasoning_details") || strings.Contains(string(wire), "thought_signature") {
						t.Fatalf("chat native continuation leaked across turns: %s", wire)
					}
				} else if strings.Contains(string(wire), "opaque-plan") || strings.Contains(string(wire), "signed-plan") {
					t.Fatal("native continuation leaked across turns")
				}
			})
		}
	}
}

func TestChatRoundRejectsInvalidCompletion(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"truncated_stream", `data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}` + "\n\n", "incomplete stream"},
		{"malformed_stream", "data: {bad}\n\n", "decode stream event"},
		{"provider_error", "data: {\"error\":{\"message\":\"provider overloaded\"}}\n\n", "provider overloaded"},
		{"length_stream", "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n", "length"},
		{"filter_stream", "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"content_filter\"}]}\n\ndata: [DONE]\n\n", "content_filter"},
		{"thinking_stream", "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"plan\"},\"finish_reason\":\"stop\"}]}\n\n", "empty choices"},
		{"length_unary", `{"choices":[{"message":{"role":"assistant","content":"partial"},"finish_reason":"length"}]}`, "length"},
		{"filter_unary", `{"choices":[{"message":{"role":"assistant","content":"partial"},"finish_reason":"content_filter"}]}`, "content_filter"},
		{"thinking_unary", `{"choices":[{"message":{"role":"assistant","reasoning_content":"plan"},"finish_reason":"stop"}]}`, "empty choices"},
		{"missing_call_id", `{"choices":[{"message":{"role":"assistant","tool_calls":[{"type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, "incomplete tool call"},
		{"bad_call_args", `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"read","arguments":"[]"}}]},"finish_reason":"tool_calls"}]}`, "invalid tool arguments"},
		{"partial_call_stream", "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"1\",\"type\":\"function\",\"function\":{\"name\":\"read\",\"arguments\":\"{\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n", "invalid tool arguments"},
		{"error_native_unary", `{"choices":[{"message":{"role":"assistant"},"finish_reason":"error","native_finish_reason":"MALFORMED_FUNCTION_CALL"}]}`, "MALFORMED_FUNCTION_CALL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tc.body)) }))
			defer srv.Close()
			cfg := newTestConfig(srv.URL)
			_, _, err := chatRoundStream(context.Background(), cfg, "", srv.Client(), openai.ChatCompletionRequest{}, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v, want %q", err, tc.want)
			}
			if !strings.HasPrefix(tc.body, "data:") {
				_, _, err = chatRoundOnce(context.Background(), cfg, "", srv.Client(), openai.ChatCompletionRequest{})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("unary err=%v, want %q", err, tc.want)
				}
			}
		})
	}
}

// A provider stop carries its native reason on the finish_reason chunk, and
// OpenRouter may follow it with the provider's error body. Both must survive
// so the transcript names the real cause and the round is not retried.
func TestChatStreamStopKeepsNativeReasonAndLaterError(t *testing.T) {
	var bodies []string
	srv := sseServer(t, &bodies,
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"error\",\"native_finish_reason\":\"MALFORMED_FUNCTION_CALL\"}]}\n\n"+
			"data: {\"error\":{\"message\":\"provider rejected the tool call\",\"code\":502}}\n\n")
	_, usage, err := chatRoundStream(context.Background(), newTestConfig(srv.URL), "", srv.Client(), openai.ChatCompletionRequest{}, nil)
	var stop *chatStopError
	if !errors.As(err, &stop) || stop.Native != "MALFORMED_FUNCTION_CALL" || stop.Detail != "provider rejected the tool call" {
		t.Fatalf("stop=%+v err=%v", stop, err)
	}
	if !strings.Contains(stop.Raw, "provider rejected the tool call") || usage.CompletionTokens != 0 {
		t.Fatalf("raw=%q usage=%+v", stop.Raw, usage)
	}
	if shouldRetryRound(context.Background(), err) {
		t.Fatal("MALFORMED_FUNCTION_CALL must not retry")
	}
	fe := friendlyError(err)
	if !strings.Contains(fe.Title, "signed reasoning") || !strings.Contains(fe.Details, `native="MALFORMED_FUNCTION_CALL"`) {
		t.Fatalf("friendly=%+v", fe)
	}
}

// A length stop still reports the usage chunk that follows finish_reason, so
// the tokens burned on a truncated round reach the counter.
func TestChatLengthStreamKeepsUsage(t *testing.T) {
	var bodies []string
	srv := sseServer(t, &bodies, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}]}\n\n"+
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":65536,\"total_tokens\":65546}}\n\n"+
		"data: [DONE]\n\n")
	_, usage, err := chatRoundStream(context.Background(), newTestConfig(srv.URL), "", srv.Client(), openai.ChatCompletionRequest{}, nil)
	if !errors.Is(err, errOutputLimit) || usage.CompletionTokens != 65536 {
		t.Fatalf("err=%v usage=%+v", err, usage)
	}
}

func TestChatStreamFinishReasonWithoutDone(t *testing.T) {
	var bodies []string
	srv := sseServer(t, &bodies, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\n")
	msg, _, err := chatRoundStream(context.Background(), newTestConfig(srv.URL), "", srv.Client(), openai.ChatCompletionRequest{}, nil)
	if err != nil || msg.Content != "done" {
		t.Fatalf("reply=%+v err=%v", msg, err)
	}
}

func TestToolBatchCancellationWhileWaiting(t *testing.T) {
	r := NewRegistry()
	started := make(chan struct{}, maxParallelTools)
	var executed atomic.Int32
	_ = r.Add(Tool{Name: "read", Fn: func(ctx context.Context, _ string) (string, error) {
		executed.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}})
	calls := make([]openai.ToolCall, maxParallelTools*2)
	for i := range calls {
		calls[i] = openaiToolCall(fmt.Sprint(i), "read")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan []openai.ChatCompletionMessage, 1)
	go func() { done <- runToolCalls(ctx, r, calls, nil) }()
	for range maxParallelTools {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("parallel workers did not start")
		}
	}
	cancel()
	select {
	case out := <-done:
		if len(out) != len(calls) || executed.Load() != maxParallelTools {
			t.Fatalf("out=%d executed=%d", len(out), executed.Load())
		}
		for i, msg := range out {
			if msg.ToolCallID != calls[i].ID || !strings.Contains(msg.Content, "context canceled") {
				t.Fatalf("result[%d]=%+v", i, msg)
			}
		}
	case <-time.After(time.Second):
		t.Fatal("canceled semaphore waiters stalled")
	}
}

func TestToolBatchPotentialWritesStaySerial(t *testing.T) {
	for _, name := range []string{"write", "edit", "shell", "todowrite", "todoread", "unknown", "server__tool"} {
		t.Run(name, func(t *testing.T) {
			r := NewRegistry()
			step := 0
			_ = r.Add(Tool{Name: name, Fn: func(context.Context, string) (string, error) {
				previous := step
				time.Sleep(time.Millisecond)
				step = previous + 1
				return fmt.Sprint(step), nil
			}})
			out := runToolCalls(context.Background(), r, []openai.ToolCall{openaiToolCall("1", name), openaiToolCall("2", name)}, nil)
			if step != 2 || out[0].Content != "1" || out[1].Content != "2" {
				t.Fatalf("dependent updates lost or reordered: step=%d out=%+v", step, out)
			}
		})
	}
}

func TestRunTurnCarriesCurrentConfig(t *testing.T) {
	t.Setenv(openCodeKeyEnv, "test-key")
	srv, _ := fakeServer(t, completion(toolCall("task", `{}`), ""), completion(nil, "done"))
	cfg := newTestConfig(srv.URL)
	cfg.Thinking, cfg.MaxTokens = "high", 512
	r := NewRegistry()
	var got Config
	_ = r.Add(Tool{Name: "task", Fn: func(ctx context.Context, _ string) (string, error) {
		got = currentTurnConfig(ctx, Config{Model: "old"})
		return "ok", nil
	}})
	history := guardTestHistory()
	if _, _, err := runTurn(context.Background(), cfg, nil, "", srv.Client(), r, &history, nil); err != nil {
		t.Fatal(err)
	}
	if got.Model != cfg.Model || got.Thinking != cfg.Thinking || got.MaxTokens != cfg.MaxTokens {
		t.Fatalf("task saw stale config: %+v", got)
	}
	if currentTurnConfig(context.Background(), cfg).Model != cfg.Model || requestTimeout(Config{}) != 300*time.Second {
		t.Fatal("config/timeout fallback changed")
	}
}

func resetChatReasoningField(t *testing.T) {
	t.Helper()
	clear := func() {
		chatReasoningMu.Lock()
		chatAltReasoning = map[chatReasoningKey]bool{}
		chatReasoningMu.Unlock()
	}
	clear()
	t.Cleanup(clear)
}

// firstAltUnary is a unary response whose thinking rides `reasoning` only,
// as some OpenAI-compatible servers answer. It asks for one read before the
// final answer.
func altUnaryFirst(t *testing.T) []byte {
	t.Helper()
	msg := map[string]any{
		"role": "assistant", "content": "", "reasoning": "plan",
		"tool_calls": []any{map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "read", "arguments": "{}"}}},
	}
	body, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": "tool_calls"}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}})
	return body
}

func primaryUnaryFirst(t *testing.T) []byte {
	t.Helper()
	msg := map[string]any{
		"role": "assistant", "content": "", "reasoning_content": "plan",
		"tool_calls": []any{map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "read", "arguments": "{}"}}},
	}
	body, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": "tool_calls"}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}})
	return body
}

func assistantOnWire(t *testing.T, req map[string]any) map[string]any {
	t.Helper()
	msgs, _ := req["messages"].([]any)
	var asst map[string]any
	for _, m := range msgs {
		if mm := m.(map[string]any); mm["role"] == "assistant" {
			asst = mm
		}
	}
	return asst
}

// A unary server that answers with `reasoning` only must get its
// thinking mirrored as `reasoning` on the next round, without the field it
// never named.
func TestAltReasoningMirroredUnary(t *testing.T) {
	resetChatReasoningField(t)
	t.Setenv(openCodeKeyEnv, "test-key")
	var requests []map[string]any
	first := altUnaryFirst(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		requests = append(requests, req)
		body := completion(nil, "done")
		if len(requests) == 1 {
			body = first
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	reg := NewRegistry()
	_ = reg.Add(Tool{Name: "read", Fn: func(context.Context, string) (string, error) { return "ok", nil }})
	cfg := newTestConfig(srv.URL)
	cfg.Model = "muse-ember"
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}
	msg, _, err := runTurn(context.Background(), cfg, nil, "", srv.Client(), reg, &history, nil)
	if err != nil || msg.Content != "done" {
		t.Fatalf("reply=%+v err=%v", msg, err)
	}
	if len(requests) != 2 {
		t.Fatalf("requests=%d, want 2", len(requests))
	}
	if history[1].ReasoningContent != "plan" {
		t.Fatalf("alt reasoning not captured: %+v", history[1])
	}
	asst := assistantOnWire(t, requests[1])
	if asst == nil || asst["reasoning"] != "plan" {
		t.Fatalf("reasoning not mirrored: %v", asst)
	}
	if _, ok := asst["reasoning_content"]; ok {
		t.Fatalf("alt server must not see reasoning_content: %v", asst)
	}
}

// The same learning must happen for streamed chunks, where the alt field
// arrives as delta.reasoning.
func TestAltReasoningMirroredStreaming(t *testing.T) {
	resetChatReasoningField(t)
	t.Setenv(openCodeKeyEnv, "test-key")
	var second map[string]any
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			_, _ = w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"reasoning":"plan"}}]}` + "\n\n"))
			_, _ = w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"))
		} else {
			_ = json.NewDecoder(r.Body).Decode(&second)
			_, _ = w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}]}` + "\n\n"))
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	reg := NewRegistry()
	_ = reg.Add(Tool{Name: "read", Fn: func(context.Context, string) (string, error) { return "ok", nil }})
	cfg := newTestConfig(srv.URL)
	cfg.Model = "muse-ember"
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}
	msg, _, err := runTurn(context.Background(), cfg, nil, "", srv.Client(), reg, &history, nil)
	if err != nil || msg.Content != "done" {
		t.Fatalf("reply=%+v err=%v", msg, err)
	}
	if history[1].ReasoningContent != "plan" {
		t.Fatalf("streamed alt reasoning not captured: %+v", history[1])
	}
	asst := assistantOnWire(t, second)
	if asst == nil || asst["reasoning"] != "plan" {
		t.Fatalf("streamed reasoning not mirrored: %v", asst)
	}
	if _, ok := asst["reasoning_content"]; ok {
		t.Fatalf("alt server must not see reasoning_content: %v", asst)
	}
}

// A server that answers with the primary field keeps the untouched body:
// no `reasoning` is invented for it.
func TestPrimaryReasoningNotMirrored(t *testing.T) {
	resetChatReasoningField(t)
	t.Setenv(openCodeKeyEnv, "test-key")
	var requests []map[string]any
	first := primaryUnaryFirst(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		requests = append(requests, req)
		body := completion(nil, "done")
		if len(requests) == 1 {
			body = first
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	reg := NewRegistry()
	_ = reg.Add(Tool{Name: "read", Fn: func(context.Context, string) (string, error) { return "ok", nil }})
	cfg := newTestConfig(srv.URL)
	cfg.Model = "muse-ember"
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}
	msg, _, err := runTurn(context.Background(), cfg, nil, "", srv.Client(), reg, &history, nil)
	if err != nil || msg.Content != "done" {
		t.Fatalf("reply=%+v err=%v", msg, err)
	}
	if len(requests) != 2 {
		t.Fatalf("requests=%d, want 2", len(requests))
	}
	asst := assistantOnWire(t, requests[1])
	if asst == nil || asst["reasoning_content"] != "plan" {
		t.Fatalf("primary reasoning lost: %v", asst)
	}
	if _, ok := asst["reasoning"]; ok {
		t.Fatalf("primary server must not get mirrored reasoning: %v", asst)
	}
}

// The learned entry is keyed by endpoint and wire model, a primary answer
// clears it, and DeepSeek padding still wins over the alt drop.
func TestAltReasoningWireBodyIsolationAndPad(t *testing.T) {
	resetChatReasoningField(t)
	cfg := newTestConfig("http://x")
	cfg.Model = "muse-ember"
	recordChatReasoningField(cfg, true)
	if !chatUsesAltReasoning(cfg) {
		t.Fatal("alt entry not recorded")
	}
	other := cfg
	other.Model = "other-model"
	if chatUsesAltReasoning(other) {
		t.Fatal("alt entry leaked across models")
	}
	elsewhere := cfg
	elsewhere.BaseURL = "http://y"
	if chatUsesAltReasoning(elsewhere) {
		t.Fatal("alt entry leaked across endpoints")
	}
	calls := []openai.ToolCall{{ID: "c1", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "read", Arguments: "{}"}}}
	req := openai.ChatCompletionRequest{Model: "m", Messages: []openai.ChatCompletionMessage{
		{Role: "user", Content: "hi"},
		{Role: "assistant", ReasoningContent: "plan", ToolCalls: calls},
	}}
	raw, _ := json.Marshal(chatWireBody(cfg, req, nil))
	var got struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Messages[1]["reasoning"] != "plan" {
		t.Fatalf("alt reasoning not mirrored: %v", got.Messages[1])
	}
	if _, ok := got.Messages[1]["reasoning_content"]; ok {
		t.Fatalf("alt server must not see reasoning_content: %v", got.Messages[1])
	}
	recordChatReasoningField(cfg, false)
	if chatUsesAltReasoning(cfg) {
		t.Fatal("primary answer must clear the alt entry")
	}
	if _, ok := chatWireBody(cfg, req, nil).(openai.ChatCompletionRequest); !ok {
		t.Fatal("cleared entry must leave the request untouched")
	}
	cfg.Model, cfg.Thinking = "deepseek-v4.1-flash", "high"
	recordChatReasoningField(cfg, true)
	raw, _ = json.Marshal(chatWireBody(cfg, req, nil))
	var padded struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(raw, &padded); err != nil {
		t.Fatal(err)
	}
	if padded.Messages[1]["reasoning"] != "plan" || padded.Messages[1]["reasoning_content"] != "plan" {
		t.Fatalf("pad must preserve reasoning_content over the alt drop: %v", padded.Messages[1])
	}
	empty := openai.ChatCompletionRequest{Model: "m", Messages: []openai.ChatCompletionMessage{
		{Role: "user", Content: "hi"},
		{Role: "assistant", ToolCalls: calls},
	}}
	raw, _ = json.Marshal(chatWireBody(cfg, empty, nil))
	if err := json.Unmarshal(raw, &padded); err != nil {
		t.Fatal(err)
	}
	if v, ok := padded.Messages[1]["reasoning_content"]; !ok || v != "" {
		t.Fatalf("pad must still add empty reasoning_content: %v", padded.Messages[1])
	}
}
