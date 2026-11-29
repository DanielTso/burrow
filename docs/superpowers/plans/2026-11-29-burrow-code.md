# burrow `/code` — implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `/code <task> @file` fixes a small bug in a file the owner names. burrow sends the file and the task, gets SEARCH/REPLACE edits back, shows a coloured diff, writes on yes, runs a check command, allows up to 2 repair rounds, and `/undo` reverses the write.

**Architecture:** A new package `internal/code` holds everything that isn't terminal code:
- the workspace (`os.Root`), the edit parser and matcher, the prompt, the diff, the check command;
- `Runner`, which drives the steps in Go.

The model makes exactly one kind of move: a reply holding edit blocks. `internal/store` gets the step journal (also used for undo) and the check approvals. `internal/repl` wires in `/code`, `/undo` and `@path` completion.

**Tech stack:** Go 1.27, standard library and the existing dependencies only. The diff is hand-written (line LCS), with no new module.

**Spec:** `docs/superpowers/specs/2026-11-28-burrow-v1.1-and-code-design.md` §6 (with §2's anti-goals and §6.9's decisions). The v1.1 plan (`2026-11-28-burrow-v1.1-fixes.md`) is merged. Its `chat.EstimateTokens` (chars/3), `dmr.Usage{CachedTokens, FinishReason}` and window discovery (`a.Sess.Caps.Context`) are used here as they are.

## Global Constraints

- `CGO_ENABLED=0`. No new dependencies.
- Unit tests never need a real Model Runner. Fake `chat.Chatter` and use `t.TempDir()` workspaces.
- `go test ./...`, `go test -race ./...` and `go vet ./...` pass at the end of every task.
- **System prompt.** It is byte-identical on every request: no dates, paths, model names or per-run text. Target ≤ 600 tokens, hard limit 1,000.
- **Request settings.** Thinking off (`enable_thinking: false`), temperature 0.2, `max_tokens` 700 per step.
- **Limits.**
  - Files total ≤ 4,000 tokens by chars/3.
  - At most 3 `@paths`.
  - At most 2 miss retries and 2 repair rounds.
  - At most 5 model requests per task.
  - A 90 s stall timeout with no tokens.
  - The check runs for at most 2 minutes. Its output is cut to the last 60 lines and ≤ 1,500 tokens.
- **Never write without a yes.** Nothing is written before the owner answers `y` to `apply? [y/n]`.
- **Only the check runs.** The check command is the only thing burrow executes, as argv with no shell.
- **Stay inside the working directory.** All file access goes through `os.Root(cwd)`. Refuse `.git` paths, and refuse to run in `$HOME` or `/`.
- **Exact copy** (spec §6):
  - `apply? [y/n]`
  - `<name> is ~<n>k tokens; /code handles files up to ~4k. Split it or name a smaller file.`
  - `the check was already failing before this edit; not attempting repairs`
- One request at a time. No reflection or other model calls while a task runs.
- Commit messages end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Work on branch `code` off `main`.

## Deviations from the spec

- **§6.7 "uses the current model if it supports chat".** Model Runner reports no chat/embedding flag, and every model on this machine is a chat model. `/code` uses the current model. If the first request fails with an HTTP error, it prints that error and adds `— /model to pick another`.
- **§6.2 "integration test counts the system prompt with the server's `prompt_tokens`".** This is done in Task 3 against `ai/smollm2`. Its tokenizer differs from qwen's, so the unit test (chars/3 ≤ 1,000) is the real gate, and the integration number is logged.

## Review Focus

1. **CRLF files, or a model reply with trailing spaces or CRLF.** A SEARCH still matches, and the written file keeps its own line endings. Pinned in Task 2 (`TestApplyKeepsCRLF`, `TestApplyIgnoresTrailingSpaceInReply`).
2. **Odd `@path` forms:**
   - `./x.go`, `sub/../x.go`, an absolute path inside the working directory, `@x.go,` with trailing punctuation;
   - a symlink pointing outside the working directory.

   The first group resolves to the same file. The symlink is refused. Pinned in Task 1 (`TestWorkspacePathForms`, `TestWorkspaceRefusesEscapingSymlink`).
3. **A file with no trailing newline, and an edit on its last line.** The diff and the written file keep the missing newline. Pinned in Task 2 (`TestApplyLastLineNoNewline`) and Task 3 (`TestUnifiedNoNewlineAtEnd`).
4. **Ctrl-C at `apply?`, or during the check.**
   - Ctrl-C at `apply?`: nothing is written, and the step is recorded as not applied.
   - Ctrl-C during the check: the write stands, undo still works, and there are no repair rounds.

   Pinned in Task 6 (`TestCancelAtConfirmWritesNothing`, `TestCancelDuringCheckKeepsUndo`).
5. **`/undo` after the owner edited the file, or of a step that changed 2 files.**
   - If the file changed since burrow wrote it, `/undo` asks first.
   - A 2-file step restores both files, or neither.

   Pinned in Task 7 (`TestUndoAsksWhenFileChanged`, `TestUndoRestoresAllFilesOfStep`).

---

### Task 1: Workspace — the only way `/code` touches files

**Files:**
- Create: `internal/code/workspace.go`, `internal/code/workspace_test.go`

