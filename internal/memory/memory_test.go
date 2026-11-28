package memory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"burrow/internal/chat"
	"burrow/internal/dmr"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

func mem(t *testing.T) Memory {
	return Memory{Path: filepath.Join(t.TempDir(), "memory", "USER.md"), MaxTokens: 1500}
}

func TestLoadMissingIsEmpty(t *testing.T) {
	txt, over, err := mem(t).Load()
	require(t, err == nil && txt == "" && !over, txt, err)
}

func TestAppendCreatesHeaderAndPerms(t *testing.T) {
	m := mem(t)
	require(t, m.Append("Uses Fedora\nand dnf") == nil)
	b, _ := os.ReadFile(m.Path)
	require(t, string(b) == "# About me\n\n- Uses Fedora and dnf\n", string(b))
	fi, _ := os.Stat(m.Path)
	di, _ := os.Stat(filepath.Dir(m.Path))
	require(t, fi.Mode().Perm() == 0o600 && di.Mode().Perm() == 0o700, fi.Mode(), di.Mode())
}

func TestAppendSkipsDuplicateCaseInsensitive(t *testing.T) {
	m := mem(t)
	m.Append("Learning Go")
	m.Append("learning go")
	f, _ := m.Facts()
	require(t, len(f) == 1, f)
}

func TestAppendToFileWithoutTrailingNewline(t *testing.T) {
	m := mem(t)
	os.MkdirAll(filepath.Dir(m.Path), 0o700)
	os.WriteFile(m.Path, []byte("- a"), 0o600)
	m.Append("b")
	f, _ := m.Facts()
	require(t, len(f) == 2 && f[1] == "b", f)
}

func TestRemovePreservesHandEdits(t *testing.T) {
	m := mem(t)
	os.MkdirAll(filepath.Dir(m.Path), 0o700)
	body := "# About me\n\nI wrote this paragraph myself.\n\n- one\n- two\n- three\n"
	os.WriteFile(m.Path, []byte(body), 0o600)
	require(t, m.Remove(1) == nil)
	b, _ := os.ReadFile(m.Path)
	require(t, string(b) == "# About me\n\nI wrote this paragraph myself.\n\n- one\n- three\n", string(b))
	require(t, m.Remove(5) != nil)
}

func TestLoadOverCap(t *testing.T) {
	m := mem(t)
	m.MaxTokens = 10
	m.Append(strings.Repeat("x", 100))
	_, over, _ := m.Load()
	require(t, over)
}

func TestShouldReflectGates(t *testing.T) {
	ok, _ := ShouldReflect(1, chat.Caps{ParamsB: 8}, "ai/qwen3", false)
	require(t, !ok)
	ok, why := ShouldReflect(3, chat.Caps{ParamsB: 0.36}, "ai/smollm2", false)
	require(t, !ok && strings.Contains(why, "too small") && strings.Contains(why, "smollm2"), why)
	ok, _ = ShouldReflect(3, chat.Caps{ParamsB: 0.36}, "ai/smollm2", true)
	require(t, ok)
	ok, _ = ShouldReflect(3, chat.Caps{ParamsB: 4.02}, "ai/qwen3", false)
	require(t, ok)
}

type fake struct {
	out string
	got dmr.ChatRequest
}

func (f *fake) Stream(_ context.Context, r dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	f.got = r
	on(dmr.Delta{Content: f.out})
	return dmr.Usage{}, nil
}

var transcript = []dmr.Message{{Role: "user", Content: "I'm on Fedora learning Go"}, {Role: "assistant", Content: "Nice"}}

func TestReflectParsesWrappedJSON(t *testing.T) {
	f := &fake{out: "Sure!\n```json\n{\"facts\":[\"Uses Fedora\",\"Learning Go\",\"x\",\"y\"]}\n```"}
	facts, err := Reflect(context.Background(), f, "ai/qwen3", transcript, nil)
	require(t, err == nil && len(facts) == 3 && facts[0] == "Uses Fedora", facts, err)
	require(t, f.got.Model == "ai/qwen3" && f.got.ChatTemplateKwargs["enable_thinking"] == false &&
		f.got.MaxTokens == 300 && *f.got.Temperature == 0.2, f.got)
	require(t, strings.Contains(f.got.Messages[len(f.got.Messages)-1].Content, "learning Go"), f.got.Messages)
}

func TestReflectGarbageReturnsNil(t *testing.T) {
	facts, err := Reflect(context.Background(), &fake{out: "I don't know"}, "m", transcript, nil)
	require(t, err == nil && facts == nil, facts, err)
}

func TestReflectDropsExisting(t *testing.T) {
	f := &fake{out: `{"facts":["uses fedora","  ","Likes tea"]}`}
	facts, _ := Reflect(context.Background(), f, "m", transcript, []string{"Uses Fedora"})
	require(t, len(facts) == 1 && facts[0] == "Likes tea", facts)
}

func TestReflectAllowedForQwenInstruct(t *testing.T) {
	id := "docker.io/ai/qwen3:4b-instruct-2507"
	ok, why := ShouldReflect(3, chat.CapsFor(dmr.Model{ID: id}, nil, 8192), id, false)
	require(t, ok, why)
}
