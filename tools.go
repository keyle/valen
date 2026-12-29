package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/keyle/valen/internal/prompts"
	"github.com/sashabaranov/go-openai"
)

const (
	maxToolOutput = 16000
)

// shellTimeout resolves the shell deadline: shell_timeout_seconds, else 5m.
func shellTimeout(cfg Config) time.Duration {
	seconds := cfg.ShellTimeoutSeconds
	if seconds <= 0 {
		seconds = defaultShellTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

// Tool is a function the model may call. Args arrive as the raw JSON string the
// model produced; the return value is fed back verbatim as the tool result.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Fn          func(ctx context.Context, args string) (string, error)
}

// Registry keeps tools in insertion order so requests are deterministic.
type Registry struct {
	names []string
	tools map[string]Tool
}

func NewRegistry() *Registry {
	return &Registry{tools: map[string]Tool{}}
}

func (r *Registry) Add(t Tool) error {
	if !validToolName(t.Name) {
		return fmt.Errorf("invalid tool name %q", t.Name)
	}
	if _, dup := r.tools[t.Name]; dup {
		return fmt.Errorf("duplicate tool %q", t.Name)
	}
	r.tools[t.Name] = t
	r.names = append(r.names, t.Name)
	return nil
}

func (r *Registry) Names() []string { return append([]string(nil), r.names...) }

func (r *Registry) Has(name string) bool {
	_, ok := r.tools[name]
	return ok
}

func (r *Registry) OpenAITools() []openai.Tool {
	out := make([]openai.Tool, 0, len(r.names))
	for _, n := range r.names {
		t := r.tools[n]
		out = append(out, openai.Tool{Type: openai.ToolTypeFunction, Function: &openai.FunctionDefinition{Name: t.Name, Description: t.Description, Parameters: t.Schema}})
	}
	return out
}

func (r *Registry) Call(ctx context.Context, name, args string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	t, ok := r.tools[name]
	if !ok {
		return "", fmt.Errorf("unknown tool %s", name)
	}
	args = normalizeArgs(args)
	return t.Fn(withToolCall(ctx, summarizeToolCall(name, args)), args)
}

// Run is Call for the agent loop: failures become tool output, never a crash.
func (r *Registry) Run(ctx context.Context, name, args string) string {
	out, err := r.Call(ctx, name, args)
	if err != nil {
		out = "error: " + err.Error()
	}
	if name == "shell" && len(out) > maxToolOutput {
		// Keep terminal diagnostics and exit/timeout status, not just the head.
		return truncate(out, maxToolOutput/2) + "\n" + strings.ToValidUTF8(out[len(out)-maxToolOutput/2:], "")
	}
	if name == "skill" {
		return truncate(out, skillBodyCap)
	}
	return truncate(out, maxToolOutput)
}

// backendKey carries one call's private slot for the program that served it.
// grep/glob may run rg/fd fast paths; the branch that served the call marks
// the backend here so scrollback can name the program that ran. A fresh
// holder per call keeps parallel calls from sharing it.
type backendKey struct{}

type backendHolder struct{ backend string }

func withBackendHolder(ctx context.Context) (context.Context, *backendHolder) {
	h := &backendHolder{}
	return context.WithValue(ctx, backendKey{}, h), h
}

// setBackend records the serving program (rg/fd) when the caller gave the
// call a slot. Direct calls without a slot just skip the record.
func setBackend(ctx context.Context, backend string) {
	if ctx == nil {
		return
	}
	if h, ok := ctx.Value(backendKey{}).(*backendHolder); ok && h != nil {
		h.backend = backend
	}
}

// toolDisplayName is the scrollback label: the program that ran when known
// (rg/fd), otherwise the tool the model asked for.
func toolDisplayName(name, backend string) string {
	if backend != "" {
		return backend
	}
	return name
}

// backendForTool predicts the fast-path program a grep/glob call will use
// (rg/fd when on PATH), so the live "now:" row and status can name it before
// the call finishes. Empty means the Go fallback will run. It mirrors the
// LookPath check used in grepWithRg/globWithFd; the actual backend on
// tool_result still wins if the fast path fails and falls back.
func backendForTool(name string) string {
	switch name {
	case "grep":
		if _, err := exec.LookPath(rgBin); err == nil {
			return "rg"
		}
	case "glob":
		if _, err := exec.LookPath(fdBin); err == nil {
			return "fd"
		}
	}
	return ""
}

// LoadBuiltins registers the named builtin tools and returns unknown names.
func (r *Registry) LoadBuiltins(names []string) []string {
	builtins := map[string]func() Tool{"shell": ShellTool, "web_search": WebSearchTool, "web_fetch": WebFetchTool, "AskUserQuestion": AskUserQuestionTool, "read": ReadTool, "write": WriteTool, "edit": EditTool, "glob": GlobTool, "grep": GrepTool, "todowrite": TodoWriteTool, "todoread": TodoReadTool, "skill": SkillTool}
	var unknown []string
	for _, n := range names {
		f, ok := builtins[n]
		if !ok {
			unknown = append(unknown, n)
			continue
		}
		if err := r.Add(f()); err != nil {
			unknown = append(unknown, n)
		}
	}
	return unknown
}

var toolNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func validToolName(name string) bool {
	return toolNameRe.MatchString(name)
}

// normalizeArgs tolerates models that omit arguments for no-arg tools.
func normalizeArgs(args string) string {
	if strings.TrimSpace(args) == "" {
		return "{}"
	}
	return args
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := strings.ToValidUTF8(s[:max], "")
	return cut + fmt.Sprintf("\n...[truncated %d bytes]", len(s)-max)
}

// Shell output can be arbitrarily large. Retain a bounded diagnostic head/tail
// while the process runs, rather than allocating its entire output first.
type shellOutput struct {
	data    []byte
	omitted int
}

func (b *shellOutput) Write(p []byte) (int, error) {
	n := len(p)
	if len(b.data)+n <= maxToolOutput {
		b.data = append(b.data, p...)
		return n, nil
	}
	head := maxToolOutput / 2
	if len(b.data) < head {
		keep := min(head-len(b.data), len(p))
		b.data = append(b.data, p[:keep]...)
		p = p[keep:]
	}
	tail := b.data[head:]
	removed := len(tail) + len(p) - head
	if len(p) >= head {
		b.data = append(b.data[:head], p[len(p)-head:]...)
	} else {
		b.data = append(b.data[:head], tail[removed:]...)
		b.data = append(b.data, p...)
	}
	b.omitted += removed
	return n, nil
}

func (b *shellOutput) String() string {
	if b.omitted == 0 {
		return string(b.data)
	}
	head := maxToolOutput / 2
	return strings.ToValidUTF8(string(b.data[:head]), "") + fmt.Sprintf("\n...[truncated %d bytes]\n", b.omitted) + strings.ToValidUTF8(string(b.data[head:]), "")
}

func ShellTool() Tool {
	return Tool{
		Name:        "shell",
		Description: "Run a shell command and return its combined stdout and stderr. Runs in an OS sandbox: writes only in the workdir, sibling worktrees, /tmp/valen, approved folders, the private temp dir and tool caches ($HOME and other outside paths ask first); network off unless network=true. For file operations use the dedicated tools instead (read not cat/head/tail/ls/find, edit not sed/awk, write not heredocs); reserve shell for builds, tests, and system commands. 5m timeout (shell_timeout_seconds); output capped at 16k.",
		Schema:      json.RawMessage(`{"type":"object","properties":{"command":{"type":"string","description":"shell command to run"},"network":{"type":"boolean","description":"set true only if the command needs the network (downloads, git fetch/push, curl); off by default, the user is asked once per session"}},"required":["command"]}`),
		Fn: func(ctx context.Context, args string) (string, error) {
			if prompts.IsPlanMode(ctx) {
				return "", fmt.Errorf("%s", prompts.Refusal("shell"))
			}
			var a struct {
				Command string `json:"command"`
				Network bool   `json:"network"`
			}
			if err := json.Unmarshal([]byte(args), &a); err != nil {
				return "", err
			}
			if strings.TrimSpace(a.Command) == "" {
				return "", errors.New("command is required")
			}
			if err := gateShell(ctx, a.Command, a.Network); err != nil {
				return "", err
			}
			timeout := shellTimeout(currentTurnConfig(ctx, Config{}))
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			cmd, err := sandboxCommand(ctx, a.Command, a.Network)
			if err != nil {
				return "", err
			}
			cmd.Dir = getFileRoot()
			// Timeouts kill the whole process tree (see kill_unix.go): a plain
			// child kill leaves pipeline grandchildren holding stdout, and Run
			// would wait on them past the timeout.
			isolateProcessGroup(cmd)
			cmd.Cancel = func() error { return killProcessGroup(cmd) }
			var buf shellOutput
			cmd.Stdout = &buf
			cmd.Stderr = &buf
			err = cmd.Run()
			if strings.Contains(a.Command, "worktree") {
				resetWorktreeCache()
			}
			out := strings.TrimSpace(buf.String())
			var exit *exec.ExitError
			switch {
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				// Killed by our own timeout, not the command: say so with the
				// partial output, so the model splits the work instead of
				// retrying the same doomed command (and the dv log shows it).
				return fmt.Sprintf("%s\n[timed out after %s — partial output above; split the command or narrow its scope]", out, timeout), nil
			case errors.As(err, &exit):
				if looksSandboxDenied(out) {
					out += "\n" + sandboxHint(a.Command)
				}
				if !a.Network && !networkGranted() && looksNetworkDenied(out) {
					out += "\n" + networkHint(a.Command)
				}
				return fmt.Sprintf("%s\n[exit %d]", out, exit.ExitCode()), nil
			case err != nil:
				return "", err
			}
			return out, nil
		},
	}
}
