# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

**burrow**: a terminal chat client for models served by local **Docker Model Runner (DMR)**. One static Go binary (`CGO_ENABLED=0`, pure-Go SQLite via `modernc.org/sqlite`). The Go module is named `burrow` (imports look like `burrow/internal/chat`), although the directory is `mistral/`. User-facing docs are in `README.md` (the reference) and `docs/wiki/` (the guide: install, will-it-run, choosing a model, troubleshooting, releasing; it replaces a GitHub wiki). The design spec is `docs/superpowers/specs/2026-11-28-burrow-design.md`, and the v1.1 + `/code` spec sits next to it. Implementation plans are in `docs/superpowers/plans/`.

## Commands

```sh
make build        # ./burrow (static, version from git describe)
make install      # build + copy to ~/.local/bin
make dist         # release binaries (linux/amd64, linux/arm64, darwin/arm64, windows/amd64 as .exe) + SHA256SUMS in dist/
make test         # go test ./...  (unit tests, no Model Runner needed)
make vet vuln     # go vet + govulncheck
make integration  # go test -tags integration ./test/...  (needs DMR running + ai/smollm2 pulled)
make code-bench   # /code benchmark against real models, 20–40 min; BUGS=n, BENCH_OUT=file, BENCH_MODELS=a,b, BENCH_REPEAT=model

go test ./internal/chat -run TestParseEffort      # single test
```

CI (`.github/workflows/ci.yml`) runs gofmt, `go vet` for Linux and macOS, `go test ./...`, `make dist` and `scripts/check-doc-links` on every push to main, tag and PR, plus `go vet`, `go test` and a `burrow.exe` build on Windows. It never needs DMR. Tests that need Unix (sending Ctrl-C to yourself, file modes, `sh`) skip on Windows rather than fail.

Integration and benchmark tests sit behind build tags (`integration`, `codebench`), so `go test ./...` never touches DMR. The bench plants bugs in throwaway copies of this repo and uses existing unit tests as judges. Renaming or removing tests listed in `test/codebench/bench_test.go` (e.g. `TestShortNameAndNormalize`, `TestParseEffort`, `TestCapsSmallM`) breaks it.

## Architecture

