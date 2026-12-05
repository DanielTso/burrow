# burrow

A small terminal chat for models served by **Docker Model Runner** (DMR). It's one static Go binary that talks only to your local Model Runner. Every chat is saved, it remembers what you approve about you, and it exports to Markdown.

![burrow demo: a quick question, /effort, then /code suggesting the file, fixing a bug in it and running go build](docs/demo/demo.gif)

```
qwen3:4b · thinking · budget 2048 · memory on · ~/proj
› how do I find the biggest files here?
▸ thought for 3s — /think to view
Use du:
    du -ah . | sort -rh | head -20
```

## Install

```sh
make install          # builds ./burrow and copies it to ~/.local/bin
burrow                # pick a model, start chatting
burrow -m ai/smollm2 -p "say hi"            # one answer, then exit
cat notes.txt | burrow -m ai/qwen3:4b -p "summarize"
```

You need Docker Model Runner running (`docker model status`) and at least one model (`docker model pull ai/qwen3:4b`, or `/pull` inside burrow).

Short names work everywhere: `-m qwen3` finds `docker.io/ai/qwen3:4b-instruct-2507`, and a name without a tag picks `:latest`. If a short name fits more than one model, burrow lists them and asks you to say which.

## Commands

| Command | Does |
|---|---|
| `/model [name]` | switch model (picker if no name); the chat carries over |
| `/models` | list local models |
| `/pull <ref>` | download or update a model, with progress |
| `/rm <ref>` | delete a local model (asks first) |
| `/effort off\|low\|med\|high` | how hard the model works (see below) |
| `/new`, `/sessions`, `/resume [id]` | new chat, list past chats, continue one |
| `/export [last\|<id>] [path]` | save a chat (or just the last answer) as Markdown |
| `/remember <text>`, `/forget`, `/memory` | manage what burrow knows about you |
| `/reflect` | suggest things to remember from this chat now |
| `/system [text\|clear]` | extra instructions for this chat |
| `/think [always\|auto]` | show the last reasoning, or stream it live |
| `/copy` | copy the last answer (through your terminal, works over SSH) |
| `/incognito` | a chat that isn't saved and doesn't use memory |
| `/code <what to fix> [@file]`, `/undo` | fix something small in a file you name or pick (see below) |
| `/help`, `/exit` | |

Commands accept unique prefixes (`/exp` = `/export`). Tab completes commands, model names and session ids. Ctrl-C stops a reply without quitting; Ctrl-D quits. Type `"""` on its own line to start and end multi-line input.

## Fixing code

`/code` asks the current model for a small edit to files you name, shows the diff, and writes only when you say yes:

```
› /code the total is off by one when the list is empty @internal/cart/total.go
  qwen3:4b-instruct-2507 · internal/cart/total.go (180 lines) · ~2.4k in · writing…
  --- a/internal/cart/total.go
  +++ b/internal/cart/total.go
  -	for i := 1; i < len(items); i++ {
  +	for i := 0; i < len(items); i++ {
  apply? [y/n] y
  ✓ applied · go build ./... ok · 41s · 2.4k in (0 cached)
› /undo
  ✓ restored internal/cart/total.go
```