**Interfaces:**
- Produces:
  - `type Workspace struct` (unexported fields: `dir string`, `root *os.Root`).
  - `func OpenWorkspace(dir, home string) (*Workspace, error)`:
    - refuses `dir == home` or `dir == "/"`, both after `filepath.Clean` and `EvalSymlinks`, with `/code needs a project directory, not <dir>`;
    - otherwise calls `os.OpenRoot(dir)`.
  - `func (w *Workspace) Close() error`, `func (w *Workspace) Dir() string`.
  - `func (w *Workspace) Rel(p string) (string, error)`. This is the single path normaliser. It:
    - trims spaces and trailing `,.;:`;
    - makes an absolute path relative to `dir` (an error if outside);
    - cleans the path;
    - refuses `..`-escapes and any path component equal to `.git`;
    - refuses a directory or a missing file, with `no such file: <p>`.
  - `func (w *Workspace) Read(rel string) (string, error)` reads via `root.ReadFile`. A symlink escaping the root fails there; the message is `<rel> is outside this directory`.
  - `func (w *Workspace) WriteAtomic(rel, content string) error`:
    - writes `<rel>.burrow-tmp-<random>` in the same directory through the root, with the original file's mode;
    - then `root.Rename`s it over the file;
    - removes the temp file on any error.
  - `func SHA(s string) string` returns hex sha256, used for undo checks.

- [ ] **Step 1: Write the tests.**
  - `TestOpenWorkspaceRefusesHomeAndRoot`: `OpenWorkspace(home, home)` and `OpenWorkspace("/", home)` give errors containing `needs a project directory`.
  - `TestWorkspacePathForms`: in a temp dir with `a/x.go`:
    - `"./a/x.go"`, `"a/../a/x.go"`, `filepath.Join(dir, "a/x.go")` and `"a/x.go,"` all give `Rel == "a/x.go"`;
    - `"../x.go"` errors;
    - `".git/config"` errors (create the file first);
    - `"a"` errors (a directory).
  - `TestWorkspaceRefusesEscapingSymlink`: `link.go → /etc/hostname` (or a file in another temp dir). `Read("link.go")` returns an error containing `outside this directory`.
  - `TestWriteAtomicKeepsMode`: a file with mode 0o755 is rewritten. Its content is new, its mode is still 0o755, and no `*.burrow-tmp-*` file is left in the directory.
- [ ] **Step 2: Run `go test ./internal/code/`.** Expected: FAIL (undefined).
- [ ] **Step 3: Implement `workspace.go`.**
- [ ] **Step 4: Run `go test ./... && go test -race ./...`.** Expected: PASS.
- [ ] **Step 5: Commit.** Message: `feat(code): workspace confined to the working directory`.

### Task 2: Edit blocks — parse and apply

**Files:**
- Create: `internal/code/edits.go`, `internal/code/edits_test.go`

**Interfaces:**
- Produces:
  - `type Block struct{ Path, Search, Replace string }`.
  - `func Parse(reply string) []Block`. It is lenient:
    - tolerates code fences and prose around blocks;
    - the path is the last non-empty, non-fence line before `<<<<<<< SEARCH`, trimmed of spaces, backticks and `*`;
    - markers are matched after trimming spaces, and need at least 5 `<`, `=` or `>` characters;
    - an unterminated block is dropped.
  - `type Miss struct{ Block Block; Reason string; Closest string }`. Reasons:
    - `"no match"`;
    - `"matches N places"`;
    - `"not one of the files you were given"`;
    - `"whole-file replace is only allowed for files up to 40 lines"`.
  - `func Apply(files map[string]string, blocks []Block) (map[string]string, []Miss)`. It returns the new contents of the changed files only, or the misses. Any miss means nothing is applied, so the caller retries with all misses. Block paths are compared after the same trimming as `Rel` (exact string after `filepath.Clean`).
  - `func SameEdits(a, b []Block) bool` (used for the stop rule).
- Matching algorithm:
  1. Normalise for matching only. Split the file and SEARCH into lines, with `\r` stripped from line ends and trailing spaces/tabs stripped. Remember whether the file uses CRLF, and whether it ends with a newline.
  2. **Exact pass.** Find line windows equal to the SEARCH lines.
  3. **If there is no exact window,** compare with leading whitespace also removed.
  4. **Count the windows.** One window applies. More than one is `matches N places`. None is `no match`.
  5. **Re-indent on a fuzzy match.** Compute the indent delta between the first non-blank SEARCH line and the matched file line, and apply it to every REPLACE line: add the prefix, or remove it when present.
  6. **Rebuild the file** with its original line ending (`\r\n` or `\n`) and its original final-newline state.
  7. **Empty SEARCH** replaces the whole file, only when the file has ≤ 40 lines.
  8. **`Closest`:** the window of `len(search)` lines with the most lines equal to SEARCH lines after `strings.TrimSpace` (ties → first). Returned as text, at most 20 lines. Empty if no line overlaps.
  9. **Several blocks in one file** apply in order, each against the result of the previous one.

