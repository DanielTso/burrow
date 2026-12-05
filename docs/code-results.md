# `/code` on 10 planted bugs

## The decision, written before any run

- If qwen3-instruct fixes ≥ 7/10, the prompt is good enough and approach B can be evaluated next.
- Below 7/10: tune the prompt first (spec §6.9 item 2).
- The 45 s target is reported, not gated.
- If the two models' success counts differ by ≤ 1, they are indistinguishable on this run count.

A run counts as a success only when burrow applied the edit **and** the bug's judge test passes afterwards. Every judge is checked first: it must pass on the clean copy and fail once the bug is planted. A bug whose judge doesn't flip is a harness error, not a data point.

<!-- results below are filled in after the run -->

## Results (2026-12-04, burrow `ce0195e`)

One run of each bug per model, one model at a time, both at an 8192-token context. Machine: Ryzen 7 5800H, Radeon Vega iGPU (Vulkan), 28 GB RAM. Every judge flipped before the run.

| Model | Fixed | Median time | Slowest | Generation speed |
|---|---|---|---|---|
| `qwen3:4b-instruct-2507` | **7 / 10** | 21.6 s | 61.2 s | ~15 tok/s |
| `granite-4.0-micro` | **0 / 10** | 41.0 s | 85.6 s | ~17 tok/s |

Per bug:

| Bug | qwen3 | granite |
|---|---|---|
| shortname | ✓ 18.1 s | ✗ no edit blocks |
| effort-high | ✓ 11.7 s | ✗ no edit blocks |
| params-m | ✓ 24.8 s | ✗ no edit blocks |
| fence-close | ✗ wrong fix | ✗ no edit blocks |
| progress-zero | ✗ wrong fix (2 requests) | ✗ wrong fix |
| slug-cap | ✓ 30.8 s | ✗ no edit blocks |
| memory-overcap | ✓ 9.3 s | ✗ no edit blocks |
| burrow-home-db | ✗ wrong fix | ✗ no edit blocks |
| sameedits-replace | ✓ 23.2 s | ✗ no edit blocks |
| sessions-order | ✓ 30.6 s | ✗ no edit blocks |

"Wrong fix" means burrow applied the edit and `go build ./...` passed, but the judge test still failed. qwen3's misses were real attempts. For `burrow-home-db` it moved the database to `$BURROW_HOME/burrow/burrow.db` instead of `$BURROW_HOME/burrow.db`. For `fence-close` it rewrote the fence handling in the wrong place.

granite ignored the edit format. Asked twice, it reprinted the whole file in a code fence and cut it off with `// ... rest of the file unchanged ...`. A looser parser wouldn't help, because the elided reply can't be applied.

## Decision

- qwen3 fixed 7/10, which meets the bar: the prompt is good enough, and approach B can be evaluated next.
- The two models differ by 7, so the difference is real on this run count. granite-4.0-micro isn't usable for `/code` with this prompt.
- The 45 s target: qwen3 met it on 9 of 10 runs (median 21.6 s). The one over was `progress-zero`, at 61.2 s across 2 requests.

## Running it on this machine

Two things had to change before the benchmark could finish here:

- **NordVPN blocked Model Runner.** With its firewall on and LAN Discovery off, NordVPN drops traffic to Docker's bridge network, so `localhost:12434` timed out. Fixed with `nordvpn allowlist add subnet 172.17.0.0/16`.
- **No context size meant a crashed desktop.** Model Runner had no context size for these models, so llama.cpp sized its cache to fill the free GPU memory: a 93,184-token context, 3,021 of 3,072 MiB VRAM and 14,072 of 14,487 MiB shared memory. GNOME Shell then couldn't get GPU memory and crashed back to the login screen. That ended three earlier runs. With an 8192-token context and one model loaded at a time, shared GPU memory peaked at 2,342 MiB, with no GPU memory errors. burrow now sets 8192 itself when Model Runner has no context for a model.

Raw data: `~/.cache/burrow-code-bench/run4-*.tsv`, with every model reply in the `.replies` folders next to them.

## Approach B: can the model find the file? (2026-12-05)

Approach B drops the `@file`: the model finds the file to edit, then `/code` works as now. Approach A's fix rate is already known (7/10 above), so this measures the new risk only: is the right file picked? `qwen3:4b-instruct-2507` ran each of the 10 benchmark bugs once, in two wordings:

- **named:** the benchmark's task text, which usually names the function ("ParseEffort rejects high…").
- **plain:** the symptom in a user's words, with no code names ("/effort high is refused as invalid…").

The candidates were the 30 non-test Go files.

| Strategy | named | plain | Median time | Prompt |
|---|---|---|---|---|
| grep: keyword ranking, no model (top 1) | 8/10 | 5/10 | 0 s | none |
| grep: the right file is in the top 3 | 10/10 | 7/10 | 0 s | none |
| list: one request with the file paths | 6/10 | 7/10 | 2.3 s | ~220 tokens |
| map: one request with the paths and their func/type names | 8/10 | 7/10 | 8.4 s | ~1,000 tokens |
| tools: the model calls list/grep/read, up to 6 turns | 9/10 | 6/10 | 29–34 s (up to 64 s) | ~2,500 tokens |

- **The misses cluster on the same bugs.** `params-m`, `memory-overcap` and `sessions-order` tripped most strategies. The model went for a plausible neighbor: `dmr/models.go` for "parameters", `chat/session.go` for "sessions".
- **The tool loop is the slowest and no better.** It took 3 turns at the median, and 3 times it ended without choosing a file.
- **Combined with the fix rate, it isn't good enough.** With plain wording, the best strategy finds the file 7/10 of the time. Times the 7/10 fix rate, that's roughly 5/10 tasks done, against 7/10 when you name the file. A wrong pick also means a diff for the wrong file.

**Decision: don't add approach B as an automatic step.** A 4B model picks the wrong file too often, and the tool loop adds 30 s or more. Keep `@file`, which Tab already completes. A cheaper idea that may be worth trying: when `/code` gets no `@file`, list grep's top 3 files and let you pick one. On plain wording that list held the right file 7 times out of 10, with no model call at all.

Raw data: `~/.cache/burrow-code-bench/locate-qwen3.jsonl`. The prototype is `locate.py` in the same folder.

### Follow-up: the file picker (built)

`/code` without `@file` now runs grep's ranking in Go (`code.Suggest`) and lets you pick from the top 3. It skips tests, prose (`.md`, `.txt`, `.rst`), and hidden, vendor and node_modules folders. Ranking the README and docs too crowded the source out: the right file was in the top 3 only 6/10 times on plain wording, against 7/10 without them. On the same 10 bugs, measured against this repo:

| | right file first | in the top 3 |
|---|---|---|
| named | 10/10 | 10/10 |
| plain | 7/10 | 7/10 |