- Name one file normally, up to 3, about 4k tokens in all (roughly 300–400 lines of Go). Tab completes paths after `@`.
- Leave out `@file` and burrow lists the 3 files whose words best match your task, so you can pick one. This needs no model call. It guesses best when your task uses names from the code (`Total skips the first item`), and skips tests, docs, and hidden and vendor folders.
- After a write, burrow runs a check, `go build ./...` when there's a `go.mod` or `[code] check` from the config. It runs without a shell, and burrow asks once per directory before running it. If the check fails, the model gets up to 2 tries to repair it. If the check was already failing before the edit, burrow stops instead.
- `/undo` puts back the files of the last applied edit in this directory, then the one before, even after a restart. It asks first if you changed a file since.
- burrow only touches files inside the directory you started it in, never `.git`, and it won't run `/code` in your home directory.
- Models: use `qwen3:4b-instruct-2507`, which fixed 7 of 10 planted bugs in the [benchmark](docs/code-results.md). `granite-4.0-micro` fixed none, because it doesn't follow the edit format. `granite-4.0-h-tiny` isn't recommended for this either.
- `/code` is not available in the Docker image (it can't see your files).

## Effort

Local models have no single effort knob, so its meaning depends on the model:

- **Thinking models (Qwen3):** `off` turns thinking off; `low` / `med` / `high` think with a budget of 512 / 2048 / unlimited tokens. Changing the budget makes Model Runner reload the model.
- **Other models:** effort sets answer length and creativity: `low` ≈512 tokens at temperature 0.3, `med` ≈1536 at 0.6, `high` ≈4096 at 0.8.

The status line always shows what the current effort means.

## Memory

`USER.md` is a short Markdown list of facts about you, sent to the model at the start of every chat. You add facts with `/remember`, or edit the file with `/memory`. When a chat ends, burrow can suggest up to 3 new facts and asks you yes / no / edit for each one. Nothing is saved without your OK. Suggestions only come from models of 3B parameters or more, because tiny models suggest junk. Set `memory.reflect_model` to always use a particular model.

## Files

| What | Where |
|---|---|
| config | `~/.config/burrow/config.toml` (optional) |
| memory | `~/.config/burrow/memory/USER.md` |
| chats | `~/.local/share/burrow/burrow.db` (SQLite) |
| exports | `~/burrow/exports/` |

If `BURROW_HOME` is set, all of these live under it. Example `config.toml`:

```toml
version = 1
model = "ai/qwen3:4b"      # skip the picker
effort = "med"
# context = 16384           # optional; see below
render = "rich"            # or "plain"

[memory]
enabled = true
reflect = true
reflect_model = ""         # e.g. "ai/qwen3:8B"

[code]
check = "go build ./..."   # what /code runs after an edit

[models."ai/mistral"]      # correct burrow's guesses about a model (no tag = every tag)
context = 16384
```

**Context window.** By default burrow uses whatever context size Model Runner already has for the model (`docker model configure show <model>`). If it has none, burrow sets 8192: without a size, llama.cpp makes its cache as big as the GPU's free memory allows, which on a shared-memory GPU can leave the desktop without enough and crash it. Set `context` (for all models, or per model under `[models."…"]`) to make burrow apply a different size. If another app is using the model, burrow leaves it as it is and tells you. `/effort` on a thinking model reloads it with the same context size.

Keys are never renamed. Unknown keys get a warning, not an error. Burrow finds Model Runner automatically (`localhost:12434`, then `model-runner.docker.internal:12434`, then `172.17.0.1:12434`); override it with `--url` or `BURROW_DMR_URL`.

## Docker

```sh
docker build -t burrow:latest .
scripts/burrow-docker -m ai/smollm2          # interactive
scripts/burrow-docker -m ai/smollm2 -p "hi"  # one-shot
```

The wrapper runs the 25 MB distroless image with `--network host` and your own user id, and keeps everything in `~/.burrow`. The image has no editor, so `/memory` prints the file instead; use `/remember` and `/forget`.

## Models to try

- `ai/qwen3:4b`: the best all-rounder at this size; thinking and tools.
- `ai/smollm3`: fast 3B chat.
- `ai/llama3.2`: fast chat.
- `ai/smollm2`: tiny (360M) and very fast; good for testing.

## GPU

On this machine (Ryzen 7 5800H, Radeon Vega iGPU), Model Runner uses its **Vulkan** build, and the llama.cpp logs show the model layers on `Vulkan0`. Flash attention falls back to the CPU on this GPU, which is expected. ROCm is installed, but the iGPU (gfx90c) isn't an official ROCm target and the default runner image doesn't use ROCm, so nothing needs changing.

## Development

```sh
make test         # unit tests (no Model Runner needed)
make integration  # against the real Model Runner, needs ai/smollm2
make vet vuln     # go vet + govulncheck
```

The demo GIF is recorded with [VHS](https://github.com/charmbracelet/vhs) (needs `ttyd`, `ffmpeg` and `ai/qwen3:4b-instruct-2507`): `docs/demo/setup.sh && vhs docs/demo/demo.tape`.

Design: `docs/superpowers/specs/2026-11-28-burrow-design.md`. Plans: `docs/superpowers/plans/`. Coming next: skills (phase 2) and auto mode (phase 3).

MIT licensed.