- [ ] **Step 1: Write the tests.**
  - `TestParseSingleBlock`: the §6.3 example, wrapped in a ```` ``` ```` fence with a prose line before. It gives 1 block with Path `internal/cart/total.go`, and Search and Replace without the trailing newline confusion (each ends in `\n`).
  - `TestParseTwoBlocksAndJunk`: two blocks for two paths with text between them → 2 blocks. An unterminated third block is dropped.
  - `TestApplyExact`: one 3-line function file and one block → the expected new content.
  - `TestApplyIndentFuzzy`: the file is indented with tabs, the SEARCH with 4 spaces. The match is found, and REPLACE comes out tab-indented.
  - `TestApplyAmbiguous`: a SEARCH line that occurs twice → one Miss with Reason `matches 2 places`, and a nil map.
  - `TestApplyMissHasClosest`: SEARCH differs in one token from a real line → `no match`, and Closest contains that real line.
  - `TestApplyUnknownPath`: a block for `other.go` → Miss `not one of the files you were given`.
  - `TestApplyWholeFile`: empty SEARCH on a 10-line file replaces it. On a 41-line file it is a Miss with the 40-lines reason.
  - `TestApplyKeepsCRLF`: a CRLF file with an LF-only reply → the output still has `\r\n` on every line (Review Focus 1).
  - `TestApplyIgnoresTrailingSpaceInReply`: SEARCH lines have trailing spaces the file lacks → it matches (Review Focus 1).
  - `TestApplyLastLineNoNewline`: a file without a final `\n`, with an edit on its last line → the output still has no final `\n` (Review Focus 3).
  - `TestSameEdits`: equal block lists → true; a different Replace → false.
- [ ] **Step 2: Run `go test ./internal/code/`.** Expected: FAIL.
- [ ] **Step 3: Implement `edits.go`.**
- [ ] **Step 4: Run `go test ./... && go test -race ./...`.** Expected: PASS.
- [ ] **Step 5: Commit.** Message: `feat(code): parse and apply SEARCH/REPLACE edits`.

### Task 3: Prompt, request and diff

**Files:**
- Create: `internal/code/prompt.go`, `internal/code/diff.go`, `internal/code/prompt_test.go`, `internal/code/diff_test.go`
- Modify: `test/integration_test.go` (system-prompt token count on the real server)

**Interfaces:**
- Produces:
  - `const SystemPrompt`. Your wording, within budget. It must cover:
    - the job: fix the described problem with the smallest edit that does it, and don't touch unrelated code;
    - the exact block format (path line, `<<<<<<< SEARCH`, `=======`, `>>>>>>> REPLACE`);
    - copying SEARCH lines exactly from the file, with enough lines to be unique;
    - one block per change, and only the given paths;
    - empty SEARCH only for rewriting a small file;
    - reply with the blocks and at most one short line of explanation.

    Include one tiny example using a made-up path (`pkg/example.go`).
  - `type File struct{ Path, Content string }`.
  - `func UserMessage(files []File, task string) string`. For each file: a line with `Path`, then a fence with the Go-style language tag taken from the extension (empty if unknown), then the content, then the closing fence. Then a blank line and `Task: <task>`. Files come first. No line numbers.
  - `func MissMessage(misses []Miss) string`. For each miss: path, reason, the SEARCH it tried, and `Closest` lines when non-empty. Ends with `Reply with corrected blocks for these only.`
  - `const NoBlocksMessage`. One reminder of the format: `Reply only with SEARCH/REPLACE blocks in the format shown.` plus the 5-line skeleton.
  - `func RepairMessage(checkOutput string) string` = `Your edit was applied. The check failed:\n` + fenced output + `\nFix it with SEARCH/REPLACE blocks against the files above.`
  - `func TrimCheckOutput(s string) string`: the last 60 lines, then the last 4,500 characters (1,500 tokens by chars/3).
  - `func Request(model string, msgs []dmr.Message) dmr.ChatRequest`: thinking off, temperature 0.2, `MaxTokens` 700, the system prompt prepended.
  - `func Unified(path, before, after string) string`. A unified diff with `--- a/<path>` / `+++ b/<path>`, `@@` hunks and 3 lines of context, using a line LCS (O(n·m) is fine: files are ≤ 4k tokens). When a side lacks a final newline, print `\ No newline at end of file`. An empty result means no change.

- [ ] **Step 1: Write the tests.**
  - `TestSystemPromptBudget`: `chat.EstimateTokens(SystemPrompt) <= 1000`. `t.Logf` the value. If it is over 600, the test logs `over the 600 target` but does not fail.
  - `TestSystemPromptIsFixed`: SystemPrompt contains no `%`, no digit run that looks like a date (`20\d\d-`), and no `burrow`/`qwen`/`/home`. `Request("a", nil)` and `Request("b", nil)` have byte-identical system messages.
  - `TestUserMessageOrderAndNoLineNumbers`: two files, then the task. The index of each file's content is less than the index of `Task:`, and no line starts with a digit followed by `:` or `|` unless the file had it.
  - `TestRequestSettings`: `ChatTemplateKwargs["enable_thinking"] == false`, `*Temperature == 0.2`, `MaxTokens == 700`, `Messages[0].Role == "system"`.
  - `TestTrimCheckOutput`: 200 numbered lines → starts at line 141; 10 lines of 1,000 chars each → ≤ 4,500 chars, ending with the last line.
  - `TestUnifiedOneLineChange`: the §6.1 example shows one `-` line and one `+` line, `@@` headers, and 3 context lines each side where available.
  - `TestUnifiedNoNewlineAtEnd`: Review Focus 3.
  - `TestUnifiedNoChange`: same text → `""`.
- [ ] **Step 2: Write `TestRealSystemPromptTokens` in `test/integration_test.go`.** Send `code.Request(model, [user "hi"])` to `ai/smollm2`, then `u.PromptTokens - (tokens for "hi" ≈ 10) <= 1000`, and log the number.
- [ ] **Step 3: Run `go test ./internal/code/`.** Expected: FAIL.
- [ ] **Step 4: Implement.**
- [ ] **Step 5: Run `go test ./... && go test -race ./... && make integration`.** Expected: PASS. Note the logged token counts in the commit body.
- [ ] **Step 6: Commit.** Message: `feat(code): fixed system prompt, request shape and unified diff`.

### Task 4: Check command

**Files:**
- Create: `internal/code/check.go`, `internal/code/check_test.go`
- Modify: `internal/config/config.go` (+ `CodeConfig`), `internal/config/config_test.go`

**Interfaces:**
- Produces:
  - Config: `Code CodeConfig \`toml:"code"\``, with `type CodeConfig struct{ Check string \`toml:"check"\` }`.
  - `func CheckArgv(configured, dir string) ([]string, error)`:
    - with `configured` set: `strings.Fields`. It errors with `check must be a plain command (no shell): <c>` if any field contains one of `| & ; < > $ \` ( ) " '`, or `*`;
    - unset: `["go","build","./..."]` if `dir/go.mod` exists, else nil (no check).
  - `type CheckResult struct{ OK bool; Output string; Err error }`. `Err` is set only when the command couldn't run (not found, timeout, cancelled). Output is `TrimCheckOutput` of combined stdout+stderr.
  - `func RunCheck(ctx context.Context, argv []string, dir string) CheckResult` uses `exec.CommandContext` with a 2-minute timeout, `Dir = dir`, and the environment inherited.

