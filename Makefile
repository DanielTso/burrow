VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test vet vuln install dist integration code-bench

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o burrow ./cmd/burrow

test:
	go test ./...

vet:
	go vet ./...

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

install: build
	install -Dm755 burrow $(HOME)/.local/bin/burrow

# Release binaries and their checksums, in dist/.
PLATFORMS := linux/amd64 linux/arm64 darwin/arm64 windows/amd64
dist:
	mkdir -p dist
	rm -f dist/burrow-* dist/SHA256SUMS
	for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o dist/burrow-$$os-$$arch$$ext ./cmd/burrow || exit 1; \
	done
	cd dist && sha256sum burrow-* > SHA256SUMS

integration:
	go test -tags integration -count=1 ./test/...

# The /code benchmark (needs Model Runner and the models; ~20-40 min).
# BUGS=1 for a harness check; BENCH_OUT=file keeps the TSV.
code-bench:
	BUGS=$(BUGS) BENCH_OUT=$(BENCH_OUT) BENCH_REPEAT=$(BENCH_REPEAT) go test -tags codebench -count=1 -timeout 3h -v -run TestCodeBench ./test/codebench/
