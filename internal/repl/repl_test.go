package repl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

// selfInterrupt returns a func that sends this process Ctrl-C. Windows can't
// send that to its own process, so the test is skipped there.
func selfInterrupt(t *testing.T) func() {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows can't send Ctrl-C to its own process")
	}
	p, err := os.FindProcess(os.Getpid())
	require(t, err == nil, err)
	return func() { require(t, p.Signal(os.Interrupt) == nil, "couldn't send Ctrl-C") }
}

type fakeChat struct {
	mu      sync.Mutex
	replies []string // one per call; last repeats
	err     error
	calls   int
	got     []dmr.ChatRequest
}

func (f *fakeChat) Stream(_ context.Context, r dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.got = append(f.got, r)
	if f.err != nil {
		return dmr.Usage{}, f.err
	}
	out := f.replies[min(f.calls-1, len(f.replies)-1)]
	on(dmr.Delta{Content: out})
	return dmr.Usage{}, nil
}

type fakePickers struct {
	index   []int // answers for PickIndex, in order
	cancel  bool  // PickIndex answers as if Esc was pressed
	confirm bool
	edit    string
	asked   []string
	model   string            // PickModel's answer; empty: no picker
	notes   map[string]string // what PickModel was last given

	effort       chat.Effort // PickEffort's answer; empty: no picker
	effortTitle  string      // what PickEffort was last given
	effortLabels map[chat.Effort]string

	settings func(ui.Settings) ui.Settings // EditSettings' answer; nil: no picker
	choices  ui.SettingsChoices            // what EditSettings was last given
}

func (p *fakePickers) EditSettings(cur ui.Settings, ch ui.SettingsChoices) (ui.Settings, error) {
	p.choices = ch
	if p.settings == nil {
		return cur, errors.New("no picker")
	}
	return p.settings(cur), nil
}

func (p *fakePickers) PickModel(_ []dmr.Model, _ string, notes map[string]string) (string, error) {
	p.notes = notes
	if p.model == "" {
		return "", errors.New("no picker")
	}
	return p.model, nil
}
func (p *fakePickers) PickEffort(title string, _ chat.Effort, labels map[chat.Effort]string) (chat.Effort, error) {
	p.effortTitle, p.effortLabels = title, labels
	if p.effort == "" {
		return "", errors.New("no picker")
	}
	return p.effort, nil
}
func (p *fakePickers) PickIndex(title string, items []string) (int, error) {
	p.asked = append(p.asked, title)
	if p.cancel {
		return 0, ui.ErrCancelled
	}
	if len(p.index) == 0 {
		return 0, errors.New("no answer")
	}
	i := p.index[0]
	p.index = p.index[1:]
	return i, nil
}
func (p *fakePickers) Confirm(q string) (bool, error) {
	p.asked = append(p.asked, q)
	return p.confirm, nil
}
func (p *fakePickers) EditLine(_, s string) (string, error) { return p.edit, nil }

// dmrServer records _configure bodies and serves the real model list.
// fakeRunner is a fake Model Runner: it lists models, reports a stored
// context size on GET _configure, and records POST _configure bodies.
type fakeRunner struct {
	mu        sync.Mutex
	ctxSize   int  // what GET _configure reports (0: an empty list)
	getStatus int  // non-zero: GET _configure answers with this status
	busy      bool // POST _configure answers 409 until an unload
	posts     []string
	unloads   int
	unloaded  []string          // models named in unload requests
	unloadErr bool              // unload answers 500
	get       map[string]string // other GET paths -> JSON body (everything else 404s)
}