- [ ] **Step 1: Write the tests.**
  - `TestCheckArgvDefaultGoMod`: a temp dir with `go.mod` → `go build ./...`; without it → nil.
  - `TestCheckArgvRefusesShell`: `"go build ./... | tee x"` and `"make && rm -rf /"` error with `no shell`. `"make test"` → `[make test]`.
  - `TestRunCheckOKAndFail`: `[]string{"true"}` → OK. `[]string{"false"}` → !OK with Err nil. `[]string{"no-such-binary-xyz"}` → Err != nil.
  - `TestRunCheckCancel`: `[]string{"sleep","30"}` with a ctx cancelled after 100 ms returns within 2 s, with Err != nil.
  - `TestConfigCodeCheck`: TOML `[code]\ncheck = "make test"` loads into `c.Code.Check` with no unknown-key warning.
- [ ] **Step 2: Run the tests.** Expected: FAIL.
- [ ] **Step 3: Implement.** Add the `[code]` example to README's config block: `check = "go build ./..."   # what /code runs after an edit`.
- [ ] **Step 4: Run `go test ./... && go test -race ./...`.** Expected: PASS.
- [ ] **Step 5: Commit.** Message: `feat(code): check command without a shell`.

### Task 5: Step journal and check approvals

**Files:**
- Modify: `internal/store/store.go` (migration 2 + methods), `internal/store/store_test.go`
- Create: `internal/code/journal.go` (interface + in-memory implementation), `internal/code/journal_test.go`

**Interfaces:**
- Produces in `store`:
  - `type FileChange struct{ Path, Before, AfterSHA string }`.
  - `type CodeStep struct`:
    - `ID int64`, `Dir, Task, Model, Edits string` (the raw reply blocks);
    - `Files []FileChange` (empty when not applied);
    - `Applied bool`, `CheckOK *bool`, `CheckOutput string`;
    - `PromptTokens, CachedTokens, CompletionTokens int`, `Millis int64`;
    - `Undone bool`, `Created time.Time`.
  - Migration 2 (append to `migrations`):
    - `code_steps`: id, dir, task, model, edits, applied, check_ok (NULL when no check), check_output, the token columns, millis, undone, created_at;
    - `code_files` (step_id REFERENCES code_steps, path, before, after_sha);
    - `check_approvals` (dir TEXT, argv TEXT, approved INTEGER, PRIMARY KEY(dir, argv));
    - an index `code_steps_dir` on (dir, id).
  - `func (s *Store) SaveStep(st CodeStep) (int64, error)` inserts the step and its files in one transaction.
  - `func (s *Store) LastApplied(dir string) (CodeStep, bool, error)`: the newest step with `applied=1 AND undone=0` in dir, with its files.
  - `func (s *Store) MarkUndone(id int64) error`.
  - `func (s *Store) CheckApproval(dir, argv string) (approved, known bool, err error)` and `func (s *Store) SetCheckApproval(dir, argv string, approved bool) error`.
- Produces in `code`:
  - `type Journal interface`, with the 5 methods above, using the `store` types.
  - `func NewMemJournal() Journal`: the same behaviour in memory (mutex-guarded), for incognito (§6.9 item 6).

