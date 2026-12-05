# Troubleshooting

Start with `burrow --doctor`. It checks Model Runner, memory, loaded models and disk in one go, and says `unknown: <reason>` for anything it couldn't read.

## "Model Runner not reachable"

`/doctor` shows `not reachable at http://localhost:12434 — try: docker model status`.

1. Run `docker model status`. If Model Runner isn't running, start Docker (Docker Desktop, or `sudo systemctl start docker` on Linux).
2. **Docker Desktop:** turn on host-side TCP support for Model Runner in its settings. Without it, `docker model` works but burrow's HTTP requests don't.
3. burrow tries `localhost:12434`, then `model-runner.docker.internal:12434`, then `172.17.0.1:12434`. If yours is elsewhere, use `--url http://host:port`, `BURROW_DMR_URL`, or `url` in the config.

## Replies are very slow

- **The model may be too big** and spilling out of GPU memory. Check its mark in `/models`.
- **Model Runner may be on the CPU.** It doesn't report which it uses. On NVIDIA with Docker Engine, reinstall it with CUDA:
  ```sh
  docker model reinstall-runner --gpu cuda
  ```
  `/doctor` prints this whenever it sees an NVIDIA card. On Docker Desktop, GPU support is a setting.
- **Thinking takes time.** On Qwen3, `/effort low` or `/effort off` answers faster.
- **The first reply after a switch is slow** because the model is loading. Later replies are faster.

## The desktop froze or crashed while a model loaded

This happens on GPUs that share memory with the system (integrated AMD and Intel graphics, Macs). llama.cpp took more memory than the desktop could spare.

- Check the model's mark in `/models` and pick one that *fits*.
- Lower the context: each 8k tokens costs about 1 GB. Set `context = 4096` for that model in the config (see [Will it run](Will-it-run.md)).
- Unload models you're not using: `docker model ps`, then `docker model unload <name>`.
- burrow sets an 8k context when Model Runner has none, because without one llama.cpp sizes its cache to all the free GPU memory. If you set a large `context` yourself, that protection is gone.

## `/doctor` says "unknown" for memory

| Message | Why | Fix |
|---|---|---|
| `NVIDIA GPU found but nvidia-smi didn't answer` | NVIDIA driver not installed, or `nvidia-smi` not on `PATH` | Install the driver; check `nvidia-smi` runs |
| `inside WSL, burrow can only read NVIDIA GPUs` | WSL hides AMD and Intel GPUs | Nothing to fix; chat works, marks are off |
| `couldn't read /proc/meminfo` | Unusual sandbox or container | Run burrow outside it |
| `couldn't read this Mac's memory (sysctl hw.memsize)` | Rare macOS sandboxing | Run it from Terminal |

`skipped: Model Runner is on another machine` and `skipped: burrow runs in its Docker image` are on purpose: this machine's numbers would be wrong there.

## A short name picks the wrong model, or none

`-m qwen` fails when it matches more than one model, and burrow lists the candidates. Use a longer name (`qwen3:4b`) or the full ref from `/models`.

## `/code` won't run

- **In your home directory:** on purpose. `cd` into a project first.
- **In the Docker image:** `/code` is off there, since the container can't see your files.
- **The files are too big:** `/code` sends about 4k tokens of files at most, roughly 300–400 lines of Go. Name a smaller file, or the one file that matters.
- **The check fails before any edit:** burrow stops rather than "fixing" code that was already broken. Fix the build first, or set `[code] check` to a command that passes.
- **The model's edit doesn't apply:** small models sometimes don't follow the edit format. Use `qwen3:4b-instruct-2507` (see [Choosing a model](Choosing-a-model.md)).

## macOS won't open the binary

It isn't signed. Clear the download flag once:

```sh
xattr -d com.apple.quarantine burrow-darwin-arm64
```

## Still stuck

Open an [issue](https://github.com/DanielTso/burrow/issues) with the output of `burrow --doctor` and `burrow --version`.

---

[← burrow guide](README.md)
