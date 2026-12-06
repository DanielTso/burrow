package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"burrow/internal/chat"
	"burrow/internal/config"
	"burrow/internal/dmr"
	"burrow/internal/hw"
	"burrow/internal/repl"
	"burrow/internal/store"
	"burrow/internal/ui"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

func plainTranscript(rendered *int) *transcript {
	return &transcript{
		render: func(md string, w int) (string, error) {
			if rendered != nil {
				*rendered++
			}
			return "[" + strings.TrimSpace(md) + "]\n", nil
		},
		accent: func(s string) string { return s },
		dim:    func(s string) string { return s },
	}
}

func TestWriteRedrawsLineOnCarriageReturn(t *testing.T) {
	tr := plainTranscript(nil)
	tr.write("pulling\n")
	tr.write("\r\x1b[K⠋ 10%")
	tr.write("\r\x1b[K⠙ 50%")
	tr.write("\r\x1b[K")
	tr.write("✓ done\n")
	got := tr.view(80)
	require(t, got == "pulling\n✓ done", "got", got)
}

func TestWriteKeepsColoursDropsCursorMoves(t *testing.T) {
	tr := plainTranscript(nil)
	tr.write("\x1b[2A\x1b[J\x1b[31mred\x1b[0m\x07\n")
	got := tr.view(80)
	require(t, got == "\x1b[31mred\x1b[0m", "got", got)
}

func TestWriteTurnsOSC52IntoClipboard(t *testing.T) {
	tr := plainTranscript(nil)
	var b strings.Builder
	ui.OSC52(&b, "copy me")
	clips := tr.write(b.String() + "✓ copied\n")
	require(t, len(clips) == 1 && clips[0] == "copy me", "clips", clips)
	require(t, tr.view(80) == "✓ copied", "view", tr.view(80))
}

func TestNotesAndMessagesStaySeparate(t *testing.T) {
	tr := plainTranscript(nil)
	tr.write("one\n")
	tr.addUser("hi")
	tr.write("two\n")
	require(t, len(tr.entries) == 3, "entries", len(tr.entries))
	require(t, tr.view(80) == "one\n\n› hi\n\ntwo", "view", tr.view(80))
}

func TestAnswerRendersFinishedBlocksOnce(t *testing.T) {
	var rendered []string
	tr := plainTranscript(nil)
	base := tr.render
	tr.render = func(md string, w int) (string, error) { rendered = append(rendered, md); return base(md, w) }
	e := tr.startAnswer()
	e.md = "first para\n\nsecond"
	got := tr.view(80)
	require(t, got == "[first para]\n\n[second]", "streaming", got)
	e.md += " still going"
	e.dirty = true
	got = tr.view(80)
	require(t, got == "[first para]\n\n[second still going]", "unfinished block not formatted live:", got)
	n := 0
	for _, r := range rendered {
		if strings.Contains(r, "first para") {
			n++
		}
	}
	require(t, n == 1, "finished block rendered", n, "times")
	e.done, e.dirty = true, true
	got = tr.view(80)
	require(t, got == "[first para]\n\n[second still going]", "done", got)
}

// newTestModel is a sized model with a jobs channel to inspect.
func newTestModel(t *testing.T) (*model, chan job) {
	t.Helper()
	st, err := store.Open(":memory:")
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	a := &repl.App{Store: st, Term: ui.Term{Style: "dark", Rich: true}, Paths: config.Paths{}}
	jobs := make(chan job, 16)
	w := &atomic.Int64{}
	w.Store(80)
	m := newModel(a, jobs, w)
	m.send = func(tea.Msg) {}
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	return m, jobs
}

func press(m *model, keys ...string) {
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "tab":
			msg = tea.KeyPressMsg{Code: tea.KeyTab}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "ctrl+c":
			msg = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
		case "ctrl+d":
			msg = tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}
		default:
			for _, r := range k {
				m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			continue
		}
		m.Update(msg)
	}
}

func TestEnterSendsAndEchoes(t *testing.T) {
	m, jobs := newTestModel(t)
	press(m, "hello", "enter")
	require(t, len(jobs) == 1, "jobs", len(jobs))
	j := <-jobs
	require(t, j.kind == jobText && j.text == "hello", j)
	require(t, m.input.Value() == "", "input not cleared")
	require(t, strings.Contains(stripANSI(m.tr.view(80)), "› hello"), m.tr.view(80))
}