- [ ] **Step 1: Write the tests.**
  - `TestMigrationKeepsOldData`:
    - create a store and add a chat message;
    - reopen with the new code;
    - `PRAGMA user_version == 2`, and the message is still there.
  - `TestJournalStack`, run against both `*store.Store` and `NewMemJournal()` via a table:
    - save applied steps A then B in dir `/p`, and an applied step C in dir `/q`;
    - `LastApplied("/p")` is B; after `MarkUndone(B)` it is A; after `MarkUndone(A)` it is not found;
    - `LastApplied("/q")` is C;
    - a step saved with `Applied: false` is never returned.
  - `TestStepFilesRoundTrip`: 2 FileChanges come back in order with Before intact (include a CRLF and a non-ASCII line).
  - `TestCheckApproval`: unknown, then set true → approved and known. The same dir with a different argv is unknown.
- [ ] **Step 2: Run `go test ./internal/store/ ./internal/code/`.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run `go test ./... && go test -race ./...`.** Expected: PASS.
- [ ] **Step 5: Commit.** Message: `feat(code): step journal for /undo, check approvals`.

### Task 6: Runner — the steps, driven by Go

**Files:**
- Create: `internal/code/runner.go`, `internal/code/runner_test.go`

**Interfaces:**
- Consumes: Tasks 1–5.
- Produces:
  - `type UI interface`:
    - `Status(line string)` — a dim progress line;
    - `Writing() (stop func())` — the "writing…" spinner;
    - `ConfirmDiff(diff string) (bool, error)` — prints the coloured diff and `apply? [y/n]`; a ctx-cancel shows as an error;
    - `Say(line string)` — one-line results.
  - `type Runner struct`:
    - `Chat chat.Chatter`, `Model string`, `Window int`;
    - `WS *Workspace`, `Check []string` (nil = no check), `Journal Journal`, `UI UI`;
    - `Stall time.Duration` (0 → 90 s), `Now func() time.Time` (nil → `time.Now`).
  - `type Result struct`:
    - `Applied bool`, `Changed []string`;
    - `CheckOK *bool`, `Stop string` (why it stopped, "" on success);
    - `Requests int`, `PromptTokens, CachedTokens int`, `Elapsed time.Duration`.
  - `func (r *Runner) Run(ctx context.Context, task string, paths []string) (Result, error)`. An error is returned only for refusals before any request (size, fit, bad path, `> 3` paths, no paths) and for transport errors. Everything else goes in `Result.Stop`.
- The steps (spec §6.4 and §6.9):
  1. **Before any request.** Resolve each path with `WS.Rel` and read it.
     - Size: refuse when the total `EstimateTokens` of the contents is over 4,000, using the Global Constraints copy for the largest file and naming it.
     - Fit: refuse when `EstimateTokens(SystemPrompt+user) + 700 + 300 + 64 > Window`, with `needs ~N tokens; <model>'s context is W`.
  2. **Start the baseline check.** If `Check != nil`, run it once in a goroutine on the untouched files. Its result is read only when a post-edit check fails.
  3. **Send the request** (`Request(Model, [user])`) under a stall watchdog. A child ctx is cancelled if no delta arrives for `Stall`; the watchdog resets on each delta. Accumulate content.
     - A stall gives `Stop = "no tokens for 90s; stopped"`.
     - `UI.Status` beforehand shows `<short model> · <file> (<n> lines) · ~<k>k in · writing…`.
  4. **Parse.** With no blocks, append the assistant reply and `NoBlocksMessage` to the same conversation and retry once. Still none → `Stop = "the model didn't reply with edits"`.
  5. **Apply** (in memory).
     - On misses: append the assistant reply plus `MissMessage`, and retry. At most 2 miss retries, then `Stop = "edits didn't match the file (N tries)"`.
     - Merge the corrected blocks with the ones that applied (the retry asks "for these only").
  6. **Stop on a repeat.** If the edit set is identical to a previous one in this task (`SameEdits`), stop: `Stop = "the model repeated the same edit; stopped"`.
  7. **Confirm.** `UI.ConfirmDiff(concatenated Unified for each changed file)`.
     - On `n`: `SaveStep(Applied:false)` and `Stop = "discarded"`.
     - On an error or cancel: also save not-applied, and return `ctx.Err()`-style `Stop = "cancelled"`.
  8. **On yes.** `WriteAtomic` each changed file. If one fails, restore the already written ones from memory and stop with the error. Then `SaveStep` with `Files` (Before plus `SHA(after)`) and `Applied: true`.
  9. **Run the check** (if any) with the parent ctx.
     - OK → done.
     - Cancelled → `Stop = "check cancelled"`. The write stands and undo works (Review Focus 4).
     - Failed → compare with the baseline. If the baseline also failed and the `Output`s are equal after trimming → `Stop = "the check was already failing before this edit; not attempting repairs"`.
     - Otherwise repair.
  10. **Repair (at most 2 rounds).** Build a **fresh** conversation: `[user: UserMessage(current files, task) + "\n\n" + RepairMessage(output)]`. Go back to step 3 (with misses again allowed up to the remaining request budget). Each repair is its own diff, confirm, write and journal step.
  11. **Request budget.** At most 5 model requests in total. When the budget runs out → `Stop = "stopped after 5 model requests"`.
  12. **Summary.** `UI.Say` one line:
      - on success: `✓ applied · <check> ok · <s>s · <prompt>k in (<cached> cached)`;
      - otherwise: `<Stop> · <s>s`.

      Token counts come from `dmr.Usage`, summed.

