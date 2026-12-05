# Releasing

For maintainers. Every user-visible change goes through all of these steps before it's pushed and released.

1. **Tests:** `gofmt -l .` prints nothing, then `make vet test` passes. For changes that touch Model Runner, also run `make integration`, which needs `ai/smollm2`.
2. **Real check:** run the change in the installed binary (`make install`), against the real Model Runner.
3. **Demo:** if what you see changed, re-record the README GIF with `docs/demo/setup.sh && vhs docs/demo/demo.tape`. It needs [VHS](https://github.com/charmbracelet/vhs), `ttyd`, `ffmpeg` and `ai/qwen3:4b-instruct-2507`, and records in a throwaway project and `BURROW_HOME`, so your own chats never show. Afterwards, unload the model: `docker model unload ai/qwen3:4b-instruct-2507`.
4. **Docs:** update `README.md`, `CLAUDE.md`, and the guide in `docs/wiki/`.
5. **Commit and push** to `main`, then wait for [CI](https://github.com/DanielTso/burrow/actions) to pass: gofmt, `go vet` for Linux and macOS, tests, and `make dist`.
6. **Tag:** `git tag -a vX.Y.Z -m vX.Y.Z && git push origin vX.Y.Z`.
7. **Build:** `make dist` writes `burrow-linux-amd64`, `burrow-linux-arm64`, `burrow-darwin-arm64`, `burrow-windows-amd64.exe` and `SHA256SUMS` to `dist/`. Check them with `cd dist && sha256sum -c SHA256SUMS`.
8. **Release:**
   ```sh
   gh release create vX.Y.Z dist/burrow-* dist/SHA256SUMS --title vX.Y.Z --notes-file notes.md
   ```
   Notes lead with what's new for users, then install steps.
9. **Verify:** download the assets with `gh release download vX.Y.Z`, run `sha256sum -c SHA256SUMS`, and check `./burrow-linux-amd64 --version`.

## Testing hardware you don't have

The memory readers take a filesystem, so unit tests fake `/sys` and `/proc` with `fstest.MapFS`. To run a real binary on fake hardware, bind-mount a fake `/sys/class/drm` and `/proc/meminfo` into a container, and put a fake `nvidia-smi` script on its `PATH`. For ARM, install `qemu-user-static-aarch64` and run containers with `--platform linux/arm64`. The Mac build can only be compiled (`GOOS=darwin go vet ./...`), not run, without a Mac.

---

[← burrow guide](README.md)
