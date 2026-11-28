package repl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"burrow/internal/chat"
	"burrow/internal/config"
	"burrow/internal/dmr"
	"burrow/internal/memory"
	"burrow/internal/store"
	"burrow/internal/ui"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

type fakeChat struct {
	mu      sync.Mutex
	replies []string // one per call; last repeats
	err     error
	calls   int
}

func (f *fakeChat) Stream(_ context.Context, r dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return dmr.Usage{}, f.err
	}
	out := f.replies[min(f.calls-1, len(f.replies)-1)]
	on(dmr.Delta{Content: out})
	return dmr.Usage{}, nil
}

type fakePickers struct {
	index   []int // answers for PickIndex, in order
	confirm bool
	edit    string
	asked   []string
}

func (p *fakePickers) PickModel([]dmr.Model, string) (string, error) {
	return "", errors.New("no picker")
}
func (p *fakePickers) PickEffort(chat.Effort) (chat.Effort, error) {
	return "", errors.New("no picker")
}
func (p *fakePickers) PickIndex(title string, items []string) (int, error) {
	p.asked = append(p.asked, title)
	if len(p.index) == 0 {
		return 0, errors.New("no answer")
	}
	i := p.index[0]
	p.index = p.index[1:]
	return i, nil
}
func (p *fakePickers) Confirm(string) (bool, error)         { return p.confirm, nil }
func (p *fakePickers) EditLine(_, s string) (string, error) { return p.edit, nil }

// dmrServer records _configure bodies and serves the real model list.
func dmrServer(t *testing.T, configured *[]string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/engines/v1/models":
			io.WriteString(w, `{"data":[{"id":"ai/qwen3:4b","dmr":{"parameters":"4.02 B","size":"2.3 GiB"}},{"id":"ai/smollm2","dmr":{"parameters":"361.82 M","size":"256.35 MiB"}},{"id":"ai/mistral:latest","dmr":{"parameters":"7.25 B","size":"4.07 GiB"}}]}`)
		case "/engines/_configure":
			b, _ := io.ReadAll(r.Body)
			*configured = append(*configured, string(b))
			w.WriteHeader(http.StatusAccepted)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newApp(t *testing.T, fc *fakeChat, model string) (*App, *bytes.Buffer, *[]string) {
	t.Helper()
	var configured []string
	srv := dmrServer(t, &configured)
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "b.db"))
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	var out bytes.Buffer
	cfg := config.Default()
	a := &App{
		Cfg:     cfg,
		Paths:   config.Paths{DB: filepath.Join(dir, "b.db"), MemoryFile: filepath.Join(dir, "memory", "USER.md"), ExportDir: filepath.Join(dir, "exports"), HistoryFile: filepath.Join(dir, "history")},
		DMR:     dmr.New(srv.URL),
		Store:   st,
		Mem:     memory.Memory{Path: filepath.Join(dir, "memory", "USER.md"), MaxTokens: 1500},
		Term:    ui.Term{Out: &out, Width: func() int { return 80 }, Height: func() int { return 24 }},
		Chat:    fc,
		Pickers: &fakePickers{},
		Getenv:  func(string) string { return "" },
	}
	require(t, a.RefreshModels(context.Background()) == nil)
	require(t, a.StartSession(context.Background(), model, false) == nil)
	return a, &out, &configured
}

func TestDispatchPrefixUnique(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	a.Sess.Send(context.Background(), "hello", func(dmr.Delta) {})
	handled, quit, err := Dispatch(context.Background(), a, "/exp")
	require(t, handled && !quit && err == nil, err)
	require(t, strings.Contains(out.String(), "saved"), out.String())
}

func TestDispatchAmbiguous(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	_, _, err := Dispatch(context.Background(), a, "/mod")
	require(t, err != nil && strings.Contains(err.Error(), "model") && strings.Contains(err.Error(), "models"), err)
}

