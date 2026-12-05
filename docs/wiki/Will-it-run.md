# Will it run?

burrow marks every model **fits**, **tight** or **too big** for your machine: in `/models`, in the model picker, and in `burrow --doctor`. This page explains where those marks come from and what to do about them.

## Why it matters

Model Runner loads a model with llama.cpp, which puts the model's weights and its context cache in GPU memory (or RAM). If they don't fit, the model either runs very slowly or fails to load. On machines whose GPU shares memory with the system (integrated GPUs, Macs), an oversized model can starve the desktop and freeze or crash it. burrow checks before loading, so you find out from a warning instead.

## Step 1: memory for models

burrow first works out how much memory one model can use on this machine. The first row that matches yours wins:

| Machine | Memory for models | Example |
|---|---|---|
| NVIDIA card | its VRAM, read with `nvidia-smi` | RTX 3060 12 GB → ~12.0 GB |
| NVIDIA board sharing memory with the CPU (Jetson, DGX Spark) | ¾ of RAM | 128 GB → ~96 GB |
| AMD card with 6 GB or more of VRAM | its VRAM | RX 7800 XT 16 GB → ~16.0 GB |
| AMD integrated GPU | ¾ of (VRAM + shared memory) | 3 GB VRAM + 14 GB shared → ~12.9 GB |
| Mac, up to 36 GB | ⅔ of memory | 16 GB → ~10.7 GB |
| Mac, more than 36 GB | ¾ of memory | 64 GB → ~48 GB |
| Anything else: Intel graphics, no GPU, VM, Raspberry Pi | ½ of RAM | 8 GB → ~4.0 GB |

The fractions leave room for your desktop and other apps. On a Mac they follow the share of memory macOS lets the GPU use.

## Step 2: what a model needs

```
need = model file size + about 1 GB per 8k tokens of context + 0.5 GB
```

- **File size** comes from Model Runner. When it reports none, burrow estimates it from the size in the name: `4b` means 4 billion parameters, about 2.4 GB at the usual 4-bit quantization.
- **Context cache** grows with the context window. Models under 1B parameters need less, about 0.4 GB per 8k.
- The window is the one burrow will use: your `context` setting, or Model Runner's own, or 8192 when neither is set.

Examples:

| Model | Context | Needs |
|---|---|---|
| `ai/qwen3:4b` | 8k | ~3.9 GB |
| `ai/qwen3:4b` | 32k | ~6.9 GB |
| `ai/mistral` (4.07 GiB) | 8k | ~5.6 GB |
| `ai/smollm2` (256 MiB) | 8k | ~1.1 GB |

## Step 3: the mark

| Mark | Means |
|---|---|
| fits | needs 80% or less of the memory for models |
| tight | 80–100%: it should load, but other apps on the GPU may push it over |
| too big | more than the memory for models |

These are estimates. Model Runner doesn't report enough to be exact, and the real figure depends on the quantization and the model's design. Treat *tight* as "probably fine, watch it" and *too big* as "don't, unless you know better".

## What burrow does with the marks

- **Before loading** a model that's too big, burrow warns you: `mistral needs about 9.4 GB at an 8k context, more than the ~6.0 GB this machine has for models; it may be very slow or crash your desktop. /model picks another.` It still lets you go ahead.
- **Models already loaded count too.** Model Runner keeps every model it loads in memory until it's told otherwise. If the new model fits alone but not next to the loaded ones, burrow offers to unload them. It asks first, since another app may be using one. With `-p` (one answer, no prompt) it prints the `docker model unload` command instead.
- **On a switch** with `/model` or `/resume`, burrow unloads the model it was using, unless another app has used it since, so its memory comes back. It never unloads a model it didn't use itself without asking.

## When a model is too big

In order of what usually helps most:

1. **Pick a smaller model.** A 3B–4B model at 4-bit is about 2–2.5 GB. See [Choosing a model](Choosing-a-model.md).
2. **Use a smaller context.** Every 8k tokens of context costs about 1 GB. Set it per model in `~/.config/burrow/config.toml`:
   ```toml
   [models."ai/mistral"]
   context = 4096
   ```
   A small context doesn't stop the model from running. burrow trims old messages to fit, and `/code` sends at most about 4k tokens. Only very long single prompts fail.
3. **Unload what's loaded:** `docker model ps` lists loaded models, and `docker model unload <name>` frees one.
4. **On NVIDIA, check Model Runner is really on the GPU** (see [Troubleshooting](Troubleshooting.md)).

## When burrow shows no marks

burrow skips the check, and shows no marks, when its numbers would be wrong:

- **Model Runner is on another machine** (`--url` pointing elsewhere): this machine's memory says nothing about that one.
- **burrow runs in its Docker image**: the container can't see the GPU.
- **Inside WSL with a non-NVIDIA GPU**: WSL hides it.
- **It couldn't read the hardware**, e.g. an NVIDIA card whose `nvidia-smi` didn't answer.

`burrow --doctor` says which of these applies on the `Memory` row.

---

[← burrow guide](README.md)