- [ ] **Step 1: Write the tests** with a scripted fake Chatter (a list of replies, each with Usage; it records requests and the ctx) and a fake UI (scripted confirms; records diffs and lines). Use a temp workspace with `go.mod`-less files, and `Check` as `[]string{"sh","-c",…}`. Build the check argv in the test, not via CheckArgv, so the tests control pass and fail.
  - `TestRunHappyPath`: 1 reply with a correct block, confirm yes, check `true` → the file changed, `Applied`, `Requests == 1`, the journal has 1 applied step whose `Before` is the original, and the summary starts with `✓ applied`.
  - `TestRunNoBlocksRetriesOnce`: reply 1 is prose, reply 2 has a block → `Requests == 2`. Request 2's messages are `[system, user, assistant(prose), user(NoBlocksMessage)]`, with the same prefix as request 1.
  - `TestRunMissRetrySendsClosest`: reply 1 has a near-miss SEARCH → request 2's last message contains the real line, and the result is applied.
  - `TestRunMissGivesUpAfterTwo`: 3 missing replies → `Requests == 3` and Stop has `didn't match`. Nothing is written.
  - `TestRunDiscardWritesNothing`: confirm no → the file is unchanged, and the journal step has `Applied:false`.
  - `TestCancelAtConfirmWritesNothing`: the UI returns `context.Canceled` → the file is unchanged, and Stop is `cancelled` (Review Focus 4).
  - `TestRunRepairIsFreshRequest`: the check fails once (it reads a marker file that the second edit fixes), so 2 replies. Request 2 has exactly 2 messages (system, user). Its user message contains the **edited** file content and `Your edit was applied. The check failed:`. 2 journal steps.
  - `TestRunAlreadyFailingCheckStops`: the check always prints the same failure → after the edit, Stop is the exact copy, and `Requests == 1`.
  - `TestRunRepeatStops`: the check always fails differently, but the model returns the same block twice → Stop is `repeated`.
  - `TestRunRequestBudget`: the check fails with new output after every edit. The replies are, in order: miss, valid edit, miss, valid edit, miss. The result is exactly 5 requests and `Stop == "stopped after 5 model requests"`. A 6th scripted reply is never requested.
  - `TestRunStallTimeout`: `Stall = 100ms`, and the fake blocks until ctx is done → Stop contains `no tokens`, within 1 s.
  - `TestRunRefusesBigFile`: a 13,000-char file → an error with the exact copy, `~4k`, and the file's name, and 0 requests.
  - `TestRunRefusesWhenWindowTooSmall`: `Window = 1500` with a 2,000-char file → an error containing `context is 1500`.
  - `TestCancelDuringCheckKeepsUndo`: the check is `sleep 30`, and ctx is cancelled 200 ms after confirm → the file is written, the journal has an applied step, and Stop is `check cancelled` (Review Focus 4).
  - `TestRunTwoFiles`: blocks for 2 of 2 given paths → one confirm whose diff holds both files, and one journal step with 2 FileChanges.
- [ ] **Step 2: Run `go test -race ./internal/code/`.** Expected: FAIL.
- [ ] **Step 3: Implement `runner.go`.**
- [ ] **Step 4: Run `go test ./... && go test -race ./...`.** Expected: PASS.
- [ ] **Step 5: Commit.** Message: `feat(code): runner — edits, confirm, check, repairs, stop rules`.

### Task 7: `/code` and `/undo` in the REPL

**Files:**
- Create: `internal/repl/code.go`, `internal/repl/code_test.go`
- Modify:
  - `internal/repl/commands.go` (Registry: `{"code", "<task> @file", "fix a bug in the named file(s)", cmdCode}`, `{"undo", "", "undo the last /code change", cmdUndo}`);
  - `internal/repl/loop.go` (completer: `@` paths);
  - `Dockerfile` (`ENV BURROW_DOCKER=1`);
  - README (a `/code` section).

