# Burrow — design

*Status: approved by the user 2026-11-28 (approved without picking between the two screen readings; taken as the inline-polished reading in §5.1) · "Burrow" is a working name, easy to change.*

## 1. Intent

A personal terminal AI tool, written in Go, for chatting with models served by **Docker Model Runner (DMR)**. The user wants to *live in the CLI*: they are taking Linux courses and want a daily tool they fully understand and can keep extending for years. They've tried OpenCode, Kimi CLI and others; those kept changing and breaking. The point is **a small tool they own that stays put**, not a feature race.

Success, in the user's terms:
- Open a terminal, type `burrow`, pick a model, chat, and switch model or effort mid-chat with `/model` and `/effort` (like Claude Code).
- Pull and update models without leaving the tool.
- It remembers them and gets to know them over time.
- Anything a model produces can be exported to a `.md` file.
- Later: skills imported from Claude, and an "auto" mode that does light coding without asking at every step.
- Portable: shippable as a Docker image to run on any Linux box; a native binary on this machine is fine too.

## 2. Goals, non-goals, anti-goals

**Goals:** secure, fast, efficient; one static binary; few dependencies; readable code the user can learn from; stable config and command names.

**Non-goals:** a desktop or web UI (the user explicitly doesn't want Open WebUI or a desktop app); supporting cloud providers in v1; recreating Claude Code; importing *everything* from Claude plugins.

**Anti-goals (failure even if it works):**
- Config format or command names that churn between versions (the OpenCode/Crush experience).
- Silently storing wrong "facts" about the user.
- Auto mode that can touch files outside the project or run arbitrary shell without the user seeing it.
- Talking to anything other than the local DMR (no telemetry, no internet calls of its own).

## 3. Constraints and environment

- Fedora 45, Go 1.27 installed, Docker Engine 29.10 with DMR plugin v1.2.10 / server v1.2.11.
- DMR runs as container `docker-model-runner` (image `docker/model-runner:latest`, the **Vulkan** build). It sees the AMD Radeon Vega iGPU (Cezanne, RADV) with ~16 GB shared memory. ROCm is installed on the host but **not used**: gfx90c isn't an official ROCm target and the default image has no ROCm libs. Decision: stay on Vulkan; no GPU setup work in scope beyond confirming offload with a loaded model.
- Hardware: Ryzen 7 5800H, 28 GB RAM. Target models are small (0.5B–8B). Models on disk today: `ai/mistral` (7B), `ai/smollm2` (360M).
- The user plans to run smaller models here; the tool must not assume a big model.

## 4. Approaches considered

| | Approach | Trade-off |
|---|---|---|
| **A (picked)** | Inline REPL: output streams into the normal terminal, no full-screen takeover. Polished ("fancy screens" — see §5.1). | Terminal scrollback, copy/paste, piping all keep working; fewer failure modes; fastest to a usable tool. Less "app-like" than a full-screen UI. |
| B | Full-screen Bubble Tea TUI from day one (input pinned at bottom, panels). | Looks like Claude Code, but ~2× the work before first chat; fast full-screen streaming is hard — opencode dropped its Go Bubble Tea TUI over performance. |
| — | Fork/configure an existing tool (Crush, opencode, aichat). | Dropped: the user wants to build their own; Crush is FSL-licensed, not plain open source. |

Language: **Go** over Rust (research): every part has a maintained pure-Go option, Go is installed, tiny dependency tree, static `CGO_ENABLED=0` binary for a `distroless/static` image, gentler learning curve. Rust would add a toolchain and hundreds of crates for little gain here.

User's choice: **"A with fancy screens."** Interpreted (my call, flagged for correction) as A plus rich inline visuals; the core is UI-agnostic so a full-screen `--tui` front end can be added later without a rewrite.

## 5. Design

### 5.1 What the user sees

```
$ burrow
? Pick a model  (↑/↓, enter)
  > ai/qwen3:4B        2.4 GB  tools · thinking
    ai/smollm3         1.9 GB  tools
    ai/mistral         4.1 GB
──────────────────────────────────────────────
qwen3:4B · effort med · memory on · ~/proj
› how do I find the biggest files here?
⠋ thinking…
Use `du`:
    du -ah . | sort -rh | head -20        ← rendered Markdown, highlighted
› /export
✓ saved ~/burrow/exports/2026-11-28-biggest-files.md
```

"Fancy" = Lip Gloss colors, Glamour-rendered Markdown, spinner while waiting / thinking, a one-line status bar above the prompt, interactive pickers (huh) for `/model`, `/effort`, memory approval, and progress bars for pulls.

Streaming in an inline terminal can't redraw text that has scrolled away, so *(builder-check call)*:
- **Answers render block by block:** each paragraph / list / code block is rendered with Glamour as soon as it's complete; the block still being written shows as plain text on the current line(s) and is re-rendered in place when it closes. Nothing is printed twice. (`render = plain` in config turns rendering off; non-TTY output is always plain.)
- **Thinking is never dumped inline by default:** a spinner shows `thinking… 12s · 340 tokens`, then a single dimmed summary line (`▸ thought for 12s — /think to view`). `/think` prints the last reasoning; `/think always` streams it dimmed for that session.

Also from day one: **one-shot mode** — `burrow -p "question"` and `cat file | burrow -p "summarize"` print the answer and exit (pipe-friendly, plain output when stdout isn't a TTY).

### 5.2 Commands (v1)

| Command | Does |
|---|---|
| `/model [name]` | switch model (picker if no name); history carries over |
| `/models` | list local models with size / capabilities |
| `/pull <ref>` | pull or update a model, with progress (DMR `POST /models/create`) |
| `/rm <ref>` | delete a local model (confirm) |
| `/effort off\|low\|med\|high` | see §5.4 |
| `/new`, `/sessions`, `/resume <id>` | new chat, list past chats, continue one |
| `/export [session] [path]` | write session to Markdown (§5.6) |
| `/remember <text>`, `/forget`, `/memory` | manage memory (§5.5); `/memory` opens `$EDITOR` |
| `/system <text>` | per-session extra instructions |
| `/copy` | copy last answer to clipboard via the OSC 52 terminal escape (works over SSH and in containers, no clipboard tool needed); falls back to wl-copy/xclip if the terminal doesn't support it |
| `/help`, `/exit` | |

Readline-style input: history (persisted), Ctrl-R search, multi-line (Alt-Enter or `"""` blocks), tab completion for commands and model names, Ctrl-C cancels the current generation (not the app).

### 5.3 Talking to DMR

- Own small client over `net/http` (no OpenAI SDK): `GET /engines/v1/models`, `POST /engines/v1/chat/completions` with SSE streaming, tool-call deltas parsed but unused until phase 3. Management: `GET /models`, `GET /models/{name}`, `POST /models/create` (JSON progress stream; parse leniently, one JSON object per line), `DELETE /models/{name}`, `POST /engines/_configure`.
- Base URL resolution: `--url` flag → `BURROW_DMR_URL` env → config → probe in order `http://localhost:12434`, `http://model-runner.docker.internal:12434`, `http://172.17.0.1:12434`. Clear error with the fix if none respond ("is Model Runner running? `docker model status`").
- Model capabilities (tools / thinking) come from what DMR reports where available, otherwise a small built-in table keyed by family, overridable in config.
- **Context window** *(builder-check call)*: on first use of a model, burrow sets its context via `_configure` to `context = 8192` (config default, per-model override). Before each request it estimates tokens (chars/4 is fine for v1) for system prompt + `USER.md` + history. When over ~85% of the window it **drops the oldest turns and says so** (`↺ trimmed 4 old messages to fit qwen3:4B's 8k context`); the dropped turns stay in the DB and in exports, they're just not sent. System prompt and memory are never trimmed. Same rule applies after `/model` switches to a smaller-context model. Summarisation is a later upgrade.

### 5.4 `/effort`

No universal knob exists for local models, so effort is defined per capability:
- **Thinking models** (Qwen3 etc.): `off` → request `chat_template_kwargs: {enable_thinking: false}`; `low|med|high` → thinking on with a reasoning budget of 512 / 2048 / unlimited applied via `POST /engines/_configure` (`llamacpp.reasoning-budget`). Changing budget reloads the model — the tool says so.
- **Non-thinking models:** effort adjusts `max_tokens` and temperature (e.g. low = short/0.3, high = long/0.8); `off` = same as low. Status bar shows what effort means for the current model.
- Must verify early that DMR passes `chat_template_kwargs` through to llama-server; if not, fall back to budget-only.

### 5.5 Memory ("get to know me")

Small models are bad at deciding on their own what to remember, so **the tool decides when; the model does one narrow job; the user approves.**
- `~/.config/burrow/memory/USER.md` — short bulleted facts about the user, injected into the system prompt every session, capped (~1.5k tokens; warn when over). Plain Markdown so the user can edit it with any editor.
- `/remember` appends directly. `/forget` shows a picker to delete lines.
- At session end (and on `/reflect`) the tool asks a model, with a JSON-schema-constrained prompt, for up to 3 durable new facts about the user; the user approves each (y/n/edit). Nothing is saved silently. Can be turned off (`memory.reflect = false`). *(builder-check calls:)*
  - **Which model:** `memory.reflect_model` in config if set; otherwise the current model, but only if it's ≥ ~3B parameters (from DMR's reported size). Below that, reflection is skipped with one dim line (`memory: skipped — smollm2 is too small to suggest facts; set memory.reflect_model`).
  - **When:** "session end" = `/exit`, Ctrl-D, `/new`, `/resume` (before leaving the current session). Not on `/model` switch, not on a killed terminal. Skipped for sessions with fewer than 2 user messages. If no facts come back, nothing is shown.
- `--no-memory` / `/incognito`: session neither reads nor writes memory and isn't saved.
- Upgrade path (later phases, not v1): SQLite FTS5 keyword search over facts and past chats → per-session summaries → embeddings via DMR `/engines/v1/embeddings` + sqlite-vec.

### 5.6 Storage and export

- SQLite (`modernc.org/sqlite`, pure Go) at `~/.local/share/burrow/burrow.db`: sessions, messages (role, content, reasoning, model, effort, token counts, timestamps). Versioned migrations from day one.
- `/export` writes Markdown with YAML front matter (title, date, model, effort, session id, token counts), then `## You` / `## <model>` sections; thinking in `<details>`; code blocks preserved. Default dir `~/burrow/exports/`, filename `YYYY-MM-DD-<slug>.md`. `/export last` exports only the last answer.

### 5.7 Config

One TOML file, `~/.config/burrow/config.toml`, with a `version = 1` key. Rule: **keys are never renamed**; deprecated keys keep working with a warning. Everything has a sensible default so the file is optional. XDG paths respected.

### 5.8 Skills (phase 2)

- Read Agent Skills / Claude `SKILL.md` from `~/.claude/skills/*/`, `~/.agents/skills/*/`, and `~/.config/burrow/skills/*/`. Lenient YAML frontmatter parsing; skip skills with no description.
- Each skill becomes a slash command `/skill-name args`: the harness injects the body (frontmatter stripped) plus the skill's directory path. This is the reliable path for small models.
- Optional (only for tool-capable models): a short `<available_skills>` list in the system prompt plus an `activate_skill(name)` tool with an enum of real names.
- Never execute `` !`cmd` `` lines or bundled scripts without confirmation. Plugins: only read `skills/` and `commands/*.md` from Claude plugin folders; skip hooks, agents, MCP. `/skills` lists them; config can enable/disable each.

### 5.9 Auto mode (phase 3)

- Tools: `read_file`, `list_dir`, `search` (grep), `write_file`, `edit_file`, `run_shell`. Short descriptions, validated arguments, retry with the error up to 2×, max steps per task.
- Safety is enforced in Go, never by prompt: all paths resolved (`filepath.EvalSymlinks`) and confined to the working directory; `.git` and dotfiles outside the project are off-limits.
- Modes: `ask` (default — confirm every write/shell), `auto` (reads and in-project edits run without asking, each edit's diff is shown; shell runs without asking only for an exact allowlist of read-only commands parsed with `mvdan.cc/sh` — no pipes/redirects/`$()` outside the allowlist; everything else still asks), `plan` (read-only). `/mode` switches. Audit log of every tool call in the DB.
- Later hardening: run shell inside a throwaway container (`docker run --rm --network none -v $PWD:/work`) or Landlock in a re-exec'd child.
- Only offered for models flagged tool-capable; recommended floor `ai/qwen3:4B`.

### 5.10 Packaging

- `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"`; single static binary. `make install` → `~/.local/bin/burrow`.
- Dockerfile: multi-stage, final `gcr.io/distroless/static:nonroot`. Run with `--network host` (or `--add-host model-runner.docker.internal:host-gateway`), `-it` for the REPL. *(builder-check call:)* inside the image, burrow uses `BURROW_HOME=/data` (config, DB, memory, exports all under it); the user mounts one volume or host dir there (`-v ~/.burrow:/data`), owned by the image's nonroot UID 65532 or run with `--user $(id -u)`. The image supports the full v1 feature set except that `/memory` has no editor inside distroless: it prints the file path and the current contents and suggests `/remember` / `/forget` instead. A `burrow` wrapper script example (`docker run …` with the right flags) goes in the README.
- `govulncheck` and `go test ./...` in a Makefile target (CI later, when it goes on GitHub). Open source license: MIT (my call, user can change).

### 5.11 Code layout

```
cmd/burrow/          main, flags, one-shot mode
internal/dmr/        HTTP client: chat+SSE, models, pull, configure
internal/chat/       session loop, history, effort mapping
internal/repl/       input, slash-command registry, completion
internal/ui/         lipgloss styles, glamour render, spinner, pickers, progress
internal/store/      sqlite + migrations
internal/memory/     USER.md, reflect/approve flow
internal/export/     markdown writer
internal/config/     TOML load, defaults, XDG
internal/skills/     (phase 2)
internal/tools/, internal/agent/   (phase 3)
```
Core packages (`dmr`, `chat`, `store`, `memory`) have no terminal code, so a full-screen front end can be added later.

### 5.12 Dependencies (keep the list short)

`charm.land/lipgloss/v2`, `charm.land/glamour/v2`, `charm.land/huh/v2` (pickers), a maintained readline (`github.com/reeflective/readline` or `github.com/ergochat/readline` — builder picks after a quick test), `modernc.org/sqlite`, a TOML parser (`github.com/BurntSushi/toml`), `gopkg.in/yaml.v3` (phase 2), `mvdan.cc/sh/v3` (phase 3). Everything else is the standard library.

## 6. Phases

1. **v1 — Chat:** §5.1–5.7 and 5.10. Done when: pick/switch models, pull/delete with progress, effort works on qwen3 and a non-thinking model, memory with approval, sessions resume, export to Markdown, one-shot mode, Docker image runs against host DMR.
2. **v2 — Skills:** §5.8.
3. **v3 — Auto mode:** §5.9.
Each phase is usable on its own and gets its own plan.

## 7. Left to the builder

Exact readline library (after a quick spike); color theme; status-bar layout details; capability-table contents; test strategy (unit tests for SSE parser, pull-progress parser, effort mapping, export, path confinement; an integration test against a real DMR with `ai/smollm2` tagged `integration`); Go module path (e.g. `github.com/<user>/burrow`); where the repo lives (default: this folder, `~/DevVault/model_runners/mistral`, with `git init`).