func (f *fakeRunner) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/engines/v1/models":
			io.WriteString(w, `{"data":[{"id":"ai/qwen3:4b","dmr":{"parameters":"4.02 B","size":"2.3 GiB"}},{"id":"ai/smollm2","dmr":{"parameters":"361.82 M","size":"256.35 MiB"}},{"id":"ai/mistral:latest","dmr":{"parameters":"7.25 B","size":"4.07 GiB"}}]}`)
		case "/engines/_configure":
			if r.Method == http.MethodGet {
				switch {
				case f.getStatus != 0:
					w.WriteHeader(f.getStatus)
				case f.ctxSize > 0:
					fmt.Fprintf(w, `[{"Model":%q,"Config":{"context-size":%d}}]`, r.URL.Query().Get("model"), f.ctxSize)
				default:
					io.WriteString(w, `[]`)
				}
				return
			}
			b, _ := io.ReadAll(r.Body)
			f.posts = append(f.posts, string(b))
			if f.busy {
				http.Error(w, "runner already active", http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusAccepted)
		case "/engines/unload":
			if f.unloadErr {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			var req struct {
				Models []string `json:"models"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			f.unloads++
			f.unloaded = append(f.unloaded, req.Models...)
			f.busy = false
			io.WriteString(w, `{"unloaded_runners":1}`)
		default:
			if body, ok := f.get[r.URL.Path]; ok && r.Method == http.MethodGet {
				io.WriteString(w, body)
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeRunner) postList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.posts...)
}

func newApp(t *testing.T, fc *fakeChat, model string) (*App, *bytes.Buffer, *[]string) {
	t.Helper()
	f := &fakeRunner{}
	a, out := newAppWith(t, fc, model, f, nil)
	return a, out, &f.posts
}

// newAppWith starts a session against runner f; cfg, if set, edits the config first.
func newAppWith(t *testing.T, fc *fakeChat, model string, f *fakeRunner, cfg func(*config.Config)) (*App, *bytes.Buffer) {
	t.Helper()
	srv := f.server(t)
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "b.db"))
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	var out bytes.Buffer
	c := config.Default()
	if cfg != nil {
		cfg(&c)
	}
	a := &App{
		Cfg:     c,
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
	return a, &out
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
	f := &fakeRunner{} // runner has nothing stored, config asks for 8192
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, func(c *config.Config) { c.Context = 8192 })
	Dispatch(context.Background(), a, "/model ai/mistral")
	Dispatch(context.Background(), a, "/model ai/smollm2")
	Dispatch(context.Background(), a, "/model ai/mistral")
	p := f.postList()
	require(t, len(p) == 2 && strings.Contains(p[1], `"context-size":8192`) && strings.Contains(p[1], "mistral"), p)
}

func TestEffortCommandConfiguresBudget(t *testing.T) {
	f := &fakeRunner{ctxSize: 32768}
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/qwen3:4b", f, nil)
	_, _, err := Dispatch(context.Background(), a, "/effort low")
	require(t, err == nil && a.Sess.Effort == chat.Low, err)
	last := f.postList()[len(f.postList())-1]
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

// A cut-off reply says how to get the rest: /effort high only where effort caps replies.
func TestCutOffHint(t *testing.T) {
	require(t, strings.Contains(cutOffHint(chat.Med, chat.Caps{}), "/effort high"), cutOffHint(chat.Med, chat.Caps{}))
	require(t, !strings.Contains(cutOffHint(chat.High, chat.Caps{}), "/effort"), "already high")
	require(t, !strings.Contains(cutOffHint(chat.Low, chat.Caps{Thinking: true}), "/effort"), "effort doesn't cap thinking models")
}

// Prefixes that ran a command before /search, /temp and /settings existed
// keep running it (spec: "Prefixes that work today").
func TestResolveCommandOlderWinsTies(t *testing.T) {
	for in, want := range map[string]string{"t": "think", "se": "sessions", "sea": "search", "te": "temp", "set": "settings", "model": "model"} {
		c, ok, _ := resolveCommand(in)
		require(t, ok && c.Name == want, in, c.Name)
	}
	_, ok, cands := resolveCommand("mod")
	require(t, !ok && len(cands) == 2, "two older commands still tie", cands)
	_, ok, cands = resolveCommand("zzz")
	require(t, !ok && len(cands) == 0)
}

func TestSearchCommandListsHits(t *testing.T) { // not Rich: prints, no picker
	a, out, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Sess.Send(context.Background(), "tell me about vulkan", func(dmr.Delta) {})
	_, _, err := Dispatch(context.Background(), a, "/search vulkan")
	require(t, err == nil && strings.Contains(out.String(), a.Sess.ID) && strings.Contains(out.String(), "[vulkan]"), err, out.String())
	require(t, strings.Contains(out.String(), "/resume <id> opens one"), out.String())
	require(t, len(a.Pickers.(*fakePickers).asked) == 0, "no picker without a rich terminal")
}

func TestSearchCommandOpensThePickedChat(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Term.Rich = true
	a.Sess.Send(context.Background(), "tell me about vulkan", func(dmr.Delta) {})
	id := a.Sess.ID
	Dispatch(context.Background(), a, "/new")
	a.Pickers.(*fakePickers).index = []int{0}
	_, _, err := Dispatch(context.Background(), a, "/search vulkan")
	require(t, err == nil && a.Sess.ID == id, err, a.Sess.ID, id)
}

func TestSearchCommandNoHitsAndEsc(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Sess.Send(context.Background(), "tell me about vulkan", func(dmr.Delta) {})
	_, _, err := Dispatch(context.Background(), a, "/search pizza")
	require(t, err == nil && strings.Contains(out.String(), "no saved chat mentions that"), err, out.String())
	a.Term.Rich = true
	id := a.Sess.ID
	_, _, err = Dispatch(context.Background(), a, "/search vulkan") // fake picker answers nothing: Esc
	require(t, err == nil && a.Sess.ID == id, err)
}

func TestSearchCommandNeedsWords(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	_, _, err := Dispatch(context.Background(), a, "/search")
	require(t, err != nil && strings.Contains(err.Error(), "usage: /search"), err)
}

func commandIndex(name string) int {
	for i, c := range Registry() {
		if c.Name == name {
			return i
		}
	}
	return -1
}

// A command that needs words is typed, not run; one that doesn't runs.
func TestCommandMenu(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	p := a.Pickers.(*fakePickers)
	p.index = []int{commandIndex("help"), commandIndex("search")}
	run, pre := a.CommandMenu()
	require(t, run == "/help" && pre == "", run, pre)
	run, pre = a.CommandMenu()
	require(t, run == "" && pre == "/search ", run, pre)
	run, pre = a.CommandMenu() // Esc
	require(t, run == "" && pre == "", run, pre)
	require(t, p.asked[0] == "Commands (/ filters)", p.asked)
}

// Through the loop: / picks /exit from the menu, and the loop quits.
func TestBareSlashRunsTheMenuChoice(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Pickers.(*fakePickers).index = []int{commandIndex("exit")}
	a.In = strings.NewReader("/\nnever sent\n")
	require(t, Run(context.Background(), a) == nil)
	require(t, a.Sess.UserTurns == 0, "the loop quit before the next line")
}

func TestTempCommand(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	ctx := context.Background()
	_, _, err := Dispatch(ctx, a, "/temp 0.2")
	require(t, err == nil && a.Sess.Temp != nil && *a.Sess.Temp == 0.2, err)
	require(t, strings.Contains(a.status(), "temp 0.2 (set)"), a.status())
	_, _, err = Dispatch(ctx, a, "/temp hot")
	require(t, err != nil && *a.Sess.Temp == 0.2, "a bad value changes nothing", err)
	a.Sess.Send(ctx, "hi", func(dmr.Delta) {})
	id := a.Sess.ID
	Dispatch(ctx, a, "/new")
	require(t, a.Sess.Temp != nil && *a.Sess.Temp == 0.2, "/new keeps it")
	Dispatch(ctx, a, "/temp auto")
	require(t, a.Sess.Temp == nil && !strings.Contains(a.status(), "(set)"), a.status())
	Dispatch(ctx, a, "/temp 1")
	Dispatch(ctx, a, "/resume "+id)
	require(t, a.Sess.ID == id && a.Sess.Temp != nil && *a.Sess.Temp == 1, "/resume keeps it")
}

func TestTempPicker(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Pickers.(*fakePickers).index = []int{1, 0}
	_, _, err := Dispatch(context.Background(), a, "/temp")
	require(t, err == nil && a.Sess.Temp != nil && *a.Sess.Temp == 0.2, err)
	_, _, err = Dispatch(context.Background(), a, "/temp")
	require(t, err == nil && a.Sess.Temp == nil, "auto clears it", err)
	_, _, err = Dispatch(context.Background(), a, "/temp") // Esc: unchanged
	require(t, err == nil && a.Sess.Temp == nil, err)
}

func TestCompleterOffersTempPresets(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{}, "ai/smollm2")
	got, _ := completer{a: a}.Do([]rune("/temp a"), 7)
	require(t, len(got) == 1 && string(got[0]) == "uto", got)
}

func TestMemoryOnOff(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	ctx := context.Background()
	require(t, os.MkdirAll(filepath.Dir(a.Mem.Path), 0o700) == nil)
	require(t, os.WriteFile(a.Mem.Path, []byte("# About me\n\n- likes Go\n"), 0o600) == nil)
	Dispatch(ctx, a, "/memory on")
	require(t, strings.Contains(a.Sess.MemoryText, "likes Go"), a.Sess.MemoryText)
	_, _, err := Dispatch(ctx, a, "/memory off")
	require(t, err == nil && a.Sess.MemoryText == "" && !strings.Contains(a.Sess.SystemPrompt(), "likes Go"), err)
	require(t, strings.Contains(a.status(), "memory off"), a.status())
	Dispatch(ctx, a, "/new")
	require(t, a.Sess.MemoryText == "", "off lasts the run")
	require(t, reflect(ctx, a, true) != nil, "no reflection while off")
	Dispatch(ctx, a, "/memory on")
	require(t, strings.Contains(a.Sess.MemoryText, "likes Go"), a.Sess.MemoryText)
	Dispatch(ctx, a, "/incognito")
	_, _, err = Dispatch(ctx, a, "/memory on")
	require(t, err != nil && strings.Contains(err.Error(), "incognito") && a.Sess.MemoryText == "", err)
	_, _, err = Dispatch(ctx, a, "/memory maybe")
	require(t, err != nil && strings.Contains(err.Error(), "usage: /memory [on|off]"), err)
	got, _ := completer{a: a}.Do([]rune("/memory o"), 9)
	require(t, len(got) == 2, got)
}

// The picker says what each level does on this model.
func TestEffortPickerLabels(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	p := a.Pickers.(*fakePickers)
	p.effort = chat.High
	_, _, err := Dispatch(context.Background(), a, "/effort")
	require(t, err == nil && a.Sess.Effort == chat.High, err)
	require(t, p.effortTitle == "Effort for smollm2", p.effortTitle)
	require(t, p.effortLabels[chat.High] == "≈4096 tokens · temp 0.8", p.effortLabels)

	a, _, _ = newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/qwen3:4b")
	p = a.Pickers.(*fakePickers)
	Dispatch(context.Background(), a, "/effort")
	require(t, p.effortLabels[chat.Med] == "thinking · budget 2048", p.effortLabels)
}

func TestSettingsAppliesOnlyWhatChanged(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Term.Rich = true
	p := a.Pickers.(*fakePickers)
	p.settings = func(s ui.Settings) ui.Settings {
		s.Effort, s.Temp, s.ThinkAlways = chat.High, "0.2", true
		return s
	}
	_, _, err := Dispatch(context.Background(), a, "/settings")
	require(t, err == nil, err)
	require(t, a.Sess.Effort == chat.High && a.Sess.Temp != nil && *a.Sess.Temp == 0.2 && a.ThinkAlways && a.Sess.Model == "ai/smollm2", a.Sess.Effort, a.Sess.Temp)
	require(t, !strings.Contains(out.String(), "switched to"), "the model didn't change, so it isn't re-applied", out.String())
	require(t, p.choices.EffortLabels[chat.High] == "≈4096 tokens · temp 0.8" && len(p.choices.Models) == 3 && p.choices.Temps[0] == "auto", p.choices)
}

func TestSettingsStopsAtTheFirstFailure(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Term.Rich = true
	a.Pickers.(*fakePickers).settings = func(s ui.Settings) ui.Settings {
		s.Model, s.Effort = "ai/nope", chat.High
		return s
	}
	_, _, err := Dispatch(context.Background(), a, "/settings")
	require(t, err != nil && strings.Contains(err.Error(), "(applied: nothing)") && a.Sess.Effort != chat.High, err)

	a.Pickers.(*fakePickers).settings = func(s ui.Settings) ui.Settings {
		s.Effort, s.Memory = chat.High, true
		return s
	}
	Dispatch(context.Background(), a, "/incognito")
	_, _, err = Dispatch(context.Background(), a, "/settings")
	require(t, err != nil && strings.Contains(err.Error(), "(applied: effort)") && a.Sess.Effort == chat.High, err)
}

// A temperature set by hand that isn't a preset is still offered, and kept.
func TestSettingsKeepsAnOddTemp(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Term.Rich = true
	Dispatch(context.Background(), a, "/temp 0.35")
	p := a.Pickers.(*fakePickers)
	p.settings = func(s ui.Settings) ui.Settings { return s }
	_, _, err := Dispatch(context.Background(), a, "/settings")
	require(t, err == nil && *a.Sess.Temp == 0.35 && slices.Contains(p.choices.Temps, "0.35"), err, p.choices.Temps)
}

func TestSettingsWithoutATerminalPrintsThem(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	_, _, err := Dispatch(context.Background(), a, "/settings")
	for _, want := range []string{"model", "ai/smollm2", "effort", "med", "temperature", "auto", "memory", "thinking"} {
		require(t, err == nil && strings.Contains(out.String(), want), want, err, out.String())
	}
}

func TestStatusShowsContextUse(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	win := a.Sess.Caps.Context
	require(t, win > 0 && strings.Contains(a.status(), "≈") && strings.Contains(a.status(), " / "+fmt.Sprint(win/1024)+"k"+" used"), a.status())
}

// The current model is always a choice: the form would otherwise select the
// first listed model and switch to it on submit (Final review M3).
func TestSettingsOffersAModelThatLeftTheList(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Term.Rich = true
	a.Models = slices.DeleteFunc(slices.Clone(a.Models), func(m dmr.Model) bool { return m.ID == "ai/smollm2" })
	p := a.Pickers.(*fakePickers)
	p.settings = func(s ui.Settings) ui.Settings { return s }
	Dispatch(context.Background(), a, "/settings")
	require(t, slices.ContainsFunc(p.choices.Models, func(m dmr.Model) bool { return m.ID == "ai/smollm2" }), p.choices.Models)
}

// Closing a picker with Esc is a choice, not an error: a dim note, no ✗.
func TestCancelledPickerIsNotAnError(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Sess.Send(context.Background(), "hi", func(dmr.Delta) {})
	a.Pickers.(*fakePickers).cancel = true
	handled, _, err := a.command(context.Background(), "/resume")
	require(t, handled && err == nil && strings.Contains(out.String(), "cancelled"), err, out.String())
}

// TUI hooks: RunCommand cancels on its own context, not on SIGINT.
func TestRunCommandCancelledContext(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Sess.Send(context.Background(), "hi", func(dmr.Delta) {})
	a.Pickers.(*fakePickers).cancel = true
	handled, quit, err := a.RunCommand(context.Background(), "/resume")
	require(t, handled && !quit && err == nil && strings.Contains(out.String(), "cancelled"), err, out.String())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = a.RunCommand(ctx, "/pull ai/whatever")
	require(t, err != nil && err.Error() == "cancelled", err)
}

func TestSnapshotReadsTheChat(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	tmp := 0.2
	a.Sess.Temp = &tmp
	s := a.Snapshot()
	require(t, s.Model == "ai/smollm2" && s.Temp == "0.2" && s.Window > 0 && s.Estimated, s)
	require(t, len(s.Models) == len(a.Models), s.Models)
	require(t, s.Memory == a.Cfg.Memory.Enabled, s.Memory)
}

type diffPickers struct {
	*fakePickers
	shown string
}

func (d *diffPickers) ConfirmDiff(diff string) (bool, error) { d.shown = diff; return true, nil }

func TestDiffGoesToPickersThatShowIt(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	d := &diffPickers{fakePickers: &fakePickers{}}
	a.Pickers = d
	ok, err := replUI{a}.ConfirmDiff("+new\n")
	require(t, ok && err == nil && d.shown == "+new\n", ok, err, d.shown)
	require(t, !strings.Contains(out.String(), "+new"), "diff printed inline too")
}

// gpt-oss's effort travels with each message: /effort must not reload it
// (no _configure) or ask about a reload.
func TestEffortOnGptOssDoesNotReload(t *testing.T) {
	a, out, posts := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	a.Sess.Model, a.Sess.Caps = "ai/gpt-oss", chat.CapsFor(dmr.Model{ID: "ai/gpt-oss"}, nil, 8192)
	before := len(*posts)
	require(t, cmdEffort(context.Background(), a, "high") == nil)
	require(t, len(*posts) == before, "reloaded:", (*posts)[before:])
	require(t, len(a.Pickers.(*fakePickers).asked) == 0, "asked:", a.Pickers.(*fakePickers).asked)
	require(t, strings.Contains(out.String(), "thinking high"), out.String())
}
