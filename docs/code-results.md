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