func TestDispatchExactBeatsPrefix(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	_, _, err := Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, err == nil && a.Sess.Model == "ai/mistral:latest", err, a.Sess.Model, out.String())
}

func TestUnknownCommand(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	_, _, err := Dispatch(context.Background(), a, "/zzz")
	require(t, err != nil && strings.Contains(err.Error(), "/help"), err)
	handled, _, _ := Dispatch(context.Background(), a, "not a command")
	require(t, !handled)
}

func TestModelSwitchConfiguresContextOnce(t *testing.T) {
	a, _, configured := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	n := len(*configured)
	Dispatch(context.Background(), a, "/model ai/mistral")
	Dispatch(context.Background(), a, "/model ai/smollm2")
	Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, len(*configured) == n+1 && strings.Contains((*configured)[n], `"context-size":8192`), *configured)
}

func TestEffortCommandConfiguresBudget(t *testing.T) {
	a, out, configured := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/qwen3:4b")
	_, _, err := Dispatch(context.Background(), a, "/effort low")
	require(t, err == nil && a.Sess.Effort == chat.Low, err)
	last := (*configured)[len(*configured)-1]
	var body map[string]any
	json.Unmarshal([]byte(last), &body)
	require(t, strings.Contains(last, `"reasoning-budget":512`), last)
	require(t, strings.Contains(out.String(), "reloading"), out.String())
}

func TestEffortCommandNonThinkingNoConfigure(t *testing.T) {
	a, out, configured := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/mistral")
	n := len(*configured)
	_, _, err := Dispatch(context.Background(), a, "/effort high")
	require(t, err == nil && a.Sess.Effort == chat.High && len(*configured) == n, err, *configured)
	require(t, strings.Contains(out.String(), "4096"), out.String())
	_, _, err = Dispatch(context.Background(), a, "/effort max")
	require(t, err != nil)
}

func TestRememberAndForget(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	Dispatch(context.Background(), a, "/remember I use Fedora")
	Dispatch(context.Background(), a, "/remember I am learning Go")
	f, _ := a.Mem.Facts()
	require(t, len(f) == 2 && strings.Contains(a.Sess.MemoryText, "Fedora"), f, a.Sess.MemoryText)
	a.Pickers.(*fakePickers).index = []int{0}
	_, _, err := Dispatch(context.Background(), a, "/forget")
	require(t, err == nil, err)
	f, _ = a.Mem.Facts()
	require(t, len(f) == 1 && f[0] == "I am learning Go" && !strings.Contains(a.Sess.MemoryText, "Fedora"), f)
}

func TestMemoryNoEditorPrintsContents(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	a.Mem.Append("likes tea")
	_, _, err := Dispatch(context.Background(), a, "/memory")
	require(t, err == nil, err)
	require(t, strings.Contains(out.String(), a.Mem.Path) && strings.Contains(out.String(), "likes tea") && strings.Contains(out.String(), "/remember"), out.String())
}

func TestExportWritesFile(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"Use du"}}, "ai/smollm2")
	a.Sess.Send(context.Background(), "find big files", func(dmr.Delta) {})
	_, _, err := Dispatch(context.Background(), a, "/export")
	require(t, err == nil, err)
	files, _ := filepath.Glob(filepath.Join(a.Paths.ExportDir, "*-find-big-files.md"))
	require(t, len(files) == 1, files, out.String())
	b, _ := os.ReadFile(files[0])
	require(t, strings.Contains(string(b), "Use du") && strings.Contains(string(b), "## You"), string(b))
	p := filepath.Join(t.TempDir(), "last.md")
	Dispatch(context.Background(), a, "/export last "+p)
	b, _ = os.ReadFile(p)
	require(t, strings.Contains(string(b), "Use du") && !strings.Contains(string(b), "## You"), string(b))
}

