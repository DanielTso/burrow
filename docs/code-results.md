# `/code` on 10 planted bugs

## The decision, written before any run

- If qwen3-instruct fixes ≥ 7/10, the prompt is good enough and approach B can be evaluated next.
- Below 7/10: tune the prompt first (spec §6.9 item 2).
- The 45 s target is reported, not gated.
- If the two models' success counts differ by ≤ 1, they are indistinguishable on this run count.

A run counts as a success only when burrow applied the edit **and** the bug's judge test passes afterwards. Every judge is checked first: it must pass on the clean copy and fail once the bug is planted. A bug whose judge doesn't flip is a harness error, not a data point.

<!-- results below are filled in after the run -->
