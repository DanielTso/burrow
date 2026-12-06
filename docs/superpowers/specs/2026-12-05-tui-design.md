# burrow --tui: the full-screen trim (design)

Date: 2026-12-05. Status: the owner chose the feature list and asked to build it ("let's build it and I will take it for a drive"). The calls marked *(builder's call)* were made without asking.

## Why

The owner thinks of burrow's three ways to run it as trim levels of one car. Plain is the base model, Inline+ (the default) is the middle trim, and `--tui` is the top trim: everything the default does, plus extras that need the whole screen. It isn't meant to fix anything the default does badly.

## Goals

1. `burrow --tui` opens a full-screen app. Leaving it returns the terminal as it was.
2. **Nothing is left out:** every slash command, `/code`, saved chats, memory and its end-of-chat questions, and the hardware checks work the same as in the default. They run the same code.
3. The extras, as the owner chose them:
   - **Dashboard panel:** model, effort, temp and memory, a context gauge that fills while a reply streams, and tokens per second.
   - **Chats sidebar:** saved chats with search; Enter reopens one.
   - **Thinking pane:** a thinking model's reasoning streams beside the answer, and you can collapse it.
   - **Models panel:** local models with fit marks. `/pull` runs in the background with a progress bar there, so you can keep chatting.
   - **Machine panel:** live GPU and RAM use, plus which models are loaded.
   - **`/code` side by side:** the diff opens in its own scrollable pane before you answer.
   - **Scrollable history** with the mouse wheel and keys, plus Ctrl-Y to copy the last answer.

## Non-goals

- Changing the default or plain modes. Neither changes behavior.
- A config key for the TUI. It's a flag for now; a key can be added later without renaming anything.
- Themes or user-defined layouts.

## Anti-goals

- **Two copies of the logic.** The TUI never reimplements a command. It runs `repl.Dispatch` with its own pickers and output, the same way tests swap in fakes.
- **Losing the terminal.** A crash or a quit must restore the screen (Bubble Tea does this; we never write to the terminal behind its back).
- **A frozen screen.** Replies, commands and pulls run off the UI loop; the UI stays responsive and Ctrl-C always works.

## Constraints

- No new dependencies: Bubble Tea v2, Bubbles v2, Lip Gloss v2, huh v2 and Glamour v2 are already in go.mod.
- The CLAUDE.md rule "output is inline, never full-screen" becomes "never full-screen unless `--tui`".
- `--tui` needs a terminal on stdin and stdout; with `-p` or a pipe it's an error.
- The Windows CI must keep passing.

## Approaches considered

- **A. Drive `repl.App` from a new `internal/tui` package (chosen, builder's call).** App already writes through one `io.Writer`, asks through the `Pickers` interface and runs `/code` through `code.UI`. The TUI supplies its own writer and pickers. One worker goroutine runs commands and replies one at a time, so App's state is never touched by two goroutines.
- **B. Pull the engine out of `repl` into a UI-free package first.** Cleaner long term, but it moves ~1,500 lines before anything is drivable. Rejected for now; A doesn't make it harder later.
- **C. A separate TUI binary.** Two things to install and release. Rejected.

## Design

- **Package:** `internal/tui`. `tui.Run(a, start)` takes the App and the startup step (pick a model, start the session), so the startup picker and any fit warnings appear inside the TUI.
- **Worker:** jobs (a chat message, a command, the end-of-chat questions) run one at a time on a worker goroutine with a cancellable context. Ctrl-C cancels the running job; at an idle prompt it clears the input. Ctrl-D on an empty prompt, or `/exit`, runs the end-of-chat questions and quits.
- **Output:** App's `Term.Out` becomes a writer that forwards text to the UI loop. The transcript understands what commands print for an inline terminal: `\r` and `ESC[K` rewrite the current line (spinners, progress), cursor moves are dropped, colours are kept, and OSC 52 (`/copy`) becomes a clipboard command.
- **Pickers:** every picker is the same huh form as in the default, built by new `ui.*Form` constructors and shown as a centered modal. The worker waits for the answer. Esc cancels, as everywhere.
- **Replies:** the TUI streams `Session.Send` itself. Finished Markdown blocks render with Glamour, the unfinished one shows raw, as the default does. The notes after a reply (stopped, cut off, trimmed, save warning) come from one shared function, so both front ends say the same thing.
- **`/code`:** if the pickers can show a diff (`repl.DiffConfirmer`), `/code` hands the diff to them; the TUI shows it in a scrollable pane with apply/cancel.
- **`/memory` (editor):** App gains an `Exec` hook for programs that take over the terminal; the TUI suspends itself while the editor runs.
- **`/pull`:** intercepted by the TUI and run in the background, reporting into the models panel; when it finishes, the model list refreshes through the worker.
- **Layout** *(builder's call)*: chats sidebar on the left (28 columns), the transcript in the middle with the thinking pane under it and the input at the bottom, and the dashboard, machine and models panels on the right (34 columns). Below 110 columns the sidebars hide; Ctrl-B and Ctrl-P bring them back. Tab moves focus between the input, chats, transcript and models; in the input, Tab first completes a `/command`.
- **Keys** *(builder's call)*: Enter sends, Alt-Enter adds a line, Up/Down recall history at the prompt, Ctrl-T shows or hides thinking, Alt-T opens the temperature list (added after the first drive, at the owner's request), Ctrl-Y copies the last answer, PgUp/PgDn and the mouse wheel scroll, F1 shows the keys.

## Left to the builder

- Colors and panel borders, exact column widths, refresh intervals (machine: 2s).
- Tests: unit tests for the transcript writer, the layout, the reply rendering and the model's key handling, with fakes. A hand check in a real terminal and in tmux.
