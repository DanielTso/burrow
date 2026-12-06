# burrow

A small terminal chat for models served by **Docker Model Runner** (DMR). It's one static Go binary that talks only to your local Model Runner. Every chat is saved, it remembers what you approve about you, and it exports to Markdown.

New here? The [guide](docs/wiki/README.md) covers setup on each platform, which models fit your machine, and troubleshooting.

![burrow demo: a quick question, /effort, then /code suggesting the file, fixing a bug in it and running go build](docs/demo/demo.gif)

```
qwen3:4b · thinking · budget 2048 · memory on · ~/proj
› how do I find the biggest files here?
▸ thought for 3s — /think to view
Use du:
    du -ah . | sort -rh | head -20
```

## In plain words

You know how you can chat with an AI like Claude or ChatGPT? Those run on huge computers far away, and everything you type goes over the internet to them. **burrow lets you chat with an AI that lives on your own computer.** Nothing goes over the internet, and nobody else sees what you ask.

- **Models are the AI "brains".** You download them like apps. Some are small and quick, others bigger and smarter.
- **Docker Model Runner is the engine.** It loads a model into the computer's graphics chip and runs it.
- **burrow is the part you talk to:** a chat in the terminal. You type a question and the answer appears word by word.

It remembers things about you, but only after you say yes. It fixes small mistakes in code, showing you exactly what it will change first. It keeps every chat so you can go back to one later. And it checks whether a model will fit before loading it, a bit like checking a suitcase fits in the car before you leave: a model too big for the computer's memory can freeze the whole screen. burrow tells you whether each model **fits**, is **tight**, or is **too big**, and closes models it's done with so the memory comes back.

Small models on a home computer aren't as smart as the giant ones, but they're fast, free, and all yours.

## Install

```sh
make install          # builds ./burrow and copies it to ~/.local/bin
burrow --doctor       # can this machine run local models? (see below)
burrow                # pick a model, start chatting
burrow --tui          # the same chat, full screen, with live panels (see below)
burrow -m ai/smollm2 -p "say hi"            # one answer, then exit
cat notes.txt | burrow -m ai/qwen3:4b -p "summarize"
```