func TestEnterWhileBusyKeepsTheText(t *testing.T) {
	m, jobs := newTestModel(t)
	m.pending = 1
	press(m, "later", "enter")
	require(t, len(jobs) == 0, "sent while busy")
	require(t, m.input.Value() == "later", "input", m.input.Value())
	require(t, strings.Contains(m.note, "busy"), m.note)
}

func TestBareSlashOpensTheCommandList(t *testing.T) {
	m, jobs := newTestModel(t)
	press(m, "/", "enter")
	require(t, len(jobs) == 1 && (<-jobs).kind == jobMenu)
}

func TestTabCompletesCommandsAndArguments(t *testing.T) {
	m, _ := newTestModel(t)
	press(m, "/eff", "tab")
	require(t, m.input.Value() == "/effort ", "got", m.input.Value())
	press(m, "h", "tab")
	require(t, m.input.Value() == "/effort high ", "got", m.input.Value())
	require(t, m.focus == inInput, "focus moved")
}

func TestTabOnPlainTextMovesFocus(t *testing.T) {
	m, _ := newTestModel(t)
	press(m, "tab")
	require(t, m.focus == inChats, "focus", m.focus)
	press(m, "esc")
	require(t, m.focus == inInput, "focus", m.focus)
}

func TestCtrlCStopsTheJobThenQuitsWhenIdle(t *testing.T) {
	m, jobs := newTestModel(t)
	stopped := false
	m.pending, m.cancel = 1, func() { stopped = true }
	press(m, "ctrl+c")
	require(t, stopped, "running job not cancelled")
	m.Update(jobDoneMsg{})
	press(m, "ctrl+c")
	require(t, len(jobs) == 0, "one Ctrl-C at idle quit")
	press(m, "ctrl+c")
	require(t, len(jobs) == 1 && (<-jobs).kind == jobQuit, "second Ctrl-C didn't quit")
}

func TestFormModalAnswersTheWorker(t *testing.T) {
	m, _ := newTestModel(t)
	f, v := ui.ConfirmForm("sure?")
	done := make(chan error, 1)
	m.Update(formMsg{f, done})
	require(t, m.form != nil, "no modal")
	require(t, strings.Contains(m.render(), "sure?"), "modal not drawn")
	press(m, "esc")
	require(t, errors.Is(<-done, huh.ErrUserAborted), "esc didn't cancel")
	require(t, m.form == nil && !*v, "modal still open")
}

func TestDiffPaneAsksApplyOrNot(t *testing.T) {
	for key, want := range map[string]diffAnswer{"y": {ok: true}, "n": {}, "esc": {err: huh.ErrUserAborted}} {
		m, _ := newTestModel(t)
		done := make(chan diffAnswer, 1)
		m.Update(diffMsg{"--- a/x\n+++ b/x\n@@ -1 +1 @@\n-old\n+new\n", done})
		require(t, strings.Contains(m.render(), "+new"), "diff not shown")
		press(m, key)
		got := <-done
		require(t, got.ok == want.ok && errors.Is(got.err, want.err), key, got)
		require(t, m.diff == nil, "pane still open")
	}
}

func TestReasoningGoesToTheThinkingPane(t *testing.T) {
	m, _ := newTestModel(t)
	m.snap.ThinkAlways = true
	m.Update(turnStartMsg{used: 100})
	m.Update(deltaMsg{Reasoning: "hmm, "})
	m.Update(deltaMsg{Reasoning: "let me see"})
	require(t, m.thinkOpen, "pane didn't open with think always")
	require(t, strings.Contains(m.render(), "let me see"), "reasoning not shown")
	m.Update(deltaMsg{Content: "Answer."})
	m.Update(turnEndMsg{})
	a := m.tr.lastAnswer()
	require(t, a != nil && a.done && strings.HasPrefix(a.thought, "▸ thought for"), a)
	require(t, !strings.Contains(m.tr.view(80), "let me see"), "reasoning leaked into the answer")
}

