# burrow: a CLI you can find your way around (design)

Date: 2026-12-05. Status: approved by the owner on 2026-12-05.

## Why

The owner uses burrow to get to know small local models, and wants it to be more helpful while chatting. Two things get in the way today:

- **You can't see what you can do.** `/model` and `/effort` already exist, and both open a picker when typed alone, but the owner asked for both as new features. You only see commands with Tab or `/help`.
- **Some settings can't be changed or seen mid-chat.** Temperature is fixed by effort. Memory can only be turned off at startup (`--no-memory`) or by starting an incognito chat. You can't see how full the context is.

The owner also wants to search old chats, since `/sessions` lists them only by title.

Success: a new user finds every setting without reading the README, and sees at a glance what the model is set to and how full the chat is.

## Goals

1. **Suggestions as you type `/`:** the best match appears as dim ghost text, and a bare `/` opens a filterable command list.
2. **`/settings`:** one panel for model, effort, temperature, memory and how thinking is shown.
3. **`/temp`:** set the temperature directly, overriding the one effort picks.
4. **`/memory on|off`:** turn memory on or off for the rest of the run.
5. **The effort picker says what each level means** for the current model.
6. **The status line shows context use,** for example `2.1k / 8k`.
7. **`/search <words>`:** full-text search over saved chats, then reopen one.

## Non-goals

- A status bar pinned to the bottom of the screen (approach B). It may come later. Nothing here should make it harder.
- Searching inside a chat's reasoning, or across `/code` steps.
- Using search results as context for the model (recall). This could come after `/search` proves useful.
- Saving `/temp` or `/memory` changes to `config.toml`.

## Anti-goals

- **Taking over the screen.** Output stays inline (CLAUDE.md constraint), so scrollback, copy-paste, `/copy` and pipes keep working.
- **Two ways of doing one thing that can disagree.** `/settings` applies its changes by running the same code as the commands, so it shows the same warnings: fit checks on a model switch, the reload notice on a thinking model's effort change.
- **Ghost text that garbles the line.** If ghost text can't be drawn safely, show none. Never show it in plain mode, with `NO_COLOR` or without a terminal.
- **Breaking stable names.** No command or config key is renamed. `/memory` with no argument still opens `USER.md`.

## Constraints

- No new dependencies. The readline library (ergochat/readline v0.1.3) provides `Painter`, `Listener` and `ReadLineWithDefault`. huh is already used for the pickers. SQLite's full-text search, FTS5, is built into the bundled `modernc.org/sqlite` v1.63.0 (`SQLITE_ENABLE_FTS5`).
- burrow talks to nothing but the local Model Runner.
- The store's migrations are append-only (`store.go`).
- Tests use fakes, never the real Model Runner. Each package keeps its own `require` helper.
- The Windows CI must keep passing.

## Approaches considered

- **A. Inline and smarter (chosen).** Everything stays in today's line-by-line chat: ghost text and pickers, plus a richer status line. Each piece ships on its own. The owner picked it, saying "for now, but it may change".
- **B. A plus a pinned bottom status bar.** Live token counts while a reply streams. It fights readline's redraws and breaks on resize, in tmux and on Windows. Deferred.
- **C. A full-screen Bubble Tea app.** It breaks the inline constraint and means rewriting the chat loop and the stream renderer. Rejected.

## Design

### 1. `/search <words>`

- **Store:** migration 3 adds an FTS5 table over `messages.content`, using the `messages` table as its content (`content='messages', content_rowid='id'`). Triggers keep it in step on insert, update and delete. A `rebuild` in the same migration indexes the existing chats, so the first run after the upgrade takes a moment once. Use the `porter unicode61` tokenizer, so `crash` also finds `crashed`.
- **Query:** wrap each word the user types in double quotes, so a hyphen or other FTS syntax can't cause an error, and join the words with AND. Only `user` and `assistant` messages count. Group the hits by chat and rank by best bm25, with the more recently updated chat first on a tie. Show at most 10 chats.
- **Output:** a picker with one row per chat: date, title, and a snippet with the matched words. Choosing a chat runs the same code as `/resume <id>`. Esc leaves it. Without a terminal (scanner mode), print the list instead, as `/sessions` does. `/search` with no words says how to use it.
- New store method: `Search(words []string, limit int) ([]Hit, error)`, where `Hit` holds the session, a snippet and when it was updated.
- Incognito chats are never saved, so they never show up.

### 2. Suggestions as you type `/`

