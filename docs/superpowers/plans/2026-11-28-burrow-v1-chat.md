# Burrow v1 (Chat) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Go terminal chat tool for Docker Model Runner with model picking/switching, pulls, `/effort`, approved memory, saved sessions, Markdown export, one-shot mode, and a Docker image.

**Architecture:** UI-free core packages (`dmr`, `chat`, `store`, `memory`, `export`, `config`) behind a thin inline-terminal front end (`ui`, `repl`, `cmd/burrow`). Talks only to DMR over its HTTP API; persists to one SQLite file and one `USER.md`.

**Tech Stack:** Go 1.27 (stdlib net/http, encoding/json, flag, log/slog), `charm.land/lipgloss/v2`, `charm.land/glamour/v2`, `charm.land/huh/v2`, `github.com/ergochat/readline`, `modernc.org/sqlite`, `github.com/BurntSushi/toml`.

**Spec:** `docs/superpowers/specs/2026-11-28-burrow-design.md` (phase 1 = §5.1–5.7, §5.10). Read it before starting any task.

## Global Constraints

- Module path `burrow` (rename later with `go mod edit -module`); repo root is `~/DevVault/model_runners/mistral`.
- `CGO_ENABLED=0` must always build. No cgo dependencies.
- No network calls except to the resolved DMR base URL. No telemetry.
- Dependencies limited to the Tech Stack list; anything else needs a note in the task's commit message explaining why.
- Charm v2 import paths are `charm.land/...`; check current APIs with `go doc` before use — they changed from v1.
- Config file `config.toml` has `version = 1`; keys are never renamed once shipped.
- Paths: config `~/.config/burrow/config.toml`, DB `~/.local/share/burrow/burrow.db`, memory `~/.config/burrow/memory/USER.md`, exports `~/burrow/exports/`. If `BURROW_HOME` is set, all four live under it: `$BURROW_HOME/config.toml`, `$BURROW_HOME/burrow.db`, `$BURROW_HOME/memory/USER.md`, `$BURROW_HOME/exports/`. Respect `XDG_CONFIG_HOME` / `XDG_DATA_HOME`.
- DMR base URL resolution: `--url` → `BURROW_DMR_URL` → config `url` → probe `http://localhost:12434`, `http://model-runner.docker.internal:12434`, `http://172.17.0.1:12434` (probe = `GET /engines/v1/models`, 1s timeout).
- Effort levels `off|low|med|high`, default `med`. Thinking budgets: low 512, med 2048, high -1. Non-thinking: low `max_tokens=512, temperature=0.3`; med `1536, 0.6`; high `4096, 0.8`; off = low.
- Default context 8192; trim history when estimated tokens (chars/4) exceed 85% of the window.
- Memory cap 1500 tokens (chars/4); reflection only for models ≥ 3B params, sessions with ≥ 2 user messages, up to 3 facts.
- Non-TTY stdout ⇒ plain text, no colors, no spinners.
- Each task ends with `go vet ./... && go test ./...` green and a commit.

## Review Focus

1. **DMR not running, or it dies mid-stream:** a clear one-line error with the fix (`docker model status`); any partial answer is kept and saved; the REPL keeps running. Test in Task 2 (`TestStreamServerDiesMidway`) and Task 9 (`TestLoopSurvivesChatError`).
2. **Ctrl-C during a reply:** generation stops within ~200 ms, the partial answer is shown and saved with `interrupted=1`, and the prompt returns without exiting. Test in Task 5 (`TestSendCancelledKeepsPartial`).
3. **The stream ends inside an unclosed code fence, or one block is taller than the screen:** nothing is lost and nothing is printed twice. Test in Task 8 (`TestSplitBlocksUnclosedFenceFlushedOnClose`, `TestRendererTallBlockNotReprinted`).
4. **`burrow -p` with piped input larger than the context window:** exit code 2 with a message giving the size and the limit. The user's own input is never silently truncated. Test in Task 10 (`TestOneShotInputTooLarge`).
5. **`/pull` of a bad reference, or a network drop mid-pull:** DMR's error message is shown, no half-pulled model is listed as ready, and the REPL survives. Test in Task 3 (`TestPullErrorEvent`, `TestPullHTTP404`).

---

## File Structure

```
go.mod, Makefile, Dockerfile, README.md, .gitignore, LICENSE (MIT)
cmd/burrow/main.go            flags, wiring, one-shot mode, session-end hook
internal/config/config.go     Config struct, Load, defaults, paths
internal/dmr/client.go        Client, base-URL probe, errors
internal/dmr/chat.go          ChatRequest/Message types, Stream (SSE)
internal/dmr/models.go        ListModels, Inspect, Delete, Configure, Pull
internal/store/store.go       Open, migrations, sessions, messages, history
internal/chat/caps.go         capability table + param parsing
internal/chat/effort.go       effort → request params / configure call
internal/chat/session.go      Session: history, Send, trimming, model switch
internal/memory/memory.go     USER.md load/append/remove/cap
internal/memory/reflect.go    Reflect: prompt, parse, gating
internal/export/markdown.go   Write session / last answer to .md
internal/ui/styles.go         lipgloss styles, TTY detection
internal/ui/blocks.go         SplitBlocks (pure)
internal/ui/renderer.go       StreamRenderer (block-by-block glamour)
internal/ui/widgets.go        spinner, thinking line, progress bar, pickers, OSC52
internal/repl/commands.go     command registry + all slash commands
internal/repl/loop.go         readline loop, completion, Ctrl-C handling
test/integration_test.go      //go:build integration — real DMR + ai/smollm2
```