func TestThinkingStaysHiddenOnAuto(t *testing.T) {
	m, _ := newTestModel(t)
	m.Update(turnStartMsg{})
	m.Update(deltaMsg{Reasoning: "secret"})
	m.Update(deltaMsg{Content: "Hi"})
	require(t, !m.thinkOpen && !strings.Contains(m.render(), "secret"), "pane opened on auto")
	require(t, strings.Contains(m.tr.lastAnswer().thought, "Ctrl-T"), m.tr.lastAnswer().thought)
}

func TestLiveContextGaugeCountsTheReply(t *testing.T) {
	m, _ := newTestModel(t)
	m.snap = repl.Snapshot{Model: "ai/x", Window: 1000, Used: 10}
	m.Update(turnStartMsg{used: 500})
	for range 300 {
		m.Update(deltaMsg{Content: "a"})
	}
	require(t, strings.Contains(strings.Join(m.dashboard(32), "\n"), "≈800 / 1000"), m.dashboard(32))
}

func TestNarrowScreenHidesSidebars(t *testing.T) {
	m, _ := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 30})
	l, c, r := m.columns()
	require(t, l == 0 && r == 0 && c == 70, l, c, r)
	for _, line := range strings.Split(m.render(), "\n") {
		require(t, ansiWidth(line) <= 70, "line too wide:", line)
	}
}

func ansiWidth(s string) int { return len([]rune(stripANSI(s))) }

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// fakeChat streams a fixed reply.
type fakeChat struct{ reply string }

func (f fakeChat) Stream(_ context.Context, _ dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	for _, w := range strings.SplitAfter(f.reply, " ") {
		on(dmr.Delta{Content: w})
	}
	return dmr.Usage{PromptTokens: 20, CompletionTokens: 3, FinishReason: "stop"}, nil
}

// newTestWorker runs a worker over an App with a fake model and collects
// what it sends.
func newTestWorker(t *testing.T) (chan<- job, <-chan tea.Msg) {
	t.Helper()
	st, err := store.Open(":memory:")
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	msgs := make(chan tea.Msg, 256)
	send := func(m tea.Msg) { msgs <- m }
	sess, _ := chat.NewSession(st, fakeChat{"one two three"}, "ai/x", chat.Caps{Context: 8192}, chat.Med, "", false)
	a := &repl.App{
		Store: st, Sess: sess, DMR: dmr.New("http://127.0.0.1:1"),
		Getenv: func(string) string { return "" },
		Term:   ui.Term{Out: sendWriter(send), Width: func() int { return 80 }, Style: "dark"},
	}
	a.Pickers = pickers{send}
	jobs := make(chan job, 4)
	w := &worker{a: a, send: send, start: func(context.Context) error { return nil }}
	go w.loop(jobs)
	t.Cleanup(func() { close(jobs) })
	return jobs, msgs
}

// until collects messages up to and including the first done or quit.
func until(t *testing.T, msgs <-chan tea.Msg) []tea.Msg {
	t.Helper()
	var got []tea.Msg
	for {
		select {
		case m := <-msgs:
			got = append(got, m)
			switch m.(type) {
			case jobDoneMsg, quitMsg:
				return got
			}
		case <-time.After(5 * time.Second):
			t.Fatal("worker never finished; got", got)
		}
	}
}

func TestWorkerStreamsAReply(t *testing.T) {
	jobs, msgs := newTestWorker(t)
	jobs <- job{kind: jobText, text: "count to three"}
	got := until(t, msgs)
	var order []string
	var text, out strings.Builder
	for _, m := range got {
		switch m := m.(type) {
		case turnStartMsg:
			order = append(order, "start")
		case deltaMsg:
			text.WriteString(m.Content)
		case turnEndMsg:
			order = append(order, "end")
		case outMsg:
			out.WriteString(string(m))
		}
	}
	require(t, strings.Join(order, ",") == "start,end", order)
	require(t, text.String() == "one two three", text.String())
	require(t, strings.Contains(out.String(), "3 tokens"), "no stats:", out.String())
	done := got[len(got)-1].(jobDoneMsg)
	require(t, done.snap.Model == "ai/x" && !done.snap.Estimated && done.snap.Used == 23, done.snap)
}

