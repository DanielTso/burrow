package repl

import (
	"context"
	"strings"
	"testing"

	"burrow/internal/catalog"
)

const hubSample = `[
 {"Name":"ai/gemma3n","Description":"","Backend":"llama.cpp","Size":4539054208},
 {"Name":"ai/smollm2","Description":"","Backend":"llama.cpp","Size":270601982},
 {"Name":"ai/qwen3-embedding","Description":"","Backend":"llama.cpp","Size":4676804928}
]`

func fakeHub(t *testing.T) *[]string {
	t.Helper()
	var argv []string
	old := browseRunner
	browseRunner = func(_ context.Context, a []string) ([]byte, error) { argv = a; return []byte(hubSample), nil }
	t.Cleanup(func() { browseRunner = old })
	return &argv
}

func TestBrowseOffersChatModelsAndDownloadsOne(t *testing.T) {
	argv := fakeHub(t)
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Term.Rich = true // the picker; plain terminals get a list
	p := a.Pickers.(*fakePickers)
	p.index, p.confirm = []int{0}, true
	var pulled string
	a.PullInBackground = func(ref string) { pulled = ref }
	handled, _, err := a.RunCommand(context.Background(), "/browse gemma")
	require(t, handled && err == nil, err)
	require(t, (*argv)[len(*argv)-1] == "gemma", "search words not passed:", *argv)
	require(t, pulled == "ai/gemma3n", "pulled", pulled)
	require(t, strings.Contains(p.asked[len(p.asked)-1], "ai/gemma3n"), p.asked)
}

func TestBrowseRowsSayWhatEachModelIs(t *testing.T) {
	fakeHub(t)
	a, out, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2") // plain terminal: a list
	require(t, cmdBrowse(context.Background(), a, "") == nil)
	s := out.String()
	require(t, strings.Contains(s, "gemma3n") && strings.Contains(s, "vision · audio"), s)
	require(t, strings.Contains(s, "smollm2") && strings.Contains(s, "downloaded"), "local model not marked:", s)
	require(t, !strings.Contains(s, "embedding"), "embedding model offered:", s)
	require(t, strings.Contains(s, "/pull"), "no hint how to download:", s)
}

func TestBrowseDownloadedModelIsNotPulledAgain(t *testing.T) {
	fakeHub(t)
	a, out, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Term.Rich = true
	p := a.Pickers.(*fakePickers)
	p.index, p.confirm = []int{1}, true // smollm2: sorted after gemma3n
	pulled := false
	a.PullInBackground = func(string) { pulled = true }
	require(t, cmdBrowse(context.Background(), a, "") == nil)
	require(t, !pulled && strings.Contains(out.String(), "already downloaded"), out.String())
}

func TestBrowseNeedsTheDockerCommand(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Getenv = func(k string) string {
		if k == "BURROW_DOCKER" {
			return "1"
		}
		return ""
	}
	err := cmdBrowse(context.Background(), a, "")
	require(t, err != nil && strings.Contains(err.Error(), "docker"), err)
}

var _ catalog.Runner = browseRunner
