# burrow Inline+ Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make burrow's inline chat discoverable and adjustable: `/search`, a `/` command list, ghost-text suggestions (if the spike passes), `/temp`, `/memory on|off`, an effort picker that explains each level, `/settings`, and context use in the status line.

**Architecture:** New logic goes in the engine packages (`store.Search`, `chat.Session.Temp`, `chat.Session.ContextUse`), so the later `--tui` front end can reuse it. `internal/repl` only wires commands and draws. `/settings` applies its changes by calling the existing command functions, so their warnings still appear.

**Tech Stack:** Go 1.27, `modernc.org/sqlite` v1.63.0 (FTS5 built in), `github.com/ergochat/readline` v0.1.3, `charm.land/huh/v2`, `charm.land/lipgloss/v2`.

**Spec:** `docs/superpowers/specs/2026-12-05-discoverable-cli-design.md`

## Global Constraints

- No new dependencies. `internal/dmr` stays standard library only.
- Command names and config keys are never renamed; new ones are added. `/memory` with no argument still opens `USER.md`.
- Output stays inline; nothing takes over the screen.
- The store's migrations are append-only. The new one is `migrations[2]` (user_version 2 → 3).
- burrow talks to nothing but the local Model Runner.
- No test framework. Use each package's `require(t, ok, msg...)` and the existing fakes (`fakeChat`, `fakePickers`, `newApp`/`newAppWith` in `internal/repl/repl_test.go`).
- Tests that need Unix skip on Windows. `GOOS=windows go vet ./...` must pass.
- Every task ends with `gofmt -l internal cmd` printing nothing, and `go test ./...` and `go vet ./...` passing.
- Commit messages end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus

1. **Search words that are FTS5 syntax** (`"`, `-`, `*`, `AND`, `NEAR(`, `:`) should be searched for literally and never cause an SQL error. Test in Task 2.
2. **Upgrading a database that already holds chats** must index the old messages, so `/search` finds a chat from before the upgrade. Test in Task 2.
3. **A bad `/temp` value** (`hot`, `3`, `-1`, `NaN`) is rejected and leaves the temperature unchanged. **A thinking model** gets the override too. Tests in Task 5.
4. **Memory state across chats:** `/memory off` then `/new` keeps memory off and skips reflection. `/memory on` in an incognito chat is refused. Tests in Task 6.
5. **`/settings` interrupted partway** (for example, a model switch that fails) applies nothing after the failing field and says which fields were applied. Test in Task 8.

---

### Task 0: Branch and commit the pending work

The working tree holds finished, tested, uncommitted work from earlier in this session: the system prompt that knows the OS, context and saving; the cut-off hint; the memory framing fix; and this spec and plan. Do this task only after the owner says to commit.

- [ ] **Step 1:** `git switch -c inline-plus`
- [ ] **Step 2:** Run `go test ./... && go vet ./... && GOOS=windows go vet ./...`. Expected: all ok.
- [ ] **Step 3:** Commit the pending code as `chat: tell the model where it runs; say how to get longer answers; frame memory as the user's`, and the spec and plan as a separate `docs:` commit. Leave `.claude/` untracked.

### Task 1: Prefix rule (option b), shared by Dispatch and suggestions

**Files:**
- Modify: `internal/repl/commands.go` (`Dispatch`, around line 58)
- Test: `internal/repl/repl_test.go`

**Interfaces:**
- Produces: `func resolveCommand(name string) (cmd Command, ok bool, candidates []Command)` in `commands.go`. `ok` is true when exactly one command is chosen. `candidates` lists every match when it's ambiguous, and is empty for an unknown name. Also `var newerCommands = map[string]bool{"search": true, "temp": true, "settings": true}`: commands added in this release, which lose prefix ties.

- [ ] **Step 1: Write the failing test**