func TestWorkerRunsCommandsAndHelpAddsKeys(t *testing.T) {
	jobs, msgs := newTestWorker(t)
	jobs <- job{kind: jobText, text: "/temp 0.2"}
	got := until(t, msgs)
	require(t, got[len(got)-1].(jobDoneMsg).snap.Temp == "0.2", "temp not applied")
	jobs <- job{kind: jobText, text: "/help"}
	var out strings.Builder
	for _, m := range until(t, msgs) {
		if o, ok := m.(outMsg); ok {
			out.WriteString(string(o))
		}
	}
	require(t, strings.Contains(out.String(), "/settings") && strings.Contains(out.String(), "Ctrl-T"), out.String())
}

func TestWorkerPickerWaitsForTheAnswer(t *testing.T) {
	jobs, msgs := newTestWorker(t)
	jobs <- job{kind: jobText, text: "/temp"} // opens the presets picker
	var form formMsg
	for form.done == nil {
		select {
		case m := <-msgs:
			if f, ok := m.(formMsg); ok {
				form = f
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no picker")
		}
	}
	select {
	case m := <-msgs:
		t.Fatal("worker went on before the answer:", m)
	case <-time.After(50 * time.Millisecond):
	}
	form.done <- huh.ErrUserAborted
	got := until(t, msgs)
	require(t, got[len(got)-1].(jobDoneMsg).snap.Temp == "auto", "Esc changed the temperature")
}

func TestWorkerQuitEndsTheLoop(t *testing.T) {
	jobs, msgs := newTestWorker(t)
	jobs <- job{kind: jobText, text: "/exit"}
	got := until(t, msgs)
	q, ok := got[len(got)-1].(quitMsg)
	require(t, ok && q.err == nil, got[len(got)-1])
}

// Final review I1: a panic in a job must close the TUI with an error, so
// Bubble Tea restores the terminal, not kill the process in raw mode.
func TestWorkerPanicClosesTheTUI(t *testing.T) {
	msgs := make(chan tea.Msg, 16)
	send := func(m tea.Msg) { msgs <- m }
	a := &repl.App{Term: ui.Term{Out: sendWriter(send)}}
	w := &worker{a: a, send: send, start: func(context.Context) error { panic("boom") }}
	jobs := make(chan job, 1)
	jobs <- job{kind: jobStart}
	go w.loop(jobs)
	got := until(t, msgs)
	q, ok := got[len(got)-1].(quitMsg)
	require(t, ok && q.err != nil && strings.Contains(q.err.Error(), "boom"), got)
}

// Final review I2: hiding a pane takes focus back to the input.
func TestHidingAPaneMovesFocusToTheInput(t *testing.T) {
	m, jobs := newTestModel(t)
	m.snap.Models = []repl.ModelRow{{ID: "ai/x"}}
	m.focusOn(inModels)
	m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	require(t, m.focus == inInput, "focus", m.focus)
	press(m, "enter")
	require(t, len(jobs) == 0, "Enter acted on a hidden pane")
	m.focusOn(inChats)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 30}) // too narrow for the sidebar
	require(t, m.focus == inInput, "focus after shrinking", m.focus)
}

// Final review I3: a snippet from a multi-line message stays one row.
func TestMultiLineSnippetKeepsTheSidebarShape(t *testing.T) {
	m, _ := newTestModel(t)
	m.chats = []chatRow{{id: "1", title: "t", snippet: "first\nsecond\n\nthird " + store.HitStart + "fox" + store.HitEnd}}
	lines := strings.Split(m.chatsPanel(chatsWidth, 20), "\n")
	require(t, len(lines) == 20, "rows", len(lines))
}

// Final review I5: the whole frame fits a short terminal, input included.
func TestShortTerminalKeepsFooterAndInput(t *testing.T) {
	for _, h := range []int{10, 14, 22} {
		m, _ := newTestModel(t)
		m.snap = repl.Snapshot{Model: "ai/x", Window: 8192}
		m.Update(tea.WindowSizeMsg{Width: 150, Height: h})
		press(m, "/")
		lines := strings.Split(m.render(), "\n")
		require(t, len(lines) == h, h, "rows", len(lines))
		require(t, strings.Contains(stripANSI(m.render()), "› /"), h, "input pushed off screen")
	}
}