---

### Task 1: Repo, config and paths

**Files:**
- Create: `go.mod`, `.gitignore`, `LICENSE`, `Makefile`, `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces:
  - `type Config struct { Version int; URL string; Model string; Effort string; Context int; Render string; Memory MemoryConfig; Export ExportConfig; Models map[string]ModelOverride }`
  - `type MemoryConfig struct { Enabled, Reflect bool; ReflectModel string; MaxTokens int }` (TOML keys `enabled`, `reflect`, `reflect_model`, `max_tokens`)
  - `type ExportConfig struct { Dir string }`
  - `type ModelOverride struct { Context int; Thinking, Tools *bool }`
  - `type Paths struct { ConfigFile, DB, MemoryFile, ExportDir, HistoryFile string }`
  - `func ResolvePaths(env func(string) string, home string) Paths`
  - `func Load(path string) (Config, []string /*warnings*/, error)` — a missing file returns the defaults with no error.

- [ ] **Step 1:** Run `git init`, `go mod init burrow`, and add a `.gitignore` (`/burrow`, `/dist`). Add an MIT `LICENSE`, and a `Makefile` with these targets: `build` (`CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o burrow ./cmd/burrow`), `test`, `vet`, `vuln` (`go run golang.org/x/vuln/cmd/govulncheck@latest ./...`), `install` (copy to `~/.local/bin`), and `integration` (`go test -tags integration ./test/...`).
- [ ] **Step 2: Write failing tests**
```go
func TestDefaultsWhenFileMissing(t *testing.T) {
    c, warns, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
    require(t, err == nil && len(warns) == 0)
    require(t, c.Version == 1 && c.Effort == "med" && c.Context == 8192 && c.Render == "rich")
    require(t, c.Memory.Enabled && c.Memory.Reflect && c.Memory.MaxTokens == 1500)
}
func TestUnknownKeyWarns(t *testing.T) { /* file `version = 1\nfoo = 2` → warns contains "foo" */ }
func TestModelOverride(t *testing.T) { /* [models."ai/qwen3"] context = 16384 → c.Models["ai/qwen3"].Context == 16384 */ }
func TestPathsBurrowHome(t *testing.T) {
    p := ResolvePaths(envMap{"BURROW_HOME": "/data"}.get, "/home/u")
    require(t, p.DB == "/data/burrow.db" && p.MemoryFile == "/data/memory/USER.md" && p.ExportDir == "/data/exports" && p.ConfigFile == "/data/config.toml")
}
func TestPathsXDGDefaults(t *testing.T) { /* no env → /home/u/.config/burrow/config.toml, /home/u/.local/share/burrow/burrow.db, /home/u/burrow/exports */ }
```
(`require` is a tiny test helper defined in each test package; no assertion library.)
- [ ] **Step 3:** Run `go test ./internal/config/` and confirm it fails because the code doesn't exist yet.
- [ ] **Step 4:** Implement `Load` and `ResolvePaths`. Use `toml.DecodeFile` and get unknown keys from `MetaData.Undecoded()`. `HistoryFile` is `<data dir>/history`, or `$BURROW_HOME/history` when `BURROW_HOME` is set.
- [ ] **Step 5:** Run `go test ./internal/config/` and confirm it passes. Then commit: `feat: config loading and paths`.

### Task 2: DMR client — base URL and chat streaming

**Files:**
- Create: `internal/dmr/client.go`, `internal/dmr/chat.go`
- Test: `internal/dmr/chat_test.go` (uses `httptest.Server`)

**Interfaces:**
- Produces:
  - `type Client struct { BaseURL string; HTTP *http.Client }`; `func New(baseURL string) *Client`
  - `func Resolve(ctx context.Context, explicit string, candidates []string) (string, error)` returns the explicit URL if it is non-empty; otherwise the first candidate that answers the probe. Otherwise it returns `ErrNoRunner`, whose message is `Model Runner not reachable at <tried list> — is it running? try: docker model status`.
  - `type Message struct { Role, Content string; ReasoningContent string \`json:"reasoning_content,omitempty"\` }`
  - `type ChatRequest struct { Model string; Messages []Message; Stream bool; MaxTokens int \`json:"max_tokens,omitempty"\`; Temperature *float64 \`json:"temperature,omitempty"\`; ChatTemplateKwargs map[string]any \`json:"chat_template_kwargs,omitempty"\`; StreamOptions *StreamOptions \`json:"stream_options,omitempty"\` }`, where `StreamOptions{IncludeUsage bool \`json:"include_usage"\`}`
  - `type Delta struct { Content, Reasoning string }`; `type Usage struct { PromptTokens, CompletionTokens int }`
  - `func (c *Client) Stream(ctx context.Context, req ChatRequest, onDelta func(Delta)) (Usage, error)` POSTs to `/engines/v1/chat/completions`. It always sets `Stream=true` and `IncludeUsage=true`.

- [ ] **Step 1: Write failing tests**
```go
func TestStreamParsesContentReasoningUsage(t *testing.T) {
    // server writes: data: {"choices":[{"delta":{"reasoning_content":"hm"}}]}\n\n
    //                data: {"choices":[{"delta":{"content":"Hi"}}]}\n\n
    //                data: {"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2}}\n\n
    //                data: [DONE]\n\n
    // expect deltas [{Reasoning:"hm"},{Content:"Hi"}], usage {5,2}, err nil
}
func TestStreamHTTPErrorBody(t *testing.T) { /* 404 {"error":{"message":"model not found"}} → err contains "model not found" */ }
func TestStreamServerDiesMidway(t *testing.T) { /* one content delta then hijack+close conn → onDelta got "Hi", err != nil, errors.Is(err, ErrStreamInterrupted) */ }
func TestStreamContextCancel(t *testing.T) { /* cancel ctx after first delta → returns within 200ms, errors.Is(err, context.Canceled) */ }
func TestResolveProbeOrder(t *testing.T) { /* first candidate refuses, second is httptest → returns second */ }
func TestResolveNoneReachable(t *testing.T) { /* errors.Is(err, ErrNoRunner) and message contains "docker model status" */ }
```
- [ ] **Step 2:** Run `go test ./internal/dmr/` and confirm it fails.
- [ ] **Step 3:** Implement the client. Use `bufio.Scanner` with a 1 MiB buffer and handle only lines that start with `data: `. Skip blank lines and `:` comment lines. When the body ends without `[DONE]`, return `ErrStreamInterrupted`. The probe uses its own `http.Client` with a 1s timeout. The streaming client has no overall timeout and relies on ctx.
- [ ] **Step 4:** Run `go test ./internal/dmr/` and confirm it passes. Commit: `feat: DMR chat streaming client`.

### Task 3: DMR model management

**Files:**
- Create: `internal/dmr/models.go`
- Test: `internal/dmr/models_test.go`

**Interfaces:**
- Consumes: `Client` (Task 2).
- Produces:
  - `type Model struct { ID string; Params string; Quant string; Size string; Arch string }` comes from `GET /engines/v1/models`: `data[].id` plus `data[].dmr.{parameters,quantization,size,architecture}`.
  - `func (c *Client) ListModels(ctx) ([]Model, error)`
  - `func (c *Client) Delete(ctx, ref string) error` sends `DELETE /models/{ref}`, with the ref placed into the URL path unescaped except for spaces.
  - `type PullEvent struct { Type, Message string; Total int64; LayerID string; LayerSize, LayerCurrent int64 }`
  - `func (c *Client) Pull(ctx, ref string, onEvent func(PullEvent)) error` sends `POST /models/create` with body `{"from":ref}` and `Accept: application/json`. It decodes a stream of JSON objects with `json.Decoder` in a loop, so it doesn't depend on newlines. An event with `type:"error"` becomes the returned error.
  - `type ConfigureRequest struct { Model string \`json:"model"\`; ContextSize int \`json:"context-size,omitempty"\`; Llamacpp *LlamacppOpts \`json:"llamacpp,omitempty"\` }`, where `LlamacppOpts{ReasoningBudget *int \`json:"reasoning-budget,omitempty"\`}`
  - `func (c *Client) Configure(ctx, r ConfigureRequest) error` sends `POST /engines/_configure`.

- [ ] **Step 1: Write failing tests**
  - `TestListModelsParsesDMRFields`: use the real response captured from this machine (`{"object":"list","data":[{"id":"ai/mistral:latest",...,"dmr":{"architecture":"llama","parameters":"7.25 B","quantization":"IQ2_XXS/Q4_K_M","size":"4.07 GiB"}}]}`) and expect `Params=="7.25 B"`.
  - `TestPullProgressAndSuccess`: the server writes three objects back to back (progress, progress, `{"type":"success","message":"Model pulled successfully"}`). Expect 3 events, the last with `Type=="success"`, and err nil.
  - `TestPullErrorEvent`: `{"type":"error","message":"manifest unknown"}` → err contains "manifest unknown".
  - `TestPullHTTP404`: plain-text body `not found` → err contains "not found".
  - `TestConfigureBody`: assert the JSON that was sent equals `{"model":"ai/qwen3","context-size":8192,"llamacpp":{"reasoning-budget":512}}`.
  - `TestDeleteSendsPath`: the path is `/models/ai/smollm2`.
- [ ] **Step 2:** Run the tests and confirm they fail. **Step 3:** Implement. **Step 4:** Run the tests and confirm they pass.
- [ ] **Step 5:** Commit: `feat: DMR model list, pull, delete, configure`. (Real-DMR checks live in Task 11's integration tests; unit tests never touch the real runner.)

### Task 4: Store

**Files:**
- Create: `internal/store/store.go`
- Test: `internal/store/store_test.go`

**Interfaces:**
- Produces:
  - `func Open(path string) (*Store, error)` creates parent dirs with mode `0700` and migrates using `PRAGMA user_version`. Migration 1 creates the tables below. Enable WAL mode.
  - Schema: `sessions(id TEXT PRIMARY KEY, title TEXT, model TEXT, created_at INTEGER, updated_at INTEGER)` and `messages(id INTEGER PRIMARY KEY, session_id TEXT, role TEXT, content TEXT, reasoning TEXT, model TEXT, effort TEXT, tokens_in INTEGER, tokens_out INTEGER, interrupted INTEGER, created_at INTEGER)`.
  - `type Session struct { ID, Title, Model string; Created, Updated time.Time; Count int }`
  - `type StoredMessage struct { Role, Content, Reasoning, Model, Effort string; TokensIn, TokensOut int; Interrupted bool; Created time.Time }`
  - `func (s *Store) NewSession(model string) (string, error)`. IDs are 8 lowercase hex characters from `crypto/rand`.
  - `func (s *Store) AddMessage(sessionID string, m StoredMessage) error` also bumps `updated_at`. On the first user message it sets the title to the first 60 runes of the content.
  - `func (s *Store) Messages(sessionID string) ([]StoredMessage, error)`
  - `func (s *Store) Sessions(limit int) ([]Session, error)` returns sessions newest first.
  - `func (s *Store) Close() error`

- [ ] **Step 1: Write failing tests**
  - `TestMigrateIdempotent`: Open, Close, Open again on the same file → no error, and `user_version == 1`.
  - `TestRoundTrip`: one user message and one assistant message with `Interrupted:true` → `Messages` returns both in order, and the second has `Interrupted == true`.
  - `TestTitleFromFirstUserMessage`: a 100-rune message gives a 60-rune title.
  - `TestSessionsNewestFirst`.
  - `TestDBFilePerms`: the directory is `0700`.
- [ ] **Step 2:** Run the tests and confirm they fail. **Step 3:** Implement with `database/sql` and the `modernc.org/sqlite` driver name `"sqlite"`. **Step 4:** Run the tests and confirm they pass. Commit: `feat: sqlite session store`.

### Task 5: Chat core — capabilities, effort, session

**Files:**
- Create: `internal/chat/caps.go`, `internal/chat/effort.go`, `internal/chat/session.go`
- Test: `internal/chat/caps_test.go`, `internal/chat/effort_test.go`, `internal/chat/session_test.go`

**Interfaces:**
- Consumes: `dmr.Client`, `dmr.ChatRequest`, `dmr.Delta`, and `dmr.Model` (Tasks 2–3); `store.Store` (Task 4); `config.Config` (Task 1).
- Produces:
  - `type Caps struct { Thinking, Tools bool; ParamsB float64; Context int }`
  - `func CapsFor(m dmr.Model, overrides map[string]config.ModelOverride, defaultCtx int) Caps`. The built-in table matches the model family, meaning the ref with `ai/` and `:tag` removed: `qwen3` → thinking+tools; `smollm3` → tools; `llama3.2`, `llama3.1` → tools; everything else → neither. `ParamsB` is parsed from strings like `"7.25 B"` or `"361.82 M"` (M is divided by 1000). Overrides by exact ref, or ref without the tag, win.
  - `type Effort string` with constants `Off, Low, Med, High`; `func ParseEffort(s string) (Effort, error)`
  - `func ApplyEffort(req *dmr.ChatRequest, e Effort, c Caps)` sets per-request fields using the Global Constraints values. For thinking models: Off → `ChatTemplateKwargs{"enable_thinking": false}`, otherwise `{"enable_thinking": true}`.
  - `func BudgetFor(e Effort) (budget int, ok bool)` returns 512, 2048 and -1 for low, med and high, and `ok=false` for off.
  - `func Describe(e Effort, c Caps) string` returns the status-bar text, e.g. `thinking · budget 2048` or `≈1536 tokens · temp 0.6`.
  - `type Session struct { ID string; Model string; Caps Caps; Effort Effort; System string; History []dmr.Message; Incognito bool; UserTurns int }`
  - `func NewSession(st *store.Store, cl Chatter, model string, caps Caps, eff Effort, memoryText string, incognito bool) (*Session, error)`, where `type Chatter interface { Stream(ctx, dmr.ChatRequest, func(dmr.Delta)) (dmr.Usage, error) }`
  - `type Reply struct { Content, Reasoning string; Usage dmr.Usage; Interrupted bool; Trimmed int }`
  - `func (s *Session) Send(ctx context.Context, user string, onDelta func(dmr.Delta)) (Reply, error)`
  - `func (s *Session) SwitchModel(model string, caps Caps)`
  - `func BuildSystem(base, memoryText, extra string) string`
  - `func Trim(system string, hist []dmr.Message, window int) (kept []dmr.Message, dropped int)` drops the oldest messages in pairs while `(len(system)+sum(len(content)))/4 > window*85/100`. It always keeps the newest user message.

- [ ] **Step 1: Write failing tests**
```go
func TestCapsQwen3(t *testing.T)    { c := CapsFor(dmr.Model{ID: "ai/qwen3:4B", Params: "4.02 B"}, nil, 8192); require(t, c.Thinking && c.Tools && c.ParamsB > 4 && c.Context == 8192) }
func TestCapsSmallM(t *testing.T)   { /* "361.82 M" → ParamsB≈0.36, no thinking/tools */ }
func TestCapsOverride(t *testing.T) { /* override ai/mistral Tools=true, Context=4096 */ }
func TestEffortThinkingOff(t *testing.T) { /* qwen3 + Off → kwargs enable_thinking=false, MaxTokens 0 */ }
func TestEffortNonThinkingHigh(t *testing.T) { /* mistral + High → MaxTokens 4096, *Temperature 0.8, kwargs nil */ }
func TestBudgets(t *testing.T) { /* Low 512, Med 2048, High -1, Off !ok */ }
func TestTrimDropsOldestKeepsLast(t *testing.T) { /* window 100, 6 msgs of 80 chars → dropped>0, last msg is newest user */ }
func TestSendSavesBothMessages(t *testing.T) { /* fake Chatter streams "Hello"; store has user+assistant rows, assistant effort "med" */ }
func TestSendCancelledKeepsPartial(t *testing.T) { /* fake streams "Hel" then returns context.Canceled → Reply{Content:"Hel", Interrupted:true}, err nil, stored row interrupted=1 */ }
func TestSendIncognitoWritesNothing(t *testing.T) { /* Incognito=true → store has 0 sessions */ }
func TestSwitchModelKeepsHistory(t *testing.T) {}
```
- [ ] **Step 2:** Run the tests and confirm they fail. **Step 3:** Implement. `Send` appends the user message, trims (recording `Trimmed`), builds the request with `ApplyEffort`, and streams, accumulating content and reasoning. On `context.Canceled` or `dmr.ErrStreamInterrupted` it keeps the partial reply, sets `Interrupted`, and returns err nil for Canceled but the error for Interrupted. In both cases it saves the partial reply. History stores only content, never reasoning. `UserTurns++`.
- [ ] **Step 4:** Run the tests and confirm they pass. Commit: `feat: chat session, effort and context trimming`.

### Task 6: Memory

**Files:**
- Create: `internal/memory/memory.go`, `internal/memory/reflect.go`
- Test: `internal/memory/memory_test.go`, `internal/memory/reflect_test.go`

**Interfaces:**
- Consumes: `chat.Chatter`, `chat.Caps`, and `dmr.ChatRequest` (Tasks 2 and 5).
- Produces:
  - `type Memory struct { Path string; MaxTokens int }`
  - `func (m Memory) Load() (text string, overCap bool, err error)`. A missing file returns `""` with no error. `overCap` means `len(text)/4 > MaxTokens`.
  - `func (m Memory) Facts() ([]string, error)` returns the lines that start with `- `.
  - `func (m Memory) Append(fact string) error` writes the file with mode 0600 and the directory with 0700. It adds `# About me\n\n` if the file is new, then appends `- <fact>`. Newlines inside the fact are collapsed to spaces, and duplicate facts (compared case-insensitively) are skipped.
  - `func (m Memory) Remove(index int) error` removes the index-th fact line and keeps every other line byte for byte.
  - `func ShouldReflect(userTurns int, caps chat.Caps, reflectModelSet bool) (ok bool, reason string)`. With `reflectModelSet` it is ok if `userTurns >= 2`. Otherwise it needs `ParamsB >= 3`, and if not the reason is `"<model> is too small to suggest facts; set memory.reflect_model"`.
  - `func Reflect(ctx, cl chat.Chatter, model string, transcript []dmr.Message, existing []string) ([]string, error)` makes one non-thinking call (`enable_thinking:false`, temperature 0.2, `max_tokens` 300). The prompt asks for a JSON object `{"facts":["..."]}` with at most 3 durable facts about the user that are not already in the existing list. The result is parsed leniently: take the first `{`…last `}`. Facts that are empty or duplicates are dropped, and the list is capped at 3. Unparseable output returns nil, nil.

- [ ] **Step 1: Write failing tests**
  - `TestAppendCreatesHeaderAndPerms`
  - `TestAppendSkipsDuplicateCaseInsensitive`
  - `TestRemovePreservesHandEdits`: a file with a free-text paragraph and 3 facts; removing fact 1 leaves the paragraph unchanged.
  - `TestLoadOverCap`
  - `TestShouldReflectGates`: (1 turn → no), (smollm2 0.36B → no, and the reason contains "too small"), (0.36B with a reflect model → yes), (qwen3 4B, 3 turns → yes).
  - `TestReflectParsesWrappedJSON`: the fake model returns ``Sure!\n```json\n{"facts":["Uses Fedora","Learning Go","x","y"]}\n``` `` → 3 facts.
  - `TestReflectGarbageReturnsNil`
  - `TestReflectDropsExisting`
- [ ] **Step 2:** Run the tests and confirm they fail. **Step 3:** Implement. **Step 4:** Run the tests and confirm they pass. Commit: `feat: USER.md memory and reflection`.

### Task 7: Markdown export

**Files:**
- Create: `internal/export/markdown.go`
- Test: `internal/export/markdown_test.go`

**Interfaces:**
- Consumes: `store.Session` and `store.StoredMessage` (Task 4).
- Produces:
  - `func Render(sess store.Session, msgs []store.StoredMessage) []byte` produces YAML front matter (`title`, `date` in RFC3339, `model` (last model used), `effort`, `session_id`, `tokens_in`, `tokens_out` as sums, and `tool: burrow`), then `# <title>`. After that, each message becomes `## You` or `## <model short name>` followed by the content verbatim. Non-empty reasoning goes in `<details><summary>Thinking</summary>\n\n…\n\n</details>` before the answer, and an interrupted message gets the suffix `\n\n*(interrupted)*`.
  - `func RenderLast(sess store.Session, msgs []store.StoredMessage) []byte` renders only the last assistant message, with the same front matter.
  - `func Slug(title string) string` keeps lowercase ASCII letters and digits, collapses everything else to `-`, trims to at most 50 characters, and falls back to `"chat"`.
  - `func Write(dir string, data []byte, date time.Time, title string, explicitPath string) (string, error)`. The filename is `YYYY-MM-DD-<slug>.md`, with `-2`, `-3` and so on appended to avoid overwriting. `explicitPath` wins when set. The directory is created with mode 0700, the file with 0600.

- [ ] **Step 1: Write failing tests**
  - `TestRenderFrontMatterAndSections`: golden-string comparison.
  - `TestRenderKeepsCodeFences`
  - `TestRenderThinkingDetails`
  - `TestSlug`: `"How do I find big files?"` gives `how-do-i-find-big-files`, and `"日本"` gives `chat`.
  - `TestWriteNoOverwrite`
  - `TestFrontMatterTitleEscaped`: a title containing `: "` gives valid YAML; quote it with `strconv.Quote`.
- [ ] **Step 2:** Run the tests and confirm they fail. **Step 3:** Implement. **Step 4:** Run the tests and confirm they pass. Commit: `feat: markdown export`.

### Task 8: UI — styles, block renderer, widgets

**Files:**
- Create: `internal/ui/styles.go`, `internal/ui/blocks.go`, `internal/ui/renderer.go`, `internal/ui/widgets.go`
- Test: `internal/ui/blocks_test.go`, `internal/ui/renderer_test.go`, `internal/ui/widgets_test.go`

**Interfaces:**
- Produces:
  - `type Term struct { Out io.Writer; Rich bool; Width, Height func() int }`; `func Detect(out *os.File, renderPlain bool) Term`. `Rich` is true when out is a TTY, `NO_COLOR` is unset, and `render != "plain"`.
  - `func SplitBlocks(buf string, inFence bool) (done []string, rest string, inFence bool)` is pure. A block ends at a blank line (`\n\n`) outside a fence, or at a line that closes a fence. A line that starts with ``` or `~~~`, after up to 3 leading spaces, toggles the fence.
  - `type StreamRenderer struct{...}`; `func NewStreamRenderer(t Term, render func(md string) (string, error)) *StreamRenderer`; `func (r *StreamRenderer) Write(s string)`; `func (r *StreamRenderer) Close()`. Close flushes `rest` as a final block, including an unclosed fence.
  - Rich-mode algorithm: print raw text for the block currently being written and count the screen rows it uses, accounting for wrapping by `Width()`. When the block completes, if `rows < Height()-2`, move the cursor up that many rows (`\x1b[<n>F`), clear to the end of the screen (`\x1b[J`), and print `render(block)`. Otherwise leave the raw text in place and don't render that block. Plain mode writes raw text straight through.
  - `func GlamourRenderer(width int) func(string) (string, error)` wraps glamour with its dark/light auto style at the terminal width.
  - `func Spinner(t Term, label func() string) (stop func())` runs a goroutine that redraws a single line every 100 ms. It does nothing when not rich.
  - `func ThinkingLine(d time.Duration, tokens int) string` returns `▸ thought for 12s — /think to view`.
  - `func ProgressLine(current, total int64, width int) string` returns a bar plus `42% · 1.2/2.9 GB`.
  - `func OSC52(w io.Writer, text string)` writes `\x1b]52;c;<base64>\a`.
  - `func PickModel(models []dmr.Model, current string) (string, error)`, `func PickEffort(current chat.Effort) (chat.Effort, error)`, `func Confirm(prompt string) (bool, error)`, `func EditLine(initial string) (string, error)` are huh-based. Leave these untested and keep them thin.
  - `func StatusBar(model string, effortDesc string, memoryOn bool, cwd string) string`

- [ ] **Step 1: Write failing tests**
```go
func TestSplitBlocksParagraphs(t *testing.T) { d, r, f := SplitBlocks("a\nb\n\nc", false); require(t, len(d) == 1 && d[0] == "a\nb\n\n" && r == "c" && !f) }
func TestSplitBlocksFenceKeepsBlankLines(t *testing.T) { /* "```go\nx\n\ny\n```\nz" → one done block = the whole fence incl. blank line, rest "z" */ }
func TestSplitBlocksAcrossChunks(t *testing.T) { /* feed "``" then "`\nx\n" then "```\n" via repeated calls carrying rest/inFence → one block */ }
func TestSplitBlocksUnclosedFenceFlushedOnClose(t *testing.T) { /* renderer: Write("```\ncode") then Close → output contains "code" exactly once */ }
func TestRendererPlainPassthrough(t *testing.T) { /* Rich=false → output == input bytes */ }
func TestRendererReplacesShortBlock(t *testing.T) { /* Rich, Height 40, render=strings.ToUpper → output contains "\x1b[" erase seq and "HELLO" */ }
func TestRendererTallBlockNotReprinted(t *testing.T) { /* Height 5, block of 10 lines → render never called for it; raw lines appear once */ }
func TestProgressLine(t *testing.T) { /* 50 of 100 → contains "50%" */ }
func TestOSC52(t *testing.T) { /* "hi" → "\x1b]52;c;aGk=\a" */ }
```
- [ ] **Step 2:** Run the tests and confirm they fail. **Step 3:** Implement. **Step 4:** Run the tests and confirm they pass.
- [ ] **Step 5:** Run `go run ./internal/ui/demo` with a throwaway `main` under `internal/ui/demo/` that streams a canned Markdown answer through the renderer at 20 ms per token. Check by eye that paragraphs and code blocks re-render in place without duplicates. Delete the demo afterwards. Commit: `feat: inline block renderer and widgets`.

### Task 9: REPL — commands and loop

**Files:**
- Create: `internal/repl/commands.go`, `internal/repl/loop.go`
- Test: `internal/repl/commands_test.go`, `internal/repl/loop_test.go`

**Interfaces:**
- Consumes: everything above.
- Produces:
  - `type App struct { Cfg config.Config; Paths config.Paths; DMR *dmr.Client; Store *store.Store; Mem memory.Memory; Term ui.Term; Sess *chat.Session; LastReasoning string; ThinkAlways bool; Models []dmr.Model; Pickers Pickers }`. `Pickers` is an interface over the ui pick and confirm functions, so tests can fake them.
  - `type Command struct { Name, Args, Help string; Run func(ctx context.Context, a *App, args string) error }`
  - `func Registry() []Command` provides `model, models, pull, rm, effort, new, sessions, resume, export, remember, forget, memory, reflect, system, think, copy, incognito, help, exit` with the behaviour in spec §5.2, §5.5 and §5.6. Specifics: `/model` reconfigures the context via `Configure` the first time each model is used. `/effort` on a thinking model calls `Configure` with `BudgetFor` and prints `reloading <model> with thinking budget N…`. `/rm` asks for confirmation. `/memory` opens `$VISUAL`, then `$EDITOR`; if neither is set, or the command isn't found, it prints the path and contents with the hint about `/remember` and `/forget`. `/think` prints `LastReasoning`, and `/think always|auto` toggles. `/export [last|<session-id>] [path]`. `/incognito` starts a new session with `Incognito=true` and memory not loaded.
  - `func Dispatch(ctx, a *App, line string) (handled bool, quit bool, err error)`. A line starting with `/` is looked up by unique prefix, so `/mod` is ambiguous with `/models` and gives an error listing both; an exact match wins.
  - `func Run(ctx context.Context, a *App) error` is the loop. It uses ergochat/readline with history at `Paths.HistoryFile` and completion for command names, model IDs after `/model ` and `/pull `, and session IDs after `/resume `. A `"""` line starts multi-line input, ended by another `"""`. A non-command line goes to `a.Sess.Send` with a per-message ctx. While streaming, SIGINT cancels that ctx only, via `signal.NotifyContext` per request. At the prompt, Ctrl-C clears the line and Ctrl-D ends the session. The status bar prints above each prompt in rich mode. When thinking deltas arrive and `!ThinkAlways`, show the spinner with the elapsed time and token count, then `ThinkingLine`. `Reply.Trimmed > 0` prints `↺ trimmed N old messages to fit <model>'s <ctx>k context`. Chat errors print one red line and the loop continues.
  - `func EndSession(ctx, a *App) error` runs the reflection flow from spec §5.5: `ShouldReflect`, then `Reflect`, then a `Confirm` or `EditLine` per fact, then `Append`. It is called on `/exit`, Ctrl-D, `/new`, `/resume` and `/incognito`. It is skipped when memory is disabled, the session is incognito, or reflect is off.

- [ ] **Step 1: Write failing tests** (with a fake `Chatter`, an `httptest` DMR, a temp store and fake `Pickers`)
  - `TestDispatchPrefixUnique`: `/exp` → export.
  - `TestDispatchAmbiguous`: `/mod` → error that contains both `model` and `models`.
  - `TestUnknownCommand`
  - `TestEffortCommandConfiguresBudget`: the httptest records a `_configure` body with `reasoning-budget` 512 after `/effort low` on qwen3.
  - `TestEffortCommandNonThinkingNoConfigure`
  - `TestRememberAndForget`
  - `TestMemoryNoEditorPrintsContents`: with `EDITOR` unset, the output contains the file path and the facts.
  - `TestExportWritesFile`
  - `TestEndSessionSkipsSmallModel`: smollm2 → the output contains "too small", and `Reflect` is never called.
  - `TestEndSessionAppendsApproved`: the fake picker approves fact 1 and rejects fact 2 → USER.md has only fact 1.
  - `TestLoopSurvivesChatError`: run the loop on scripted input (`hello\n/exit\n`) against a Chatter that errors → `Run` returns nil and the output contains the error line. To make this testable, `Run` takes its input from an `io.Reader` when `a.Term` isn't a TTY.
- [ ] **Step 2:** Run the tests and confirm they fail. **Step 3:** Implement. **Step 4:** Run the tests and confirm they pass. Commit: `feat: REPL loop and slash commands`.

### Task 10: `cmd/burrow` — startup, flags, one-shot mode

**Files:**
- Create: `cmd/burrow/main.go`
- Test: `cmd/burrow/main_test.go`

**Interfaces:**
- Consumes: everything above.
- Produces: `func run(args []string, stdin io.Reader, stdout, stderr io.Writer, env func(string) string) int`. `main` is just `os.Exit(run(...))`.
  - Flags: `-p <prompt>`, `-m <model>`, `-e <effort>`, `--url`, `--no-memory`, `--plain`, `--version`. The version comes from `-ldflags -X main.version`, with `dev` as the default.
  - Startup: `ResolvePaths`, `Load` (print warnings on stderr), `dmr.Resolve`, `ListModels`, then pick the model: `-m`, else config `model`, else the picker when on a TTY, else the error `no model selected; use -m`. If no models are installed, print `no models yet — try: /pull ai/qwen3:4B` and still start the REPL. Then open the store, load memory (warn if over the cap), create the session, and `repl.Run`.
  - One-shot mode (`-p`, or stdin that isn't a TTY): the prompt is `-p` text plus `\n\n` plus stdin if piped. If `len(prompt)/4 > ctx*85/100`, exit 2 with `input is ~N tokens; <model> context is <ctx> (set [models."<ref>"] context or split the input)`. Otherwise it streams plain text to stdout, saves the session unless `--no-memory`, skips reflection, and exits 0. A DMR error exits 1.

- [ ] **Step 1: Write failing tests** (httptest DMR via `--url`, `BURROW_HOME` set to a temp dir)
  - `TestOneShotPrintsAnswer`: `run([-p hi -m ai/smollm2 --url X])` → stdout `Hello`, exit 0.
  - `TestOneShotPipedStdin`: the request body contains both the -p text and the stdin text.
  - `TestOneShotInputTooLarge`: 40,000 characters of stdin with a context of 8192 → exit 2, and stderr contains `context is 8192`.
  - `TestNoRunnerExit1`: `--url` set to a closed port → exit 1, and stderr contains `docker model status`.
  - `TestVersionFlag`
- [ ] **Step 2:** Run the tests and confirm they fail. **Step 3:** Implement. **Step 4:** Run the tests and confirm they pass.
- [ ] **Step 5: Manual smoke test on this machine:** `make build && ./burrow -m ai/smollm2 -p "say hi"` prints a reply. Then `./burrow` opens the picker; check `/models`, `/effort high`, a two-message chat, `/export`, and `/exit`. Commit: `feat: burrow command, startup and one-shot mode`.

### Task 11: Packaging, README, integration test

**Files:**
- Create: `Dockerfile`, `README.md`, `test/integration_test.go`, `scripts/burrow-docker` (wrapper)

**Interfaces:**
- Consumes: the built binary.

- [ ] **Step 1:** Write `test/integration_test.go` with `//go:build integration`. It runs against the real DMR from `dmr.Resolve`, uses `ai/smollm2`, and skips if that model is absent. Tests: `TestRealStream` (a non-empty reply to "say hi"), `TestRealListModels`, `TestRealConfigureContext` (`Configure` with context 4096 returns nil).
- [ ] **Step 2:** Run `make integration` and confirm PASS. Also check `docker model logs 2>&1 | grep -iE 'offload|Vulkan0'` and record in README whether layers go to the GPU. This is the Vulkan check from spec §3.
- [ ] **Step 3:** Dockerfile: the build stage is `golang:1.27` with `CGO_ENABLED=0 make build`. The final stage is `gcr.io/distroless/static:nonroot` with `ENV BURROW_HOME=/data`, `VOLUME /data`, and `ENTRYPOINT ["/burrow"]`. The wrapper `scripts/burrow-docker` runs `docker run --rm -it --network host --user "$(id -u):$(id -g)" -v "$HOME/.burrow:/data" burrow:latest "$@"` after `mkdir -p ~/.burrow`.
- [ ] **Step 4:** Run `docker build -t burrow:latest . && scripts/burrow-docker -m ai/smollm2 -p "say hi"` and confirm it prints a reply. Then run `scripts/burrow-docker`, do `/remember test fact`, `/exit`, and check that `~/.burrow/memory/USER.md` contains the fact.
- [ ] **Step 5:** README covers what burrow is; install (`make install`); first run; the command table (copied from spec §5.2); effort meanings; where files live; Docker usage with the wrapper; the recommended models (`ai/qwen3:4B`, `ai/smollm3`, `ai/llama3.2`); and the GPU note. Run `make vet test vuln` and confirm all green. Commit: `feat: docker image, README, integration tests`.
