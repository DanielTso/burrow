# Choosing a model

burrow is built for small models, 0.5B to 8B parameters, which run on ordinary laptops. Run `burrow --doctor` first to see which ones fit your machine (see [Will it run](Will-it-run.md)).

| Model | Size | Good for |
|---|---|---|
| `ai/qwen3:4b` (`qwen3:4b-instruct-2507`) | ~2.5 GB | The best all-rounder at this size. Thinking, tools, and `/code` |
| `ai/smollm3` | ~2 GB | Fast 3B chat |
| `ai/llama3.2` | ~2 GB | Fast chat |
| `ai/mistral` | ~4 GB | Longer, more fluent answers, if you have the memory |
| `ai/smollm2` | ~0.3 GB | Tiny and very fast. Good for testing, weak at everything else |

Pull one with `docker model pull ai/qwen3:4b`, or `/pull ai/qwen3:4b` inside burrow. To look around first, `/browse` lists the models on Docker Hub you can chat with, the ones that fit your machine first, each labelled with what it is (thinking, MoE, vision, coding…).

## For `/code`

Use `qwen3:4b-instruct-2507`. In burrow's [benchmark](../code-results.md) it fixed 7 of 10 planted bugs. `granite-4.0-micro` fixed none, because it doesn't follow the edit format, and `granite-4.0-h-tiny` isn't recommended either.

## Thinking models

Qwen3 can think before it answers. `/effort` controls how much: `off`, or `low` / `med` / `high` with a thinking budget of 512 / 2048 / unlimited tokens. Changing it makes Model Runner reload the model, which takes a few seconds. `/think` shows the last reasoning.

On other models, `/effort` sets answer length and creativity instead.

## Memory suggestions

At the end of a chat, burrow can suggest facts to remember about you. Only models of 3B parameters or more make suggestions, because tiny models suggest junk. To always use one model for this, set `memory.reflect_model` in the config.

## Short names

You rarely need the full name. `-m qwen3` finds `docker.io/ai/qwen3:4b-instruct-2507`, and a name without a tag means `:latest`. If a short name matches more than one model, burrow lists them.

---

[← burrow guide](README.md)