**Interfaces:**
- Consumes: `code.Runner`, `code.UI`, `code.Journal`, `code.CheckArgv`, `store` approvals.
- Produces:
  - **Arguments.** `func parseCodeArgs(args string) (task string, paths []string)`. Words starting with `@` are paths (the `@` is dropped); the rest, joined by single spaces, is the task.
  - **`cmdCode`:**
    - Usage errors: no `@path` → `usage: /code <what to fix> @file [@file…]`; more than 3 → `/code takes up to 3 files`; an empty task → the same usage.
    - In Docker, when `a.Getenv("BURROW_DOCKER") == "1"`: `/code needs the installed burrow binary; it isn't available in the Docker image`.
    - **Workspace and journal.** `code.OpenWorkspace(a.Cwd or os.Getwd(), home)`. The journal is `a.Store`, or for an incognito session an App-held `code.NewMemJournal()` created once per session.
    - **Check approval:** compute `CheckArgv(a.Cfg.Code.Check, dir)`. If non-nil and not known for (dir, joined argv), ask `Pickers.Confirm("run `<argv>` after each /code edit in <dir>?")` and remember the answer: the store, or memory when incognito. Declined → `Check = nil`.
    - **Runner:** built with `a.Chat`, `a.Sess.Model`, `a.Sess.Caps.Context`, and a `replUI`.
    - **replUI:** `Status`/`Say` use `a.dimln`/`a.okln`. `Writing` is `ui.Spinner(a.Term, …)`. `ConfirmDiff` prints the diff with `-` lines red, `+` lines green and `@@` lines dim (plain when not rich), then asks `Pickers.Confirm("apply?")`. If the real picker doesn't already show a yes/no hint, make the label `apply? [y/n]`.
  - **`cmdUndo`:**
    - The journal's `LastApplied(dir)`; none → `nothing to undo here`.
    - For each file: if `SHA(current) != AfterSHA`, ask `Pickers.Confirm("<path> changed since /code wrote it; undo anyway?")` once for the step. No → stop and write nothing.
    - Restore every file with `WriteAtomic(Before)`. If any write fails, re-write the already-restored ones with their current content (kept in memory) and return the error.
    - `MarkUndone`, then print `✓ restored <paths>`.
  - **Completer.** After `/code `, when the word starts with `@`, complete paths relative to the working directory: one directory level, a `/` suffix for directories, skipping `.git` and dot-files unless the prefix starts with `.`.
- [ ] **Step 1: Write the tests.** Use `newAppWith` from v1.1; set `a.Cwd` to a temp project dir with `go.mod`-less files, and a scripted fakeChat reply holding a block.
  - `TestCodeUsage`: `/code fix it` (no @) → the usage error. 4 `@` files → `up to 3 files`.
  - `TestCodeRefusesInDocker`: Getenv `BURROW_DOCKER=1` → that message. No request is made.
  - `TestCodeAppliesAndUndo`:
    - `/code make it return 2 @x.go` with confirm yes → the file changed, and the output contains `✓ applied`;
    - `/undo` → the original is restored, and the output contains `restored x.go`;
    - a second `/undo` → `nothing to undo here`.
  - `TestCodeIncognitoUsesMemory`: an incognito session; after `/code` and yes, the store has 0 code steps and `/undo` still restores.
  - `TestUndoAsksWhenFileChanged`: after an applied `/code`, overwrite the file. `/undo` with confirm false leaves the overwritten content and doesn't mark the step undone. With confirm true, it restores (Review Focus 5).
  - `TestUndoRestoresAllFilesOfStep`: a 2-file step → both are restored (Review Focus 5).
  - `TestCheckApprovalAskedOnce`: a project with `go.mod` and Cfg check `true`. The first `/code` asks (fakePickers records `asked`); the second doesn't.
  - `TestCompleterAtPaths`: in a dir with `cmd/` and `main.go`, `/code fix @ma` completes `in.go`, and `@cm` completes `d/`.
  - `TestParseCodeArgs`: `"fix @a.go the thing @b.go"` → task `fix the thing`, paths `[a.go b.go]`.
- [ ] **Step 2: Run `go test ./internal/repl/`.** Expected: FAIL.
- [ ] **Step 3: Implement.** README: a short `/code` section with the §6.1 example, the limits (one file normally, up to 3, ~4k tokens), `/undo`, the `[code] check` key, the model advice (qwen3-4b-instruct-2507 by default; granite-4.0-micro for speed; not granite-h-tiny) and "not in the Docker image".
- [ ] **Step 4: Run `go test ./... && go test -race ./... && go vet ./...`.** Expected: PASS.
- [ ] **Step 5: Real smoke test** on this machine (read-only for model settings; never configure):
  - In a scratch copy of a small Go project, run `burrow -m qwen3`, then `/code <description> @<file>` and answer y. Expected: a diff, `✓ applied · go build ./... ok`.
  - Then `/undo`. Expected: restored.
  - `docker model configure show ai/qwen3:4b-instruct-2507` still shows 32768.
- [ ] **Step 6: Commit.** Message: `feat: /code and /undo`.

### Task 8: Measure it — 10 planted bugs (spec §6.8, §6.9 item 2)

The measurement follows pstack's *explain-the-number* and *benchmark-checklist*:
- write the decision down before running;
- count errors;
- confirm the work happened;
- name the limiter;
- keep the run count and spread with every number.

**Files:**
- Create: `test/codebench/bench_test.go` (build tag `codebench`), `test/codebench/bugs.go` (the bug table), `Makefile` target `code-bench`, `docs/code-results.md`