func TestTabOnUnknownCommandStaysInTheInput(t *testing.T) {
	m, _ := newTestModel(t)
	press(m, "/zzz", "tab")
	require(t, m.focus == inInput, "focus", m.focus)
}

func TestCtrlYWaitsWhileBusy(t *testing.T) {
	m, jobs := newTestModel(t)
	m.pending = 1
	m.Update(tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
	require(t, len(jobs) == 0, "copy queued during a reply")
}

func TestWaitingShowsUntilTheFirstToken(t *testing.T) {
	m, _ := newTestModel(t)
	m.snap.Model = "ai/x"
	m.Update(turnStartMsg{})
	require(t, strings.Contains(m.tr.view(80), "waiting for x"), m.tr.view(80))
	m.Update(deltaMsg{Content: "Hi"})
	require(t, !strings.Contains(m.tr.view(80), "waiting"), m.tr.view(80))
}

func TestGaugeCountsOnlyTheAnswer(t *testing.T) {
	m, _ := newTestModel(t)
	m.snap = repl.Snapshot{Model: "ai/x", Window: 1000}
	m.Update(turnStartMsg{used: 100})
	for range 200 {
		m.Update(deltaMsg{Reasoning: "r"})
	}
	m.Update(deltaMsg{Content: "a"})
	require(t, strings.Contains(strings.Join(m.dashboard(32), "\n"), "≈101 / 1000"), m.dashboard(32))
}

func TestCRLFIsANewLine(t *testing.T) {
	tr := plainTranscript(nil)
	tr.write("error: bad\r\nnext\n")
	require(t, tr.view(80) == "error: bad\nnext", tr.view(80))
}

func TestQuitWarnsAboutARunningDownload(t *testing.T) {
	m, jobs := newTestModel(t)
	m.pulls = []*pull{{ref: "ai/big", cancel: func() {}}}
	press(m, "ctrl+d")
	require(t, len(jobs) == 0 && strings.Contains(m.note, "download"), m.note)
	press(m, "ctrl+d")
	require(t, len(jobs) == 1, "second Ctrl-D didn't quit")
}

// Final review M9: what the end-of-chat questions print survives leaving
// the full screen.
func TestOutputWhileClosingIsKept(t *testing.T) {
	m, _ := newTestModel(t)
	m.Update(outMsg("earlier\n"))
	press(m, "ctrl+d")
	m.Update(outMsg("remembered 1 new thing\n"))
	got := m.tail()
	require(t, strings.Contains(got, "remembered 1") && !strings.Contains(got, "earlier"), got)
}

// The machine panel keeps its height when the first sample arrives, so
// the side panels don't hide and reappear on a short terminal.
func TestMachinePanelHeightIsStable(t *testing.T) {
	m, _ := newTestModel(t)
	m.snap.HW = &hw.Memory{Budget: 8 << 30, Desc: "test GPU"}
	before := len(m.machine(32))
	m.Update(machineMsg{usage: hw.Usage{GPUUsed: 1 << 30, RAMFree: 4 << 30}, ok: true})
	require(t, len(m.machine(32)) == before, before, len(m.machine(32)))
}

func TestAltTOpensTheTemperaturePicker(t *testing.T) {
	m, jobs := newTestModel(t)
	m.Update(tea.KeyPressMsg{Code: 't', Mod: tea.ModAlt})
	require(t, len(jobs) == 1, "jobs", len(jobs))
	j := <-jobs
	require(t, j.kind == jobText && j.text == "/temp", j)
	m.pending = 1
	m.Update(tea.KeyPressMsg{Code: 't', Mod: tea.ModAlt})
	require(t, len(jobs) == 0 && strings.Contains(m.note, "busy"), "queued while busy", m.note)
}

func TestModelsPanelBOpensBrowse(t *testing.T) {
	m, jobs := newTestModel(t)
	m.focusOn(inModels)
	press(m, "b")
	require(t, len(jobs) == 1, "jobs", len(jobs))
	j := <-jobs
	require(t, j.kind == jobText && j.text == "/browse", j)
	require(t, m.focus == inInput, "focus stayed on models")
}

func TestBrowsePickDownloadsInTheBackground(t *testing.T) {
	m, jobs := newTestModel(t)
	m.app.DMR = dmr.New("http://127.0.0.1:1") // refuses: the pull fails fast
	m.Update(bgPullMsg("ai/gemma3n"))
	require(t, len(m.pulls) == 1 && m.pulls[0].ref == "ai/gemma3n", m.pulls)
	require(t, len(jobs) == 0, "a background pull took the worker")
}

func TestViewOpensAScrollablePane(t *testing.T) {
	m, _ := newTestModel(t)
	var body strings.Builder
	body.WriteString("# Guide\n\nUses \\(a \\times b\\).\n\n")
	for i := range 80 {
		body.WriteString("line " + string(rune('a'+i%26)) + "\n\n")
	}
	_, cmd := m.Update(docMsg{title: "guide.md", markdown: body.String()})
	m.Update(cmd()) // the background format
	s := stripANSI(m.render())
	require(t, strings.Contains(s, "guide.md") && strings.Contains(s, "Guide") && strings.Contains(s, "a × b"), s)
	top := m.doc.vp.YOffset()
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	require(t, m.doc.vp.YOffset() > top, "PgDn didn't scroll")
	press(m, "esc")
	require(t, m.doc == nil, "Esc didn't close")
}

func TestPickersViewDocumentDoesNotWait(t *testing.T) {
	msgs := make(chan tea.Msg, 1)
	p := pickers{func(m tea.Msg) { msgs <- m }}
	require(t, p.ViewDocument("a.md", "# A") == nil)
	d, ok := (<-msgs).(docMsg)
	require(t, ok && d.title == "a.md" && d.markdown == "# A", d)
}

func TestTabCompletesViewPaths(t *testing.T) {
	m, _ := newTestModel(t)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "docs"), 0o755)
	os.WriteFile(filepath.Join(dir, "docs", "guide.md"), []byte("# g"), 0o644)
	m.app.Cwd, m.app.Getenv = dir, func(string) string { return "" }
	press(m, "/view do", "tab")
	require(t, m.input.Value() == "/view docs/", "got", m.input.Value())
	press(m, "g", "tab")
	require(t, m.input.Value() == "/view docs/guide.md ", "got", m.input.Value())
}