Flow: `cmd/burrow/main.go` parses flags and loads config, resolves the DMR URL, opens the store, and builds a `repl.App`. It then runs `oneShotRun` (`-p`, or stdin that isn't a TTY), `tui.Run` (`--tui`) or `repl.Run`.

- `internal/dmr`: HTTP client for DMR (OpenAI-style streaming chat, model list/pull/delete/unload, `Configure` for context size and reasoning budget). **Standard library only.** `Resolve` probes `DefaultCandidates` (localhost, `model-runner.docker.internal`, `172.17.0.1`) unless `--url`, `BURROW_DMR_URL` or the config sets one.
- `internal/chat`: the conversation core, independent of any UI. `Session` keeps history and fits it into the context window (`fit`/`trim`, token estimate is `len/3`). It streams through the `Chatter` interface and saves to the store. `Caps` holds what burrow believes a model can do (thinking, tools, params, context), guessed from DMR metadata and the model name, with `[models."…"]` config overrides matched case-insensitively. `Effort` maps to a thinking budget on thinking models (which needs a DMR reconfigure, so the model reloads; `UsesBudget`), to the template's per-message `reasoning_effort` on `ReasonLevels` models (gpt-oss, which ignores `enable_thinking`), or to max_tokens + temperature on other models. Requests that should barely think (`/code`, reflection) use `LeastThinking()`. `names.go` resolves short names (`Match`: `qwen3` → full ref, no tag → `:latest`, ambiguous → error listing candidates).
- `internal/repl`: `App` holds all runtime state. `loop.go` is the read/turn loop, with readline when stdin is a TTY and a scanner otherwise. `commands.go` holds the slash commands; `resolveCommand` matches unique prefixes, and on a tie the one command not in `newerCommands` wins, so prefixes that worked before a command was added keep working (add new commands there and at the end of `Registry`). `ghost.go` draws the dim command hint through readline's `Painter`, rich terminals only: every paint starts with `ESC[0K` because readline's append-only fast path paints just the new runes, and the `Listener` forces a full redraw only while a hint is shown. A bare `/` opens `commandMenu`. `/settings` applies changes by calling the other commands' functions, so their checks still run. `code.go` wires `/code` and `/undo` to the terminal (args, check approval, printing); the logic lives in `internal/code`. Interactive prompts go through the `Pickers` interface so tests can fake them.
- `internal/code`: `/code`, where Go drives every step and the model only replies with SEARCH/REPLACE edit blocks. `Runner` loads files, asks the model, applies the edits, shows the diff, confirms, writes, runs a check, and allows up to 2 repairs. Hard limits are constants at the top of `runner.go`. `Workspace` is the **only** file access path: it goes through `os.Root`, so nothing outside the cwd (or `.git`) is reachable, symlinks included. `CheckArgv` builds the check command as argv (no shell) and rejects shell metacharacters. `Journal` records steps for `/undo` plus per-directory check approvals; it is always a `*store.Store`, an in-memory one (`store.Open(":memory:")`) for incognito chats. Multi-file writes go through `Workspace.WriteAll` (all or none), used by both the runner and `Undo`. Normal endings travel as a private `stopError` and surface as `Result.Stop`; the caller prints `Result.Summary`.
- `internal/hw`: whether a model fits this machine. `Detect` works out the memory a model can load into (NVIDIA via `nvidia-smi`, AMD via sysfs, RAM otherwise, Mac unified memory; WSL only with NVIDIA), `Need` estimates a model's memory, and `Memory.Fit` rates it. The Linux readers take an `fs.FS` so tests use `fstest.MapFS`. `App.HW` is nil when Model Runner isn't on this machine (`hw.Local`) or the memory can't be read, and then every fit check is skipped. `repl/fit.go` holds the marks and warnings, `repl/unload.go` unloads burrow's own previous model on a switch (never one another app used since), and `repl/doctor.go` holds `/doctor` and `--doctor`.
- `internal/store`: one SQLite file with sessions, messages, and code steps/approvals (`code.go`), migrated on `Open`. `messages_fts` is an FTS5 index over `messages.content` (external content, kept in step by triggers) behind `Search` and `/search`; words are quoted, so FTS syntax in them is literal.
- `internal/catalog`: `/browse`'s list. `Search` runs `docker model search --json --source=dockerhub` through a swappable `Runner` (argv, no shell), keeps models burrow can chat with on an installed backend (`/engines/status`), and tags each from its name and description (a guess). Descriptions are borrowed from `-vllm`/`-safetensors` siblings only when they name the model. `repl/browse.go` adds fit marks and the picker; `App.PullInBackground` lets the TUI download in the background.
- `internal/web`: `Provider` (search, read) and `Tavily` (Bearer key, 30 s timeout, errors scrubbed of the key; `BURROW_TAVILY_URL` points it at a test server). `Cut` trims text to a token budget at a sentence. The tool loop lives in `chat.Session.Send`: when `Session.Tools` (a `chat.ToolRunner`) is set and the model has `Caps.Tools`, each message offers the tools, runs the calls, and asks again, at most `maxToolRounds` (4) times; the exchange stays in `History` but only the question and final answer are saved. `repl/web.go` is the runner (`PrepareTurn` before each send, step lines, sources in `ReplyNotes`) and `/web`, which answers through `App.TurnHook` in the TUI.
- `internal/memory`: `USER.md` facts and end-of-chat reflection. Nothing is saved without user approval, and only models ≥3B params (`MinReflectParamsB`) may suggest facts unless `memory.reflect_model` is set.
- `internal/ui`: Lip Gloss styles, huh pickers, and `StreamRenderer`. Every picker is built with `newForm`, whose keymap makes Esc close it like Ctrl-C (`ErrCancelled`); `App.RunCommand` turns that into a dim "cancelled", not an error. `GlamourRenderer` draws fenced code blocks itself (`code.go`: a frame labelled with the language, colours from chroma) and Markdown tables (`markdown.go`: a table when every column fits whole, else one record per row) and runs `ReadableMath` (`math.go`, LaTeX to Unicode, code left alone) before Glamour; `RenderDocument` renders a whole file block by block for `/view` (`repl/view.go`, `DocViewer` for the TUI pane). Each picker has a `*Form` constructor (unrun form + result pointer) so the TUI can show it in a modal. Output is inline, never full-screen; only `internal/tui` takes the screen. Markdown renders block by block with Glamour: the unfinished block shows as plain text and is redrawn in place when it closes.
- `internal/tui`: `--tui`, a Bubble Tea v2 full-screen front end over the same `repl.App`. A `worker` goroutine runs jobs (messages, commands, startup, end-of-chat) one at a time, so **only the worker touches App's state**; the UI loop reads `App.Snapshot()` copies and talks to the worker by messages. App's `Term.Out` becomes a writer feeding the `transcript`, which understands inline-terminal output (`\r` redraws a line, colours kept, cursor moves dropped, OSC 52 becomes a clipboard command). The TUI's `pickers` implement `repl.Pickers` (huh forms as modals) and `repl.DiffConfirmer` (the `/code` diff pane); `App.Exec` suspends the TUI for `$EDITOR`. `/pull` is intercepted and runs in the background.
- `internal/config`: `config.toml` loading (unknown keys warn, never error) and path resolution (`BURROW_HOME` relocates everything).

`BURROW_DOCKER=1` (set in the Dockerfile) disables `/code`.

## Constraints from the design spec

- Talk to nothing but the local DMR: no telemetry, no other network calls. Two exceptions, both the owner's choice: `/browse` runs the docker CLI's `docker model search`, only when the user asks (2026-12-05); and web search talks to Tavily (`api.tavily.com`) only when the user has set a key and web isn't off (2026-12-06). The key never appears in chats, logs, errors or the screen. Anything printed that came from a model, the web or a viewed file goes through `dmr.CleanText` (no ESC, OSC 52 or other controls reach the terminal), and `read_page` reads only pages a search returned this turn unless the user says yes.
- Config keys and command names are stable. Never rename them; add new ones instead.
- Keep dependencies few. `internal/dmr` stays stdlib-only.
- `/code` never touches files outside the working directory, never runs a shell, and writes only after the user says yes.
- Target models are small (0.5B–8B), so don't assume a big model.

## Test conventions

No test framework. Each package defines its own `require(t, ok, msg...)` helper and fakes (`fakeChat` for `chat.Chatter`, fake `Pickers`/`code.UI`). Tests named `review_test.go` hold regressions from review passes, and their comments refer to finding ids (e.g. "Final review I5").