**Interfaces:**
- Consumes: `code.Runner` with a real `dmr.Client`, an auto-yes UI that records diffs, and `code.NewMemJournal()`.
- The harness, which does all of the following:
  - **Pre-flight:**
    - print `uptime` and `nproc`;
    - list the two models' IDs;
    - read each model's window with `ContextSize` (never configure);
    - skip a model that isn't pulled.
  - **Copy, don't touch:** for each run, copy the repo's tracked files (`git ls-files`) into a fresh temp dir. The real checkout is never modified.
  - **Plant the bug and prove it took effect:**
    - apply the bug's mutation (an exact string replace that must match exactly once, or the harness fails);
    - the bug's judge test (`go test ./<pkg>/ -run <Test>`) must **fail** after planting and **pass** before planting.

    A bug whose judge doesn't flip is a harness error, not a data point (checklist question 7).
  - **Run `/code`.** Use the bug's one-line description and its file, with `Check = go build ./...` (what the owner gets by default).
  - **Judge.** Run the judge test again. Success = the judge passes **and** `Result.Applied`.
  - **Warm-up.** Send one untimed warm-up request per model first, so the 2–9 s load isn't charged to bug 1. Also record the first timed run's time separately.
  - **Interleaving.** Order the runs bug1·qwen, bug1·granite, bug2·qwen…, so drift and caching favour neither model.
  - **Record per run:**
    - model, bug, success, Stop, Requests;
    - PromptTokens, CachedTokens, completion tokens;
    - generation tok/s (`dmr.Usage.GenPerSec`, the last request);
    - wall seconds, check seconds, and an error column (transport errors and harness failures are counted, never dropped).

    Write a TSV to `$BENCH_OUT` (default: a temp file whose path is printed).
- **The 10 bugs.** Each is in a different file of this repo, is caught by an existing unit test, and can be described in one line. Each file must be ≤ 4k tokens (the harness asserts this). Starting list; swap any entry whose file is too big or whose judge doesn't flip, and note the swap in the results note:
  1. `internal/chat/names.go`, `ShortName` keeps the namespace: "ShortName should drop everything up to the last slash". Judge: `TestShortNameAndNormalize`.
  2. `internal/chat/effort.go`, `ParseEffort` rejects "medium": "ParseEffort should accept medium as med". Judge: the effort parse test.
  3. `internal/chat/caps.go`, `ParseParams` forgets the M→B division: "ParseParams should turn 361.82 M into 0.36 billion". Judge: the caps test using smollm2.
  4. `internal/ui/blocks.go`, a closing fence isn't recognised with indentation: "SplitBlocks should end a fence indented up to 3 spaces". Judge: `TestSplitBlocksTildeAndIndentedFence`.
  5. `internal/ui/widgets.go`, `ProgressLine` divides by zero when total is 0: "ProgressLine must not print NaN when total is 0". Judge: `TestProgressLine`.
  6. `internal/export/markdown.go`, `Slug` doesn't cap at 50 characters: "Slug should cut titles to 50 characters". Judge: the slug test.
  7. `internal/memory/memory.go`, the over-cap check uses `/3` instead of `/4`: "the memory size check should count characters/4". Judge: the memory load test.
  8. `internal/config/config.go`, `BURROW_HOME` is ignored for the DB path: "the DB should live under BURROW_HOME when it is set". Judge: the paths test.
  9. `internal/code/edits.go`, `SameEdits` compares Search only: "SameEdits should also compare Replace". Judge: `TestSameEdits`.
  10. `internal/store/store.go`, `Sessions(limit)` ignores the limit: "Sessions should return at most limit rows". Judge: the store sessions test.
- [ ] **Step 1: Write the decision first.** Put it at the top of `docs/code-results.md`, before any run, verbatim in spirit:
  - "If qwen3-instruct fixes ≥ 7/10, the prompt is good enough and approach B can be evaluated next.
  - Below 7/10: tune the prompt first (spec §6.9 item 2).
  - The 45 s target is reported, not gated.
  - If the two models' success counts differ by ≤ 1, call them indistinguishable on this run count."
- [ ] **Step 2: Write the harness.** Then run `make code-bench BUGS=1` (one bug, both models) to check the harness itself. Expected:
  - the judge flips on planting;
  - the TSV has 2 rows with non-zero PromptTokens;
  - the real checkout's `git status` is clean.
- [ ] **Step 3: Run the full set:** `make code-bench` (20 runs). If qwen's score is 6, 7 or 8 (near the bar), run qwen's 10 once more and report both runs (checklist question 5).
- [ ] **Step 4: Explain the numbers** in `docs/code-results.md`:
  - **Verdict first:** qwen N/10, granite M/10; median and range of wall time per model; how many runs were under 45 s.
  - **Limiter:** for a typical run, the time split into prompt processing (`(PromptTokens − CachedTokens) / prompt tok/s`, using §3's measured rates or the timings), generation (`completion tokens / GenPerSec`) and the check. Say which dominates.
  - **What else the number could be measuring,** each ruled in or out with the TSV:
    - model load on the first run (warm-up row vs. the first timed row);
    - cache hits on retries (CachedTokens > 0 on request 2);
    - failures that were fast (a Stop of `didn't reply with edits` is quick and not a success);
    - check time.
  - **Errors:** the count of harness or transport errors (must be 0, or listed).
  - **Per-bug table:** bug, qwen ✓/✗ (s, requests), granite ✓/✗ (s, requests), and the Stop reason for each failure.
  - **Recommendation:** prompt changes or "evaluate approach B", from the Step 1 decision. If any swap was made in the bug list, say so.
  - Keep the TSV as `docs/code-results.tsv`.
- [ ] **Step 5: Verify** that `docker model configure show ai/qwen3:4b-instruct-2507` still shows 32768 and that `git status` shows only the new docs and harness files.
- [ ] **Step 6: Commit.** Message: `docs: /code results on 10 planted bugs`.