// A tool step printed while the reply is being written shows above it.
func TestToolStepsShowAboveTheLiveAnswer(t *testing.T) {
	m, _ := newTestModel(t)
	m.Update(turnStartMsg{})
	m.Update(outMsg("🔎 searching: go release\n"))
	m.Update(deltaMsg{Content: "Go 1.27.4."})
	m.Update(turnEndMsg{})
	m.Update(outMsg("sources:\n"))
	v := stripANSI(m.tr.view(80))
	s, a, src := strings.Index(v, "searching"), strings.Index(v, "Go 1.27.4"), strings.Index(v, "sources")
	require(t, s >= 0 && a > s && src > a, "order wrong:\n", v)
}

func TestDashboardShowsWeb(t *testing.T) {
	m, _ := newTestModel(t)
	m.snap = repl.Snapshot{Model: "ai/x", Window: 8192, Web: "tavily · auto"}
	require(t, strings.Contains(stripANSI(strings.Join(m.dashboard(32), "\n")), "web    tavily · auto"), m.dashboard(32))
}

// Final review W4: a long or code block still being written shows raw, so
// a long code answer doesn't re-render on every token.
func TestBigUnfinishedBlocksStayRaw(t *testing.T) {
	var rendered []string
	tr := plainTranscript(nil)
	base := tr.render
	tr.render = func(md string, w int) (string, error) { rendered = append(rendered, md); return base(md, w) }
	e := tr.startAnswer()
	e.md = "```go\nfunc main() {\n"
	tr.view(80)
	e.md, e.dirty = strings.Repeat("word ", 1000), true
	tr.view(80)
	require(t, len(rendered) == 0, "rendered unfinished big blocks:", len(rendered))
}

// Final review W9: the /view pane formats off the UI loop.
func TestViewPaneFormatsInTheBackground(t *testing.T) {
	m, _ := newTestModel(t)
	cmd := m.update(docMsg{title: "a.md", markdown: "# Hi"})
	require(t, m.doc != nil && cmd != nil, "no background format")
	require(t, strings.Contains(stripANSI(m.render()), "formatting"), "no placeholder while formatting")
}
