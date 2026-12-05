# Installation

burrow needs two things: **Docker Model Runner** with at least one model, and the **burrow binary**.

## 1. Docker Model Runner

| Machine | What to install |
|---|---|
| Linux (x86 or ARM) | Docker Engine with the Model Runner plugin (`docker model` command), or Docker Desktop |
| Mac (Apple Silicon) | Docker Desktop, with Docker Model Runner turned on in its settings |
| Windows | Docker Desktop with Model Runner turned on (see below for WSL or native) |

On Docker Desktop, also turn on **host-side TCP support** for Model Runner (port 12434). burrow talks to Model Runner over HTTP, and without it only the `docker model` command can reach it.

Check it works, then pull a model:

```sh
docker model status
docker model pull ai/qwen3:4b
```

**NVIDIA on Docker Engine:** Model Runner may start on the CPU. If replies are slow, give it the GPU:

```sh
docker model reinstall-runner --gpu cuda
```

`burrow --doctor` prints this hint whenever it finds an NVIDIA card. On Docker Desktop, GPU support is a setting instead.

## 2. burrow

### From a release

Download the binary for your machine from the [releases page](https://github.com/DanielTso/burrow/releases), along with `SHA256SUMS`:

| Machine | File |
|---|---|
| Linux, x86-64 | `burrow-linux-amd64` |
| Linux, ARM64 (Raspberry Pi 4/5, Jetson, ARM servers) | `burrow-linux-arm64` |
| Mac, Apple Silicon | `burrow-darwin-arm64` |
| Windows, in WSL (recommended) | `burrow-linux-amd64` |
| Windows, native (untested, see below) | `burrow-windows-amd64.exe` |

Check the download, then install it:

```sh
sha256sum -c SHA256SUMS --ignore-missing      # on a Mac: shasum -a 256 -c SHA256SUMS --ignore-missing
install -Dm755 burrow-linux-amd64 ~/.local/bin/burrow
```

On Windows, check the `.exe` in PowerShell and compare the hash with its line in `SHA256SUMS` (PowerShell prints it in capitals):

```powershell
Get-FileHash burrow-windows-amd64.exe
```

The binaries are static. They need no libraries and no Go.

**Mac:** the binary isn't signed, so macOS blocks it the first time. Clear the download flag and it runs:

```sh
xattr -d com.apple.quarantine burrow-darwin-arm64
```

There's no Intel Mac binary. Model Runner on Docker Desktop for Mac needs Apple Silicon.

### From source

You need Go (the version in `go.mod`) and `make`:

```sh
git clone https://github.com/DanielTso/burrow
cd burrow
make install      # builds ./burrow and copies it to ~/.local/bin
```

### Docker image

```sh
docker build -t burrow:latest .
scripts/burrow-docker -m ai/smollm2
```

The image has no editor and can't see your files, so `/memory` prints the file instead of opening it, and `/code` is off. The machine checks are skipped too: inside a container burrow can't see your GPU. Use the binary unless you want burrow fully contained.

## Windows

### In WSL (recommended)

Model Runner runs on the Windows side of Docker Desktop. burrow runs inside WSL and looks for it at `localhost:12434`, which needs host-side TCP support turned on (see above). If it still can't connect, point burrow at it with `--url`. Inside WSL, burrow can only measure **NVIDIA** GPUs, since WSL passes `nvidia-smi` through. With an AMD or Intel GPU it shows no fits / tight / too big marks, and `/doctor` explains why. Everything else works.

### Native (untested)

`burrow-windows-amd64.exe` runs in Windows Terminal or PowerShell without WSL. Its tests pass on Windows in CI, but nobody has run it against Model Runner yet, so treat it as a preview and [open an issue](https://github.com/DanielTso/burrow/issues) if something breaks. Known differences:

- No fits / tight / too big marks: burrow can't read a Windows machine's GPU memory yet, and `/doctor` says so.
- Ctrl-C to stop a reply isn't covered by the tests on Windows.
- `/copy` works in Windows Terminal; the older console window ignores it.
- `/code` checks run without a shell, so a `[code] check` like `go build ./...` works, but one that needs `sh` doesn't.

## Virtual machines

In a VM, burrow measures the VM's memory, which is all Model Runner there can use. Most VMs have no GPU passed through, so models run on the CPU and the limit is half the VM's RAM. A VM with a passed-through NVIDIA card is measured like a real machine.

## Check everything

```sh
burrow --doctor
```

It shows whether Model Runner answers, how much memory models can use, what's loaded, and the free disk space, then lists your models marked fits / tight / too big. See [Will it run](Will-it-run.md).

---

[← burrow guide](README.md)
