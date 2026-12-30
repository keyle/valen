# valen

A lightweight coding-agent harness in a single Go binary, inspired by
[OpenCode](https://opencode.ai). It has no server and no runtime dependencies.
The aim is the same agent loop at a small fraction of the resource footprint:
about 50 MB of RAM in use, and less than 10% cpu per agent running.

valen has a terminal chat UI and a one-shot headless mode. It talks to
[OpenCode Go/Zen](https://opencode.ai), [OpenRouter](https://openrouter.ai),
optionally OpenAI (ChatGPT models via `OPENAI_API_KEY`) and a local
llama.cpp server (`llama-server`), and runs the tool loop locally.

## Features

- Terminal UI (Bubble Tea) and headless `-p` mode
- `@` fuzzy picker for workdir files and folders, including subfolders
- Attachments: the `@` picker, drag-and-drop paths and ctrl+v screenshots
  ride the turn (text inlined into the prompt, images sent on the wire)
- Tools: `shell`, `read`, `write`, `edit`, `glob`, `grep`, `web_search`,
  `web_fetch`, plus todos and questions
- Stdio MCP servers
- Plan mode (read-only investigation)
- Foreground `task` subagents with isolated history, up to 5 in parallel
- Summary-style auto-compaction (on by default, `/compact` for manual)
- Session logs (JSONL) and resume
- Live model, reasoning-effort and OpenRouter routing switching (`/models`,
  `/effort`, `/route` or ctrl+y cycles none/floor/nitro/exacto)
- Favourite slots: `alt+1`…`alt+0` jump to a saved model + thinking level +
  routing, `alt+shift+1`…`0` stores the current one (`~/.config/valen/slots.yaml`;
  the terminal must send Option/Alt as Meta). See `/help`.
- Shell sandbox: macOS `sandbox-exec`, Linux `bubblewrap`. It blocks writes
  outside the workdir, hides credential files and `.env` secrets, scrubs
  secret env vars, and asks before network use or destructive commands.
  `/allow-all` skips every access prompt for a session (deny rules and `.env`
  secrets still apply); `-shell <path>` picks the interpreter (default `sh`).

Picking OpenRouter's routing affinity (`:floor`/`:nitro`/`:exacto`) as a live,
per-model toggle is rare among harnesses — most expose it only through startup
config, if at all. Try a fast OpenRouter model with `high` effort and `nitro`
(ctrl+y) and it flies!

## Install

### Homebrew (macOS and Linux, recommended)

```sh
brew install keyle/tap/valen
```

On Linux this also installs `bubblewrap` for the shell sandbox.

### From source

Requires Go and, on Linux, `bubblewrap`.

```sh
git clone https://github.com/keyle/valen && cd valen
make install         # builds and copies valen to /usr/local/bin
```

## Usage

Set a key, or put it in `~/.config/valen/valen.toml`:

```sh
export OPENCODE_API_KEY=...      # OpenCode Go / Zen
export OPENROUTER_API_KEY=...    # OpenRouter
export OPENAI_API_KEY=...        # optional: OpenAI / ChatGPT models
export LLAMACPP_API_KEY=...      # optional: only for a llama-server started with --api-key
```

```sh
valen                       # TUI in the current directory
valen -p "explain main.go"  # one-shot
valen -q "explain main.go"  # TUI, runs the prompt immediately
valen -plan                 # read-only plan mode
valen -dir ~/proj           # set the working directory
valen -dir ~/proj -dir ~/lib  # workdir + extra writable roots (repeatable)
valen -p "..." --network    # pre-approve network for shell this run
valen -p "..." --exec       # pre-approve destructive shell commands this run
valen -shell /bin/bash      # shell interpreter for the shell tool (default: sh)
valen -p "what broke?" -f error.png   # attach an image (repeat -f/--file)
valen -p "review main.go" -v          # stream thinking summaries + tool calls
valen -p "review main.go" -vv         # also raw analysis, answer text, tool results
```

Config is seeded on first run at `~/.config/valen/valen.toml` (a pre-existing
`config.toml` is still read). See
[config.toml](config.toml) for options and [SPEC.md](SPEC.md) /
[SPEC-tui.md](SPEC-tui.md) for the full spec.

### Local model with Ollama (bonsai-2)

Valen speaks OpenAI-compatible chat, so a local server works via `base_url`.
To run `bonsai-2` locally with Ollama:

1. Start Ollama with a 32k context (keep this running):

```sh
OLLAMA_CONTEXT_LENGTH=32768 ollama serve
```

2. Install the model (first time only):

```sh
ollama run bonsai-2
```

3. Point valen at it with a separate config, `~/.config/valen/ollama.toml`:

```toml
base_url = "http://localhost:11434/v1"
model = "bonsai-2"
opencode_key = "local"  # dummy: valen requires a key for bare models; Ollama ignores it
max_context_tokens = 32768
```

4. Run valen against it:

```sh
valen -config ~/.config/valen/ollama.toml
```

`max_context_tokens` must match `OLLAMA_CONTEXT_LENGTH`. `bonsai-2` is a bare
ID, so valen sends it as-is to `{base_url}/chat/completions` — Ollama's
OpenAI-compatible endpoint.

### Local model with llama.cpp (Marlin-4B)

Valen runs its tool loop over HTTP, so use `llama-server` (not `llama-cli`).
`--jinja` enables tool-capable chat templates. Start the server with a stable
alias, then point a separate config at it:

```sh
llama-server -hf SimeronAI/Marlin-4B:Q4_K_M --alias marlin --jinja \
  -ngl 99 -c 16384 -fa on --temp 0 --host [IP_ADDRESS] --port 8080
```

```toml
model = "llamacpp/marlin"
llamacpp_base_url = "http://[IP_ADDRESS]:8080/v1"
# llamacpp_key = ""        # only if the server uses --api-key (or set LLAMACPP_API_KEY)
max_context_tokens = 12288  # must stay below the server -c; required, no cloud default
max_tokens = 4096           # required output cap
tools = ["shell", "read", "write", "edit", "glob", "grep"]
```

```sh
valen -config ./llamacpp.toml
```

Leave `thinking` unset: valen sends no reasoning param to a local server (the
server flags and chat template own sampling). `base_url`/`opencode_key` stay
unset too — local traffic rides `llamacpp_base_url` only, and no key is needed
unless the server was started with `--api-key`. When the base URL is
configured, `/models` also lists the server's live models as `llamacpp/…`.

## Limitations

- **Platforms:** macOS and Linux only. 
- **Providers:** OpenCode Go / OpenCode Zen, OpenRouter, optionally the
  OpenAI API (`openai/…` models, enabled by `OPENAI_API_KEY`) and a local
  llama.cpp server (`llamacpp/…` models via `llamacpp_base_url`).
- **Agents:** subagents run in the foreground, nest one level deep, and up to 5
  `task` calls in one model turn run in parallel. There are no background
  agents. `write`/`edit` lock per file; `shell` writes are not locked, so
  parallel tasks should work on separate files.
- **Attachments:** PNG/JPEG/GIF/WebP images ride as media parts, named with
  `Attached file: <path>`; `[attachments] auto_resize` (default on) scales
  them to `max_width`/`max_height` (2000 px) and re-encodes to fit
  `max_base64_bytes` (5 MiB). Text files are inlined opencode-style
  (`Attached file: <name>`, blank line, contents), first 2000 lines / 64 KiB
  only. Pasted screenshots need a clipboard helper: `pbpaste` (macOS),
  `wl-paste` (Wayland) or `xclip` (X11). PDF, audio and video are not
  supported. Pasted bytes are cached under `$XDG_STATE_HOME/valen/attachments/`
  for 7 days.
- **Shell safety:** the command prompts (`git push`, `rm -r`, `sudo`, ...) are a
  best-effort protection. We use macOS `sandbox-exec`, Linux `bubblewrap` for 
  file access; but like other harnesses there are limits to our exposure.

*This is early software* -- 'works for me' -- I've been hacking at it for a while. 

Review what an agent is allowed to do before pointing
it at anything you care about.

## Development

```sh
make                 # build and run
make test-changed    # test only the packages touched in the working tree
make install         # build and install to /usr/local/bin
make brewrelease     # tag (or reuse HEAD's tag), publish and update Homebrew
```

`make brewrelease` needs `goreleaser` and a `GITHUB_TOKEN` with write access to
`keyle/valen` and `keyle/homebrew-tap`. Tests use offline `httptest` fakes.

## License

[MIT](LICENSE)