```go
// Prefixes that ran a command before /search, /temp and /settings existed
// keep running it (spec: "Prefixes that work today").
func TestResolveCommandOlderWinsTies(t *testing.T) {
	for in, want := range map[string]string{"t": "think", "se": "sessions", "sea": "search", "te": "temp", "set": "settings", "model": "model"} {
		c, ok, _ := resolveCommand(in)
		require(t, ok && c.Name == want, in, c.Name)
	}
	_, ok, cands := resolveCommand("mod")
	require(t, !ok && len(cands) == 2, "two older commands still tie", cands)
	_, ok, cands = resolveCommand("zzz")
	require(t, !ok && len(cands) == 0)
}
```

The test needs `search`, `temp` and `settings` in the registry. Add them in this task at the end of `Registry()`, with stub `Run` funcs returning `errors.New("not yet")`. Each later task replaces its stub. Args and help: `{"search", "<words>", "find words in past chats"}`, `{"temp", "[0-2|auto]", "set the temperature (auto: effort picks it)"}`, `{"settings", "", "model, effort, temperature, memory and thinking in one place"}`.

- [ ] **Step 2:** `go test ./internal/repl -run TestResolveCommand`. Expected: FAIL, `resolveCommand` undefined.
- [ ] **Step 3:** Implement `resolveCommand`. An exact name wins. Otherwise collect the prefix matches. If there's more than one and exactly one of them is not in `newerCommands`, choose that one. Make `Dispatch` use it, keeping its existing error texts ("unknown command /x — try /help", "ambiguous command /x: …").
- [ ] **Step 4:** `go test ./internal/repl`. Expected: PASS. `TestDispatchAmbiguous` (`/mod`) and `TestDispatchPrefixUnique` (`/exp`) still pass unchanged.
- [ ] **Step 5:** Commit `repl: older commands win prefix ties, ready for /search, /temp, /settings`.

### Task 2: `/search`

**Files:**
- Modify: `internal/store/store.go` (append `migrations[2]`, add `Search`)
- Modify: `internal/repl/commands.go` (`cmdSearch`), `internal/ui/widgets.go` (`Highlight`)
- Test: `internal/store/store_test.go`, `internal/repl/repl_test.go`, `internal/ui` test file next to `widgets.go`

**Interfaces:**
- Produces in `store`: `type Hit struct { Session Session; Snippet string }`, `const HitStart, HitEnd = "\x02", "\x03"` (they mark matched words in `Snippet`), and `func (s *Store) Search(words []string, limit int) ([]Hit, error)`. Hits are best bm25 first, one per chat, at most `limit`.
- Produces in `ui`: `func Highlight(t Term, snippet string) string`. With `t.Rich`, matched words are drawn with `t.Accent`. Otherwise they're wrapped in `[` and `]`.
- Consumes: `cmdResume(ctx, a, id)`.

- [ ] **Step 1: Write the failing store tests**