Or download a binary from the [releases](https://github.com/DanielTso/burrow/releases): `burrow-linux-amd64`, `burrow-linux-arm64` (Raspberry Pi, ARM servers, Jetson) `burrow-darwin-arm64` (Apple Silicon) or `burrow-windows-amd64.exe`, and check it against `SHA256SUMS` (`sha256sum -c`, or `shasum -a 256 -c` on a Mac). The Mac binary isn't signed, so macOS asks you to allow it the first time. On Windows, the Linux binary inside WSL is the tested route; the Windows binary passes the tests in CI but hasn't been run against Model Runner yet, and it shows no fits / tight / too big marks.

You need Docker Model Runner running (`docker model status`) and at least one model (`docker model pull ai/qwen3:4b`, or `/pull` inside burrow).

To see what else you could run, `/browse` lists the models on Docker Hub you can chat with, fits first, each with its size, whether it fits this machine, and what it is: thinking, MoE, vision, audio, coding, tools or long context. The labels are read from the names and Docker Hub's short descriptions, so treat them as a guess. It looks at Docker Hub's 100 most popular models; add words (`/browse vision`) to search past them. Image, embedding, reranking and speech models are left out, and so are models whose engine (such as vLLM) isn't installed in your Model Runner. Vision and audio describe the model; burrow itself only sends text. `/browse` is the one time burrow reaches the internet, through the `docker model search` command, and only when you ask; it needs the `docker` command on this machine.

Short names work everywhere: `-m qwen3` finds `docker.io/ai/qwen3:4b-instruct-2507`, and a name without a tag picks `:latest`. If a short name fits more than one model, burrow lists them and asks you to say which.

## Commands

| Command | Does |
|---|---|
| `/model [name]` | switch model (picker if no name); the chat carries over |
| `/models` | list local models, and whether each fits this machine |
| `/doctor` | check this machine and Model Runner before running models (see below) |
| `/pull <ref>` | download or update a model, with progress |
| `/browse [words]` | models on Docker Hub you can chat with: what each is, its size, whether it fits; pick one to download |
| `/rm <ref>` | delete a local model (asks first) |
| `/effort off\|low\|med\|high` | how hard the model works (see below); alone, a picker that says what each level does |
| `/temp 0-2\|auto` | set the temperature for the run, overriding the one effort picks (`auto` hands it back) |
| `/settings` | model, effort, temperature, memory and thinking in one panel |
| `/new`, `/sessions`, `/resume [id]` | new chat, list past chats, continue one |
| `/search <words>` | find past chats that mention all the words, and open one |
| `/export [last\|<id>] [path]` | save a chat (or just the last answer) as Markdown |
| `/remember <text>`, `/forget`, `/memory` | manage what burrow knows about you |
| `/memory on\|off` | use memory, or don't, for the rest of the run |
| `/reflect` | suggest things to remember from this chat now |
| `/system [text\|clear]` | extra instructions for this chat |
| `/think [always\|auto]` | show the last reasoning, or stream it live |
| `/copy` | copy the last answer (through your terminal, works over SSH) |
| `/web <question>` | search the web and answer from the results, with sources (needs a Tavily key, see below) |
| `/web auto\|ask\|off` | whether models that can use tools may search on their own, ask first, or never |
| `/view <file>` | show a file formatted: Markdown as Markdown, code with colours (a scrollable pane in `--tui`) |
| `/incognito` | a chat that isn't saved and doesn't use memory |
| `/code <what to fix> [@file]`, `/undo` | fix something small in a file you name or pick (see below) |
| `/help`, `/exit` | |

Answers are formatted as they stream: headings, lists, tables, and code blocks in a frame labelled with their language, with colours. A table too wide for the screen turns into one short block per row instead of squeezed columns, and math written in LaTeX (`\(a \times b\)`, `\frac{1}{2}`, `x^2`) shows as `a × b`, `1/2`, `x²`. `/view notes.md` shows a file the same way.

Type `/` and Enter for a list of every command: type to filter it, and pick one. While you type a command, the rest of its name and what it does show dim after the cursor; Right arrow takes it. Commands accept unique prefixes (`/exp` = `/export`), and where a prefix fits an old and a new command, the old one wins (`/se` = `/sessions`). Tab completes commands, model names and session ids. Esc (or Ctrl-C) closes a picker without changing anything. Ctrl-C stops a reply without quitting; Ctrl-D quits. Type `"""` on its own line to start and end multi-line input.

## Full screen (`--tui`)

`burrow --tui` is the same chat with the whole screen to work with. Every command, `/code` and your saved chats work the same; on top of that you get:

- **Dashboard:** model, effort, temperature, memory, a context gauge that fills while a reply streams, and tokens per second.
- **Chats sidebar:** your saved chats; type to search them, Enter to reopen one.
- **Thinking pane:** a thinking model's reasoning streams beside the answer. Ctrl-T shows or hides it (`/think always` opens it by itself).
- **Models panel:** local models with their fits / tight / too big marks. Press `b` here (or type `/browse`) to find more on Docker Hub; `/pull` and `/browse` download in the background with a progress bar here, so you can keep chatting.
- **Machine panel:** graphics card and RAM use, and which models Model Runner has loaded, updated every two seconds.
- **`/code` diffs** open in their own pane you can scroll before you answer y or n.

Enter sends and Alt-Enter adds a line. Tab completes a `/command`, or moves between the input, chats, chat and models. PgUp, PgDn and the mouse wheel scroll; hold Shift to select text with the mouse, or Ctrl-Y copies the last answer. Alt-T opens the temperature list (the same as `/temp`). Ctrl-B and Ctrl-P hide the sidebars (they hide by themselves on a narrow terminal), F1 lists the keys, Ctrl-C stops a reply, and Ctrl-D quits. `--tui` needs a terminal, so it doesn't combine with `-p` or piped input.

## Web search

Models only know what they learned in training. With a [Tavily](https://tavily.com) key, burrow can search the web for them:

```sh
export TAVILY_API_KEY=tvly-…   # or [web] tavily_key in config.toml
burrow
```

- **On their own:** models that can use tools (gpt-oss, qwen3, granite, llama3.2) get a "search the web" and a "read this page" tool, and use them when a question needs something current. Each step shows as a dim line (`🔎 searching: …`, `📄 reading …`), and the pages used are listed after the answer.
- **When you ask:** `/web <question>` searches, then has whichever model you're using answer from the top results, even ones that can't use tools.
- **Control:** `/web ask` makes burrow confirm each search or page first, `/web off` stops it, and `/web auto` turns it back on. `/settings` has the same choice, and `[web] mode` in `config.toml` sets it for every run.

The key goes only to Tavily, never into your chats, exports or anything on screen. burrow talks only to `api.tavily.com`; Tavily fetches the pages. Without a key, nothing goes to the internet. Web pages can be wrong or try to mislead the model, which is why the sources are always shown. Results are cut to fit the model's context window, so several searches still fit a small model; when it runs low, the model answers from what it has. A model may read a page a search returned without asking; any other address is asked about first, so a web page can't quietly send your chat elsewhere. Web search works in the chat and `--tui`, not with `-p`.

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

## Will it run?

burrow doesn't run models itself: Docker Model Runner does, with llama.cpp on your GPU (CUDA, Vulkan or Metal) or CPU. What burrow checks is whether a model fits in the memory it will load into. `burrow --doctor` (or `/doctor`) shows:

```
Model Runner   v1.2.11 at http://localhost:12434 · llama.cpp running
Memory         ~12.9 GB for models (AMD integrated GPU, 3.0 GB VRAM + 14.1 GB shared)
In use now     GPU 1.1 GB · 15.8 GB RAM free
Loaded         none
Disk           models use 24.8 GB · 585.7 GB free

  ai/mistral:latest                        4.07 GiB    7.25 B  fits
  docker.io/ai/granite-4.0-h-tiny:latest   3.94 GiB    6.94 B  tight   tools
```

- **Memory for models** depends on the machine: an NVIDIA card's VRAM (read with `nvidia-smi`), a dedicated AMD card's VRAM, three quarters of an integrated AMD GPU's VRAM plus shared memory, about two thirds of a Mac's memory, or half the RAM otherwise. NVIDIA boards that share memory with the CPU (Jetson, DGX Spark) get three quarters of RAM.
- **Each model needs** its file size, plus about 1 GB of cache per 8k tokens of context, plus 0.5 GB. A model up to 80% of the memory *fits*, up to 100% is *tight*, more is *too big*. These are estimates: Model Runner doesn't report enough to be exact. A model Model Runner gives no size for is estimated from the size in its name (`4b`).
- `/models` and the model picker show the same marks. Switching to a model that's too big warns you first. So does switching to one that fits on its own but not next to the models already loaded; burrow then offers to unload those, since Model Runner keeps every model it has loaded until it's told otherwise.
- When you switch models, burrow unloads the one it was using, unless another app has used it since.
- burrow skips the machine checks when Model Runner is on another machine (`--url`) or burrow runs in its Docker image. Inside WSL it can only read NVIDIA GPUs, since Model Runner runs on the Windows side; in a VM it reads the VM's memory, which is what Model Runner there gets. When burrow can't tell, it shows no marks and `/doctor` says why.
- When it finds an NVIDIA card, `/doctor` also prints how to make sure Model Runner uses it: `docker model reinstall-runner --gpu cuda` on Docker Engine.

## Effort

Local models have no single effort knob, so its meaning depends on the model:

- **Thinking models (Qwen3):** `off` turns thinking off; `low` / `med` / `high` think with a budget of 512 / 2048 / unlimited tokens. Changing the budget makes Model Runner reload the model.
- **gpt-oss:** `low` / `med` / `high` set its own reasoning level, sent with each message, so nothing reloads. It can't stop thinking, so `off` is the same as `low`.
- **Other models:** effort sets answer length and creativity: `low` ≈512 tokens at temperature 0.3, `med` ≈1536 at 0.6, `high` ≈4096 at 0.8.

The status line always shows what the current effort means, and how full the chat's context is (`2.1k / 8k used`; it turns red past 75%, where burrow starts dropping the oldest turns). `/temp` overrides effort's temperature, on thinking models too, until you set it back with `/temp auto`.

## Memory

`USER.md` is a short Markdown list of facts about you, sent to the model at the start of every chat. You add facts with `/remember`, or edit the file with `/memory`. `/memory off` stops using it for the rest of the run (no facts sent, none suggested), and `/memory on` brings it back. When a chat ends, burrow can suggest up to 3 new facts and asks you yes / no / edit for each one. Nothing is saved without your OK. Suggestions only come from models of 3B parameters or more, because tiny models suggest junk. Set `memory.reflect_model` to always use a particular model.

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

[web]
mode = "auto"              # or "ask", "off"
# tavily_key = "tvly-…"     # TAVILY_API_KEY wins; the env var keeps it out of files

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

## Development

```sh
make test         # unit tests (no Model Runner needed)
make integration  # against the real Model Runner, needs ai/smollm2
make vet vuln     # go vet + govulncheck
```

The demo GIF is recorded with [VHS](https://github.com/charmbracelet/vhs) (needs `ttyd`, `ffmpeg` and `ai/qwen3:4b-instruct-2507`): `docs/demo/setup.sh && vhs docs/demo/demo.tape`.

Design: `docs/superpowers/specs/2026-11-28-burrow-design.md`. Plans: `docs/superpowers/plans/`. Coming next: skills (phase 2) and auto mode (phase 3).

MIT licensed.