func TestExportIncognitoRefuses(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"x"}}, "ai/smollm2")
	Dispatch(context.Background(), a, "/incognito")
	require(t, a.Sess.Incognito && a.Sess.MemoryText == "")
	_, _, err := Dispatch(context.Background(), a, "/export")
	require(t, err != nil && strings.Contains(err.Error(), "incognito"), err)
}

func TestResumeLoadsHistory(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"one"}}, "ai/smollm2")
	a.Sess.Send(context.Background(), "first", func(dmr.Delta) {})
	id := a.Sess.ID
	Dispatch(context.Background(), a, "/new")
	require(t, a.Sess.ID != id)
	_, _, err := Dispatch(context.Background(), a, "/resume "+id)
	require(t, err == nil && a.Sess.ID == id && len(a.Sess.History) == 2, err, a.Sess.History)
}

func TestEndSessionSkipsSmallModel(t *testing.T) {
	fc := &fakeChat{replies: []string{"a"}}
	a, out, _ := newApp(t, fc, "ai/smollm2")
	a.Sess.Send(context.Background(), "1", func(dmr.Delta) {})
	a.Sess.Send(context.Background(), "2", func(dmr.Delta) {})
	calls := fc.calls
	require(t, EndSession(context.Background(), a) == nil)
	require(t, fc.calls == calls && strings.Contains(out.String(), "too small"), fc.calls, out.String())
}

func TestEndSessionAppendsApproved(t *testing.T) {
	fc := &fakeChat{replies: []string{"a", "a", `{"facts":["Uses Fedora","Hates tabs"]}`}}
	a, _, _ := newApp(t, fc, "ai/qwen3:4b")
	a.Sess.Send(context.Background(), "1", func(dmr.Delta) {})
	a.Sess.Send(context.Background(), "2", func(dmr.Delta) {})
	a.Pickers.(*fakePickers).index = []int{0, 1} // yes to fact 1, no to fact 2
	require(t, EndSession(context.Background(), a) == nil)
	f, _ := a.Mem.Facts()
	require(t, len(f) == 1 && f[0] == "Uses Fedora", f)
}

func TestEndSessionIncognitoSkips(t *testing.T) {
	fc := &fakeChat{replies: []string{"a"}}
	a, _, _ := newApp(t, fc, "ai/qwen3:4b")
	a.StartSession(context.Background(), "ai/qwen3:4b", true)
	a.Sess.Send(context.Background(), "1", func(dmr.Delta) {})
	a.Sess.Send(context.Background(), "2", func(dmr.Delta) {})
	calls := fc.calls
	EndSession(context.Background(), a)
	require(t, fc.calls == calls)
}

func TestLoopSurvivesChatError(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{err: errors.New("model runner: boom")}, "ai/smollm2")
	a.In = strings.NewReader("hello\n/exit\n")
	require(t, Run(context.Background(), a) == nil)
	require(t, strings.Contains(out.String(), "boom"), out.String())
}

func TestLoopChatAndMultiline(t *testing.T) {
	fc := &fakeChat{replies: []string{"pong"}}
	a, out, _ := newApp(t, fc, "ai/smollm2")
	a.In = strings.NewReader("ping\n\"\"\"\nline one\nline two\n\"\"\"\n")
	require(t, Run(context.Background(), a) == nil) // EOF ends it
	require(t, strings.Contains(out.String(), "pong") && fc.calls == 2, out.String(), fc.calls)
	require(t, a.Sess.History[2].Content == "line one\nline two", a.Sess.History)
}

func TestCompleter(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"x"}}, "ai/smollm2")
	c := completer{a: a}
	got, n := c.Do([]rune("/mode"), 5)
	require(t, n == 4 && len(got) == 2, got, n) // "mode" -> model, models
	got, n = c.Do([]rune("/model ai/q"), 11)
	require(t, n == 4 && len(got) == 1 && string(got[0]) == "wen3:4b", got, n)
	got, n = c.Do([]rune("/model q"), 8)
	require(t, n == 1 && len(got) == 1 && string(got[0]) == "wen3:4b", got, n) // short names complete too
}
