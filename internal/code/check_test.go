package code

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCheckArgvDefaultGoMod(t *testing.T) {
	dir := t.TempDir()
	a, err := CheckArgv("", dir)
	require(t, err == nil && a == nil, a, err)
	writeFile(t, filepath.Join(dir, "go.mod"), "module x\n", 0o644)
	a, err = CheckArgv("", dir)
	require(t, err == nil && slices.Equal(a, []string{"go", "build", "./..."}), a, err)
}

func TestCheckArgvRefusesShell(t *testing.T) {
	for _, c := range []string{"go build ./... | tee x", "make && rm -rf /", "go test $(pwd)", "ls *.go"} {
		_, err := CheckArgv(c, t.TempDir())
		require(t, err != nil && strings.Contains(err.Error(), "no shell"), c, err)
	}
	a, err := CheckArgv("make test", t.TempDir())
	require(t, err == nil && slices.Equal(a, []string{"make", "test"}), a, err)
}

func TestRunCheckOKAndFail(t *testing.T) {
	needTools(t, "true", "false", "sh")
	dir := t.TempDir()
	r := RunCheck(context.Background(), []string{"true"}, dir)
	require(t, r.OK && r.Err == nil, r)
	r = RunCheck(context.Background(), []string{"false"}, dir)
	require(t, !r.OK && r.Err == nil, r)
	r = RunCheck(context.Background(), []string{"no-such-binary-xyz"}, dir)
	require(t, !r.OK && r.Err != nil, r)
	r = RunCheck(context.Background(), []string{"sh", "-c", "echo out; echo err >&2; exit 1"}, dir)
	require(t, !r.OK && strings.Contains(r.Output, "out") && strings.Contains(r.Output, "err"), r)
}

func TestRunCheckCancel(t *testing.T) {
	needTools(t, "sleep")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	r := RunCheck(ctx, []string{"sleep", "30"}, t.TempDir())
	require(t, time.Since(start) < 2*time.Second && r.Err != nil && !r.OK, r, time.Since(start))
}