- **Ghost text:** while the line starts with `/`, has no space yet and the cursor is at the end, the `Painter` adds the rest of the match plus its description, both dim. The match follows `Dispatch` exactly, so what you see is what Enter runs. An exact name or a prefix of only one command shows that command. An ambiguous prefix shows the candidates instead (`/se` → `search · sessions · settings`). The painter then moves the cursor back with `ESC[nD`, so the line itself is untouched. Older commands win a tie, so prefixes that work today keep working (see "Prefixes that work today").
- Readline works out where the cursor goes from the real buffer, not the painted one (`runebuf.go`, `output()`). If the ghost text would wrap past the terminal width, drop the description, then drop all of it.
- **Accepting:** Tab already completes. Right arrow at the end of the line accepts too, through a `Listener` on `CharForward`. Enter runs what was typed, never the ghost.
- **Bare `/` + Enter:** opens a filterable huh list of every command, showing name, arguments and description. A command with no required arguments runs right away. One with arguments, such as `/search`, prefills the next prompt with `/search ` through `ReadLineWithDefault`.
- **Do first:** a 30-minute throwaway spike of the ghost text in a real terminal, to confirm the cursor trick works. Check it by hand in a terminal and in tmux; there's no pty test harness in the repo, and none is added. A known risk: readline's fast path for typing at the end of the line (`runeBuffer.append`, `runebuf.go:474`) calls the `Painter` with only the new runes and doesn't clear earlier paint. The spike may need to force a full redraw from a `Listener`, or the ghost text may stay behind after Enter. If it can't be made clean, ship the bare-`/` list alone, and show the matches below the line only when Tab is pressed (today's behavior). Expect this fallback to be fairly likely.

### 3. `/temp`

- `Session` gains `Temp *float64`, an override; nil means effort picks the temperature. `ApplyEffort` uses the override when it's set, for every model, thinking models included (today they get no temperature).
- `/temp 0.2` sets it, accepting 0 to 2. `/temp auto` clears it. `/temp` alone opens a picker of presets: auto (what effort picks), 0.2 precise, 0.6 balanced, 0.8, 1.0 creative.
- It lasts for the run and carries across `/new`, `/resume` and `/model`, the same as effort does today (`StartSession` keeps `a.Sess.Effort`). It isn't saved to config.
- The status line shows the override, for example `temp 0.2 (set)`. Tab completes `auto`.

### 4. `/memory on|off`

- `/memory` alone still opens `USER.md`. `on` and `off` change `a.Cfg.Memory.Enabled` for the run.
- **`off`:** clears `Sess.MemoryText`, and no reflection runs at the end of the chat.
- **`on`:** reloads `USER.md` into the session. In an incognito chat, `on` is refused with a note, since incognito means no memory.
- The system prompt changes, which costs one re-prefill. That's acceptable, as it already is for effort.

### 5. The effort picker says what each level means

- `ui.PickEffort` gets one line per level from `chat.Describe` for the current model. On a non-thinking model that's `≈1536 tokens · temp 0.6`. On a thinking model it's `thinking off`, `budget 512` and so on. The title names the model.

### 6. `/settings`

- One huh form: Model (a select over local models with their fit marks), Effort (with descriptions), Temperature (the presets), Memory (on or off), Thinking display (auto or always).
- On submit, apply only the fields that changed, in this order: model, effort, temperature, memory, thinking. Each change goes through its command's code (`cmdModel`, `cmdEffort` and so on), so warnings and confirmations still appear. If one step fails or is cancelled, stop there and report what was applied.
- Esc changes nothing. Without a terminal, `/settings` prints the current values instead.

### 7. Status line

- Add context use after the memory field: `2.1k / 8k used`. It's the session's `lastTotal` (the server's prompt and completion tokens for the last reply) against `Caps.Context`. Before the first reply, it's an estimate of the system prompt and history, marked `≈`. The figure turns warning-colored above 75%, which is where `fit` trims.
- Plain mode (`--plain`, `NO_COLOR`, or output that isn't a terminal) still prints no status line, as today (`loop.go`, the line is only printed when `Term.Rich`). Plain mode serves screen readers and captured output, and a new line before every prompt would change both. (Designer's call.)

### Order

Ship each piece as its own commit with tests, in this order: 1 `/search`, 2 the suggestions spike and then the suggestions, 3 `/temp`, 4 `/memory on|off`, 5 the effort picker, 6 `/settings` (which needs 3–5), 7 the status line.

### Docs

- README: the commands table, a short paragraph on `/` suggestions, and `/search`.
- `docs/wiki/`: mention `/settings` on the start page.
- Re-record the demo so it shows `/` suggestions.
- CLAUDE.md: note the FTS table and the `Painter` ghost text.

## Left to the builder

- Function and file names, and how the command list and the registry share descriptions.
- The exact snippet length, and the colors for ghost text and the context warning.
- The test approach for ghost text: a unit test of the painter's output, plus the manual terminal and tmux check above.

## Prefixes that work today (decided: option b)

The new commands collide with prefixes that work today: `/t` runs `/think`, and `/se` runs `/sessions`. The owner chose to keep them working. When a prefix matches several commands and exactly one of them existed before this change, `Dispatch` runs that one. Otherwise the prefix is ambiguous, as today, so `/mod` still lists `/model` and `/models`. The new commands go at the end of the registry, and a test pins `/t` → `/think` and `/se` → `/sessions`. Ghost text follows the same rule, so `/se` shows `ssions  list past chats`, and `/sea` shows `/search`.

Rejected: (a) accept the break and list the choices; (c) pick names that don't collide, which is awkward for `/search` and limits future names.

## Roadmap: three ways to use burrow

The owner wants three versions. They are one binary on one engine (`chat`, `store`, `memory`, `hw`, `code`), with different front ends:

1. **Plain** (`--plain`, already exists): no colors and no status line.
2. **Inline+** (the default): this design.
3. **Full TUI** (`--tui`, later): full screen, with live panels. It gets its own design, and it changes the "never full-screen" rule to "never full-screen unless `--tui`". Bubble Tea is already in `go.sum` through huh.

The order is: this design, then "scale with the machine" once a graphics card is installed, then the TUI. Which version you use is your choice; the hardware sets the model defaults in all three. So new logic in this design goes in the engine (`store.Search`, the temperature in `chat`), where the TUI can reuse it, and the front end only draws it.