```go
func TestSearchFindsChatsByWord(t *testing.T) {
	// two sessions: one with an assistant message "the Vulkan driver crashed",
	// one with a user message "pizza dough recipe"
	hits, err := st.Search([]string{"crash"}, 10) // porter: crash ~ crashed
	require(t, err == nil && len(hits) == 1 && hits[0].Session.ID == vulkanID, err, hits)
	require(t, strings.Contains(hits[0].Snippet, store.HitStart+"crashed"+store.HitEnd), hits[0].Snippet)
	hits, _ = st.Search([]string{"vulkan", "pizza"}, 10) // words are ANDed
	require(t, len(hits) == 0, hits)
}

func TestSearchTakesWordsLiterally(t *testing.T) {
	for _, w := range []string{`"`, "vulkan-1", "*", "AND", "NEAR(", "a:b", `x"y`} {
		_, err := st.Search([]string{w}, 10)
		require(t, err == nil, w, err)
	}
}

func TestSearchIndexesChatsFromBeforeTheUpgrade(t *testing.T) {
	// build a v2 database by hand: run migrations[0] and [1], set user_version=2,
	// insert a session and a message "old vulkan notes", close.
	// store.Open it (migrates to 3), then:
	hits, err := st.Search([]string{"vulkan"}, 10)
	require(t, err == nil && len(hits) == 1, err, hits)
}
```

- [ ] **Step 2:** `go test ./internal/store -run TestSearch`. Expected: FAIL, `Search` undefined.
- [ ] **Step 3:** Append the migration:

```sql
CREATE VIRTUAL TABLE messages_fts USING fts5(content, content='messages', content_rowid='id', tokenize='porter unicode61');
CREATE TRIGGER messages_fts_ai AFTER INSERT ON messages BEGIN
  INSERT INTO messages_fts(rowid, content) VALUES (new.id, new.content); END;
CREATE TRIGGER messages_fts_ad AFTER DELETE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, content) VALUES ('delete', old.id, old.content); END;
CREATE TRIGGER messages_fts_au AFTER UPDATE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, content) VALUES ('delete', old.id, old.content);
  INSERT INTO messages_fts(rowid, content) VALUES (new.id, new.content); END;
INSERT INTO messages_fts(messages_fts) VALUES ('rebuild');
```

Then implement `Search`:
- **Match expression:** wrap each word in double quotes, doubling any `"` inside it, and join the words with spaces (FTS5 implicit AND). No words gives no hits and no error.
- **Query:** `snippet(messages_fts, 0, HitStart, HitEnd, '…', 12)` and the session columns, joined on `messages.id = messages_fts.rowid`, `WHERE messages_fts MATCH ? AND m.role IN ('user','assistant') ORDER BY bm25(messages_fts), s.updated_at DESC LIMIT 200`.
- **One hit per chat:** keep the first row per session in Go, up to `limit`. Don't use `GROUP BY`, because `snippet()` can't be used in an aggregate.

- [ ] **Step 4:** `go test ./internal/store`. Expected: PASS.
- [ ] **Step 5: Write the failing repl tests**

```go
func TestSearchCommandListsHits(t *testing.T) { // Term not Rich: prints, no picker
	// send "tell me about vulkan" so the chat is saved, then:
	_, _, err := Dispatch(ctx, a, "/search vulkan")
	require(t, err == nil && strings.Contains(out.String(), a.Sess.ID) && strings.Contains(out.String(), "[vulkan]"), err, out.String())
}
func TestSearchCommandOpensThePickedChat(t *testing.T) { // Term.Rich = true, fakePickers.index = []int{0}
	// after /new, /search vulkan resumes the earlier chat: a.Sess.ID == earlier ID
}
func TestSearchCommandNeedsWords(t *testing.T) {
	_, _, err := Dispatch(ctx, a, "/search")
	require(t, err != nil && strings.Contains(err.Error(), "usage: /search"), err)
}
```

- [ ] **Step 6:** Implement `cmdSearch(ctx context.Context, a *App, args string) error`, replacing the Task 1 stub:
- **Words:** split `args` with `strings.Fields`. No words returns the error `usage: /search <words>`.
- **No hits:** say `no saved chat mentions that` (dim).
- **`a.Term.Rich`:** a `PickIndex("Open which chat?", rows)` picker. Each row is `date  title  Highlight(snippet)`, and picking a row calls `cmdResume(ctx, a, hit.Session.ID)`. A picker error (Esc) returns nil.
- **Otherwise:** print one line per hit, as `cmdSessions` does, with the highlighted snippet. End with a dim line: `/resume <id> opens one`.

Add `"search"` to nothing in the completer: free text has no candidates.
- [ ] **Step 7:** `go test ./...`. Expected: PASS.
- [ ] **Step 8:** Commit `/search: full-text search over saved chats (FTS5)`.

### Task 3: A bare `/` opens the command list

**Files:**
- Modify: `internal/repl/loop.go` (`lineReader`, `rlReader`, `scanReader`, `Run`)
- Test: `internal/repl/repl_test.go`

**Interfaces:**
- Produces: `lineReader.ReadLineDefault(prompt, def string) (string, error)`. `rlReader` implements it with `rl.ReadLineWithDefault(def)` after setting the prompt. `scanReader` ignores `def`.
- Produces: `func (a *App) commandMenu() (run, prefill string, err error)`, plus the App field `prefill string`.

- [ ] **Step 1: Write the failing test**

```go
func TestCommandMenu(t *testing.T) {
	// fakePickers.index = []int{indexOf("help")}: no required args -> runs it
	run, pre, err := a.commandMenu()
	require(t, err == nil && run == "/help" && pre == "", run, pre, err)
	// index of "search" (Args "<words>"): prefills instead of running
	run, pre, _ = a.commandMenu()
	require(t, run == "" && pre == "/search ", run, pre)
}
```

- [ ] **Step 2:** `go test ./internal/repl -run TestCommandMenu`. Expected: FAIL.
- [ ] **Step 3:** Implement `commandMenu`. Call `a.Pickers.PickIndex("Commands (/ filters)", rows)` with one row per registry entry, formatted `fmt.Sprintf("/%-10s %s", c.Name, strings.TrimSpace(c.Args+"  "+c.Help))`. A command whose `Args` starts with `<` returns `prefill = "/"+name+" "`. Any other returns `run = "/"+name`. A picker error returns `"", "", nil`.

In `Run`, when `text == "/"`, call it:
- On `prefill`, store it in `a.prefill` and `continue`.
- On `run`, set `text = run` and go on, so `/exit` from the menu still quits.

The next `ReadLine` uses `ReadLineDefault(prompt, a.prefill)` and then clears `a.prefill`.
- [ ] **Step 4:** `go test ./...`. Expected: PASS. Then check by hand: `make build && ./burrow`, type `/` + Enter, filter with `/`, pick `/search`, and confirm the prompt shows `/search `.
- [ ] **Step 5:** Commit `repl: a bare / opens the command list`.

### Task 4: Ghost text (spike first)

**Files:**
- Create: `internal/repl/ghost.go`, `internal/repl/ghost_test.go`
- Modify: `internal/repl/loop.go` (`readline.Config`: `Painter`, `Listener`)

**Interfaces:**
- Consumes: `resolveCommand` (Task 1).
- Produces: `func ghostText(line []rune, pos, room int) string`. It returns the dim suffix to draw after the cursor, without ANSI codes: the rest of the command name, two spaces and its help. When a prefix is ambiguous, it returns `  ` followed by the candidate names joined with ` · `. Otherwise it returns "". `room` is the number of columns left on the line. When the full suffix doesn't fit, drop the help; if it still doesn't fit, return "".

- [ ] **Step 1: Spike (throwaway, at most 30 minutes, on a scratch branch).** Wire a `Painter` that adds `"\x1b[2m"+ghost+"\x1b[0m"+fmt.Sprintf("\x1b[%dD", width(ghost))`, and a `Listener` that forces a full redraw on every key (see `runebuf.go:474`, where `append` paints only the new runes). Check by hand in a terminal and in tmux:
  - typing `/se` and `/sea`, then Backspace;
  - Enter (no ghost text may stay on screen or in scrollback);
  - a narrow window;
  - Ctrl-C at the prompt.

  Record GO or NO-GO, with what you saw, in the plan file under this task.

  **Spike result (2026-12-05): GO.** Checked in tmux at 100 and 30 columns. `/se` shows `ssions  list past chats`, `/sea` shows `/search`, `/s` lists four candidates, and Backspace updates the hint. The cursor sits right after the typed text (column 5 for `› /se`). Right arrow accepts. After Enter and after Ctrl-C, no hint is left on screen or in scrollback. Tab completion and history (Up) still work, and history entries show their hint. What made it work: every paint starts with `ESC[0K`, so readline's append-only fast path (`runebuf.go:474`) clears the old hint, Enter included; and the `Listener` forces a full redraw only while a hint is shown or was just shown, so plain chat typing never redraws. Not checked: Windows terminals and a non-tmux terminal emulator.
- [ ] **Step 2: Write the failing unit test** (needed whatever the spike decides, since a later `--tui` can reuse it):

```go
func TestGhostText(t *testing.T) {
	cases := []struct{ in string; room int; want string }{
		{"/sea", 80, "rch  find words in past chats"},
		{"/se", 80, "ssions  list past chats"},          // option b: older wins
		{"/m", 80, "  model · models · memory"},          // ambiguous: candidates
		{"/sea", 5, "rch"},                                // help dropped
		{"/sea", 2, ""},                                   // nothing fits
		{"/search ", 80, ""}, {"hello", 80, ""}, {"/zzz", 80, ""},
	}
	for _, c := range cases {
		r := []rune(c.in)
		require(t, ghostText(r, len(r), c.room) == c.want, c.in, ghostText(r, len(r), c.room))
	}
	require(t, ghostText([]rune("/sea"), 2, 80) == "", "cursor not at end")
}
```

- [ ] **Step 3:** `go test ./internal/repl -run TestGhostText`. Expected: FAIL.
- [ ] **Step 4:** Implement `ghostText`.
- [ ] **Step 5:**
  - **If GO:** wire the spike's `Painter` and `Listener` for real, only when `a.Term.Rich`. Right arrow (`readline.CharForward`) at the end of the line accepts the completion. Enter never runs the ghost.
  - **If NO-GO:** wire nothing. Tab and the Task 3 list remain.

  Then check the same cases by hand as in Step 1.
- [ ] **Step 6:** `go test ./...`. Expected: PASS.
- [ ] **Step 7:** Commit `repl: ghost-text command suggestions`, or on NO-GO `repl: ghostText helper` with the spike's result in the message.

### Task 5: `/temp`

**Files:**
- Modify: `internal/chat/effort.go`, `internal/chat/session.go` (field and `Send`, around line 235)
- Modify: `internal/repl/commands.go` (`cmdTemp`), `internal/repl/app.go` (`StartSession`, `status`), `internal/repl/loop.go` (completer)
- Test: `internal/chat/effort_test.go` (or the existing effort tests), `internal/repl/repl_test.go`

**Interfaces:**
- Produces: `Session.Temp *float64` (nil: effort picks the temperature), and `func ParseTemp(s string) (*float64, error)`. `"auto"` returns nil. A number from 0 to 2 is accepted. Anything else returns the error `temperature must be between 0 and 2, or auto (got %q)`.
- Changes: `func Describe(e Effort, c Caps, temp *float64) string`. With an override, a non-thinking model shows `≈1536 tokens · temp 0.2 (set)`, and a thinking model appends ` · temp 0.2 (set)`. Update every caller.
- Produces: `var tempPresets = []string{"auto", "0.2", "0.6", "0.8", "1.0"}` in `repl`.

- [ ] **Step 1: Write the failing tests**

```go
func TestParseTemp(t *testing.T) {
	v, err := ParseTemp("0.2"); require(t, err == nil && *v == 0.2)
	v, err = ParseTemp("auto"); require(t, err == nil && v == nil)
	for _, bad := range []string{"hot", "3", "-1", "NaN", ""} {
		_, err := ParseTemp(bad); require(t, err != nil, bad)
	}
}
func TestTempOverridesEffortForEveryModel(t *testing.T) {
	// non-thinking at Med: request Temperature is 0.2 when s.Temp = 0.2, 0.6 when nil
	// thinking model: request Temperature is 0.2 when set, nil when not
}
func TestTempCommand(t *testing.T) {
	// "/temp 0.2" sets a.Sess.Temp; "/temp hot" errors and leaves it at 0.2;
	// "/new" keeps 0.2; "/temp auto" clears it; status() contains "temp 0.2 (set)" while set
}
```

- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement:
  - In `Send`, right after `ApplyEffort`, set `req.Temperature` from a copy of `*s.Temp` when it's set.
  - `cmdTemp`: with an argument, parse it and set it. With none, run `PickIndex("Temperature", …)` over `tempPresets`. Label the first preset `auto (effort picks: <Describe without override>)`, and the others `0.2 precise`, `0.6 balanced`, `0.8`, `1.0 creative`. Confirm with `okln`.
  - `StartSession` carries `a.Sess.Temp` across, as it does `Effort`.
  - The completer offers `tempPresets` after `/temp `.
- [ ] **Step 4:** `go test ./...`. Expected: PASS.
- [ ] **Step 5:** Commit `/temp: set the temperature for the run`.

### Task 6: `/memory on|off`

**Files:**
- Modify: `internal/repl/commands.go` (`cmdMemory`, its registry Args → `"[on|off]"` and help `"open USER.md in $EDITOR, or turn memory on or off"`)
- Test: `internal/repl/repl_test.go`

**Interfaces:**
- Produces: `func (a *App) setMemory(on bool) error`. It sets `a.Cfg.Memory.Enabled = on` and `a.Sess.MemoryText = a.memoryText()`, which is already "" when memory is off.

- [ ] **Step 1: Write the failing test**

```go
func TestMemoryOnOff(t *testing.T) {
	// USER.md holds "- likes Go"
	Dispatch(ctx, a, "/memory off")
	require(t, a.Sess.MemoryText == "" && !strings.Contains(a.Sess.SystemPrompt(), "likes Go"))
	Dispatch(ctx, a, "/new")
	require(t, a.Sess.MemoryText == "", "off lasts the run")
	require(t, reflect(ctx, a, true) != nil, "no reflection while off")
	Dispatch(ctx, a, "/memory on")
	require(t, strings.Contains(a.Sess.MemoryText, "likes Go"))
	Dispatch(ctx, a, "/incognito")
	_, _, err := Dispatch(ctx, a, "/memory on")
	require(t, err != nil && strings.Contains(err.Error(), "incognito"), err)
	_, _, err = Dispatch(ctx, a, "/memory maybe")
	require(t, err != nil && strings.Contains(err.Error(), "usage: /memory [on|off]"), err)
}
```

- [ ] **Step 2:** Run the test. Expected: FAIL.
- [ ] **Step 3:** Implement:
  - `cmdMemory`: `""` keeps today's editor path, `on` and `off` call `setMemory`, and anything else is a usage error.
  - `setMemory(true)` in an incognito chat returns `this chat is incognito, so it can't use memory — /new starts a normal chat`.
  - The completer offers `on` and `off` after `/memory `.
- [ ] **Step 4:** `go test ./...`. Expected: PASS.
- [ ] **Step 5:** Commit `/memory on|off: turn memory on or off for the run`.

### Task 7: The effort picker says what each level means

**Files:**
- Modify: `internal/ui/widgets.go` (`PickEffort`), `internal/repl/app.go` (`Pickers`, `TermPickers`), `internal/repl/commands.go` (`cmdEffort`)
- Test: `internal/repl/repl_test.go` (update `fakePickers.PickEffort`)

**Interfaces:**
- Changes: `PickEffort(title string, current chat.Effort, labels map[chat.Effort]string) (chat.Effort, error)` in both `ui` and the `Pickers` interface. Each option is shown as `fmt.Sprintf("%-4s  %s", e, labels[e])`.
- Produces: `func (a *App) effortLabels() map[chat.Effort]string`, one `chat.Describe(e, a.Sess.Caps, nil)` per level, used again by Task 8.

- [ ] **Step 1: Write the failing test.** Make `fakePickers` record `title` and `labels`, and answer with a configured effort. `/effort` on smollm2 (non-thinking) must pass `title == "Effort for smollm2"` and `labels[chat.High] == "≈4096 tokens · temp 0.8"`. On a thinking model, `labels[chat.Med] == "thinking · budget 2048"`.
- [ ] **Step 2:** Run the test. Expected: FAIL.
- [ ] **Step 3:** Implement. The title uses the same short model name as the status line.
- [ ] **Step 4:** `go test ./...`. Expected: PASS.
- [ ] **Step 5:** Commit `/effort: the picker says what each level does`.

### Task 8: `/settings`

**Files:**
- Modify: `internal/ui/widgets.go` (`Settings`, `SettingsChoices`, `EditSettings`), `internal/repl/app.go` (`Pickers`), `internal/repl/commands.go` (`cmdSettings`, `applySettings`)
- Test: `internal/repl/repl_test.go`

**Interfaces:**
- Consumes: `cmdModel`, `cmdEffort`, `cmdTemp`, `cmdMemory`, `cmdThink`, `a.fitNotes()`, `a.effortLabels()`, `tempPresets`.
- Produces in `ui`:
  - `type Settings struct { Model string; Effort chat.Effort; Temp string; Memory, ThinkAlways bool }`, where `Temp` is `"auto"` or a value from `tempPresets`;
  - `type SettingsChoices struct { Models []dmr.Model; Notes map[string]string; EffortLabels map[chat.Effort]string; Temps []string }`;
  - `func EditSettings(cur Settings, ch SettingsChoices) (Settings, error)`, which is one huh form with five fields. Esc returns an error.
- Produces in `repl`: `Pickers.EditSettings(cur ui.Settings, ch ui.SettingsChoices) (ui.Settings, error)`, `func (a *App) currentSettings() ui.Settings` and `func (a *App) applySettings(ctx context.Context, old, new ui.Settings) error`.

- [ ] **Step 1: Write the failing tests**

```go
func TestSettingsAppliesOnlyWhatChanged(t *testing.T) {
	// fakePickers.settings returns current with Effort=High, Temp="0.2"
	Dispatch(ctx, a, "/settings")
	require(t, a.Sess.Effort == chat.High && *a.Sess.Temp == 0.2 && a.Sess.Model == "ai/smollm2")
}
func TestSettingsStopsAtTheFirstFailure(t *testing.T) {
	// fakePickers.settings returns Model="ai/nope", Effort=High
	_, _, err := Dispatch(ctx, a, "/settings")
	require(t, err != nil && strings.Contains(err.Error(), "applied: nothing") && a.Sess.Effort != chat.High, err)
}
func TestSettingsWithoutATerminalPrintsThem(t *testing.T) { // Term not Rich
	Dispatch(ctx, a, "/settings")
	require(t, strings.Contains(out.String(), "effort") && strings.Contains(out.String(), "memory"), out.String())
}
```

- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement:
  - `applySettings` compares the fields in this order: model, effort, temp, memory, think. For each changed field it calls the matching command with its argument (`cmdModel(ctx, a, id)`, `cmdEffort(ctx, a, string(e))`, `cmdTemp(ctx, a, temp)`, `cmdMemory(ctx, a, "on"|"off")`, `cmdThink(ctx, a, "always"|"auto")`).
  - On the first error it returns `fmt.Errorf("%w (applied: %s)", err, list)`, where `list` is the applied field names joined with `, `, or `nothing`.
  - `cmdSettings`: when `!a.Term.Rich`, print the five current values, one per line, and return. A picker error (Esc) returns nil.
- [ ] **Step 4:** `go test ./...`. Expected: PASS. Then check by hand that the form shows the fit marks and that a too-big model still asks before switching.
- [ ] **Step 5:** Commit `/settings: one panel for model, effort, temperature, memory and thinking`.

### Task 9: Context use in the status line

**Files:**
- Modify: `internal/chat/session.go` (`ContextUse`), `internal/ui/widgets.go` (`StatusBar`, `fmtTokens`), `internal/repl/app.go` (`status`)
- Test: `internal/chat` tests, the `internal/ui` widget tests, `internal/repl/repl_test.go`

**Interfaces:**
- Produces: `func (s *Session) ContextUse() (used int, estimated bool)`. It returns `s.lastTotal, false` once a reply has come back, and `s.estimate(s.SystemPrompt()), true` before that.
- Changes: `StatusBar(t Term, model, effortDesc string, memoryOn bool, used, window int, estimated bool, cwd string) string`. It adds `<≈>used / window used` after the memory field. When `window == 0`, the field is left out. Above 75% of `window`, it's drawn with `t.Warn` when `t.Rich`.
- Produces: `func fmtTokens(n int) string`: below 1024 it gives `n`, otherwise `%.1fk` of n/1024 with a trailing `.0` dropped.

- [ ] **Step 1: Write the failing tests**

```go
func TestFmtTokens(t *testing.T) {
	for n, want := range map[int]string{850: "850", 2150: "2.1k", 8192: "8k", 16384: "16k"} {
		require(t, fmtTokens(n) == want, n, fmtTokens(n))
	}
}
func TestStatusBarContextUse(t *testing.T) { // plain Term
	s := StatusBar(Term{}, "ai/qwen3:4b", "≈1536 tokens · temp 0.6", true, 2150, 8192, false, "~/proj")
	require(t, s == "qwen3:4b · ≈1536 tokens · temp 0.6 · memory on · 2.1k / 8k used · ~/proj", s)
	require(t, strings.Contains(StatusBar(Term{}, "m", "d", true, 900, 8192, true, "~"), "≈900 / 8k used"))
	require(t, !strings.Contains(StatusBar(Term{}, "m", "d", true, 900, 0, false, "~"), "used"))
}
func TestContextUse(t *testing.T) {
	// new session: estimated == true and used > 0 (system prompt);
	// after a Send whose Usage is {PromptTokens: 100, CompletionTokens: 20}: used == 120, estimated == false
}
```

- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement and update `a.status()`. The status line is still printed only when `a.Term.Rich`, as the spec decides.
- [ ] **Step 4:** `go test ./...`. Expected: PASS.
- [ ] **Step 5:** Commit `status line: show how full the context is`.

### Task 10: Docs, demo and the real-model check

**Files:**
- Modify: `README.md` (commands table: `/search`, `/temp`, `/settings`, `/memory [on|off]`; the paragraph after the table on `/` and suggestions), `docs/wiki/README.md` (mention `/settings` and `/`), `CLAUDE.md` (store: the FTS table; repl: `resolveCommand`, `newerCommands`, ghost text), `docs/demo/demo.tape` (show `/` and `/settings`)

- [ ] **Step 1:** Update the docs. Then run `scripts/check-doc-links`. Expected: no output, exit 0.
- [ ] **Step 2:** Check against the real Model Runner with qwen3, in a throwaway home (`BURROW_HOME=$(mktemp -d)`):
  - `/search` after two chats;
  - `/temp 0.2` (check the status line);
  - `/memory off`;
  - `/settings` switching effort;
  - the status line's `used` figure growing after each reply;
  - a bare `/`.
- [ ] **Step 3:** Re-record the demo (`docs/demo/setup.sh && vhs docs/demo/demo.tape`), with its isolated home, and look at the GIF.
- [ ] **Step 4:** `gofmt -l internal cmd` (empty), `go vet ./...`, `GOOS=windows go vet ./...`, `go test ./...`, `make dist`. Expected: all ok.
- [ ] **Step 5:** Commit `docs: /search, /temp, /settings, /memory on|off, suggestions; new demo`.

Tag, release and push only when the owner asks, following the release checklist.
