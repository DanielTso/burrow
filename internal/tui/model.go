package tui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"burrow/internal/dmr"
	"burrow/internal/hw"
	"burrow/internal/repl"
	"burrow/internal/store"
	"burrow/internal/ui"
)

type focus int

const (
	inInput focus = iota
	inChats
	inTranscript
	inModels
)

var focusNames = map[focus]string{inInput: "input", inChats: "chats", inTranscript: "transcript", inModels: "models"}

const keysLine = "keys: Enter send · Alt-Enter new line · Tab complete / next pane · Ctrl-T thinking · Alt-T temperature · Ctrl-B chats · Ctrl-P panels · Ctrl-Y copy answer · PgUp/PgDn scroll · Ctrl-C stop · Ctrl-D quit · F1 keys"

// Messages the UI loop makes for itself.
type (
	chatsMsg struct {
		query string
		rows  []chatRow
		err   error
	}
	machineMsg struct {
		usage  hw.Usage
		ok     bool
		loaded []string
	}
	pullMsg struct {
		ref        string
		cur, total int64
		done       bool
		err        error
	}
	execDoneMsg struct{}
	bgPullMsg   string // /browse picked a model: download it in the background
)

type chatRow struct {
	id, title, model, snippet string
	updated                   time.Time
}

type pull struct {
	ref        string
	cur, total int64
	cancel     context.CancelFunc
}

// live is the reply streaming now, for the dashboard.
type live struct {
	on                bool
	base              int // context used before the reply, the new message included
	tokens            int // pieces streamed so far (about one token each)
	answerTokens      int // of them, answer pieces: reasoning isn't kept in the chat
	first             time.Time
	thinking          bool
	thinkStart        time.Time
	thinkTokens       int
	rate, lastRate    float64
	sawAnswer, sawAny bool
}

type formModal struct {
	form *huh.Form
	done chan error
}

type docModal struct {
	title, markdown string
	vp              viewport.Model
	w               int  // the width vp's content was rendered at
	formatting      bool // a background format is under way
}

// docFormattedMsg is a /view document formatted for width.
type docFormattedMsg struct {
	doc     *docModal
	width   int
	content string
}

// formatDoc formats the open document for the pane's width off the UI
// loop: a big file takes seconds. It uses its own renderer (the
// transcript's isn't safe to share across goroutines).
func (m *model) formatDoc() tea.Cmd {
	d := m.doc
	if d == nil {
		return nil
	}
	w, _ := m.modalSize()
	width, md, style := w-2, d.markdown, m.app.Term.Style
	d.formatting = true
	return func() tea.Msg {
		r := ui.GlamourRenderer(style, func() int { return width })
		return docFormattedMsg{doc: d, width: width, content: ui.RenderDocument(r, md)}
	}
}

type diffModal struct {
	vp   viewport.Model
	done chan diffAnswer
}

type model struct {
	app   *repl.App // only its Store, DMR and Paths are used here: App's state belongs to the worker
	send  func(tea.Msg)
	jobs  chan job
	width *atomic.Int64 // the transcript's width, for what App prints

	w, h            int
	sized           bool
	chatsOn, sideOn bool
	focus           focus

	snap       repl.Snapshot
	pending    int // jobs sent and not done
	cancel     context.CancelFunc
	armed      bool  // Ctrl-C once at an empty prompt: again quits
	closeFrom  int   // transcript entries from here are printed after leaving; -1: none
	pullWarned bool  // quitting was asked once with a download running
	fatal      error // why startup failed
	note       string

	input  textarea.Model
	hist   []string
	histAt int
	draft  string

	tr        *transcript
	trDirty   bool
	follow    bool // keep the transcript scrolled to the end
	view      viewport.Model
	think     viewport.Model
	reasoning string
	thinkOpen bool
	live      live
	ans       *entry // the answer streaming now

	form *formModal
	diff *diffModal
	doc  *docModal
	help bool

	chats     []chatRow
	chatAt    int
	chatQuery string
	modelAt   int
	pulls     []*pull
	usage     machineMsg
}

func newModel(a *repl.App, jobs chan job, width *atomic.Int64) *model {
	in := textarea.New()
	in.Prompt = "› "
	in.Placeholder = "Message, or / for commands"
	in.ShowLineNumbers = false
	in.CharLimit = 0
	in.MaxHeight = 0
	in.SetHeight(1)
	in.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter", "ctrl+j"))
	in.Focus()
	render := ui.GlamourRenderer(a.Term.Style, func() int { return int(width.Load()) })
	m := &model{
		app: a, jobs: jobs, width: width,
		input: in, follow: true, closeFrom: -1,
		view: viewport.New(), think: viewport.New(),
		tr: &transcript{
			render: func(md string, w int) (string, error) { width.Store(int64(w)); return render(md) },
			accent: a.Term.Accent, dim: a.Term.Dim,
		},
	}
	m.view.SoftWrap = true
	m.think.SoftWrap = true
	m.hist = loadHistory(a.Paths.HistoryFile)
	m.histAt = len(m.hist)
	return m
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, m.sampleMachine(0), m.loadChats())
}

func (m *model) enqueue(j job) {
	select {
	case m.jobs <- j:
		m.pending++
	default:
		m.note = "too much queued — wait a moment"
	}
}

func (m *model) busy() bool { return m.pending > 0 }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.update(msg)
	m.layout()
	return m, cmd
}

func (m *model) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		if !m.sized {
			m.chatsOn, m.sideOn, m.sized = m.w >= 110, m.w >= 80, true
		}
		m.trDirty = true
		if m.doc != nil {
			if w, _ := m.modalSize(); w-2 != m.doc.w && !m.doc.formatting {
				return m.formatDoc()
			}
		}
		if m.form != nil {
			w, h := m.modalSize()
			m.form.form.WithWidth(w)
			return m.updateForm(tea.WindowSizeMsg{Width: w, Height: h})
		}
		return nil
	case outMsg:
		clips := m.tr.write(string(msg))
		m.trDirty = true
		var cmds []tea.Cmd
		for _, c := range clips {
			cmds = append(cmds, tea.SetClipboard(c))
		}
		return tea.Batch(cmds...)
	case jobStartMsg:
		m.cancel = msg.cancel
		return nil
	case jobDoneMsg:
		m.pending--
		m.cancel = nil
		m.snap = msg.snap
		if !m.busy() && m.note == "stopping…" {
			m.note = ""
		}
		return m.loadChats()
	case quitMsg:
		m.fatal = msg.err
		if msg.err != nil {
			m.closeFrom = 0
		}
		for _, p := range m.pulls {
			p.cancel()
		}
		return tea.Quit
	case turnStartMsg:
		m.ans = m.tr.startAnswer()
		m.ans.waiting = "waiting for " + ui.ShortModel(m.snap.Model) + "…"
		m.reasoning = ""
		m.live = live{on: true, base: msg.used, lastRate: m.live.lastRate}
		m.trDirty = true
		return nil
	case deltaMsg:
		m.delta(dmr.Delta(msg))
		return nil
	case turnEndMsg:
		if m.ans != nil {
			m.ans.done, m.ans.dirty = true, true
			if m.live.thinking && !m.live.sawAnswer {
				m.ans.thought = m.thoughtLine()
			}
		}
		if el := time.Since(m.live.first).Seconds(); m.live.tokens > 1 && el > 0 {
			m.live.lastRate = float64(m.live.tokens) / el
		}
		m.live.on, m.ans, m.trDirty = false, nil, true
		return nil
	case prefillMsg:
		m.input.SetValue(string(msg))
		m.input.CursorEnd()
		m.focusOn(inInput)
		return nil
	case formMsg:
		m.form = &formModal{msg.form, msg.done}
		w, h := m.modalSize()
		msg.form.WithWidth(w).WithShowHelp(true)
		init := msg.form.Init()
		fm, size := msg.form.Update(tea.WindowSizeMsg{Width: w, Height: h})
		if f, ok := fm.(*huh.Form); ok {
			m.form.form = f
		}
		return tea.Batch(init, size)
	case diffMsg:
		vp := viewport.New()
		vp.SetContent(strings.Join(ui.DiffLines(m.app.Term, msg.diff), "\n"))
		m.diff = &diffModal{vp: vp, done: msg.done}
		return nil
	case docMsg:
		m.doc = &docModal{title: msg.title, markdown: msg.markdown, vp: viewport.New()}
		return m.formatDoc()
	case docFormattedMsg:
		if d := m.doc; d != nil && d == msg.doc {
			d.w, d.formatting = msg.width, false
			d.vp.SetContent(msg.content)
		}
		return nil
	case execMsg:
		return tea.ExecProcess(msg.cmd, func(err error) tea.Msg { msg.done <- err; return execDoneMsg{} })
	case chatsMsg:
		if msg.query == m.chatQuery {
			m.chats = msg.rows
			m.chatAt = min(m.chatAt, max(len(m.chats)-1, 0))
		}
		return nil
	case machineMsg:
		m.usage = msg
		return m.sampleMachine(2 * time.Second)
	case pullMsg:
		return m.pulled(msg)
	case bgPullMsg:
		return m.startPull(string(msg))
	case tea.MouseWheelMsg:
		if m.form != nil {
			return nil
		}
		if m.diff != nil {
			m.scroll(&m.diff.vp, msg.Mouse().Button)
			return nil
		}
		if m.doc != nil {
			m.scroll(&m.doc.vp, msg.Mouse().Button)
			return nil
		}
		m.scroll(&m.view, msg.Mouse().Button)
		m.follow = m.view.AtBottom()
		return nil
	case tea.KeyPressMsg:
		return m.key(msg)
	}
	if m.form != nil {
		return m.updateForm(msg)
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return cmd
}

func (m *model) scroll(vp *viewport.Model, b tea.MouseButton) {
	switch b {
	case tea.MouseWheelUp:
		vp.ScrollUp(3)
	case tea.MouseWheelDown:
		vp.ScrollDown(3)
	}
}

// delta adds one streamed piece: reasoning to the thinking pane, content
// to the answer.
func (m *model) delta(d dmr.Delta) {
	l := &m.live
	now := time.Now()
	if !l.sawAny {
		l.sawAny, l.first = true, now
	}
	l.tokens++
	if el := now.Sub(l.first).Seconds(); el > 0.25 {
		l.rate = float64(l.tokens) / el
	}
	if d.Reasoning != "" {
		if !l.thinking {
			l.thinking, l.thinkStart = true, now
			if m.snap.ThinkAlways {
				m.thinkOpen = true
			}
			if m.ans != nil {
				m.ans.waiting, m.ans.dirty, m.trDirty = "thinking…", true, true
				if !m.thinkOpen {
					m.ans.waiting += " (Ctrl-T to watch)"
				}
			}
		}
		l.thinkTokens++
		m.reasoning += d.Reasoning
	}
	if d.Content != "" && m.ans != nil {
		if !l.sawAnswer {
			l.sawAnswer = true
			if l.thinking {
				m.ans.thought = m.thoughtLine()
			}
		}
		l.answerTokens++
		m.ans.md += d.Content
		m.ans.dirty, m.trDirty = true, true
	}
}

func (m *model) thoughtLine() string {
	s := fmt.Sprintf("▸ thought for %ds", int(time.Since(m.live.thinkStart).Round(time.Second)/time.Second))
	if !m.thinkOpen {
		s += " — Ctrl-T to view"
	}
	return s
}

func (m *model) updateForm(msg tea.Msg) tea.Cmd {
	fm, cmd := m.form.form.Update(msg)
	if f, ok := fm.(*huh.Form); ok {
		m.form.form = f
	}
	switch m.form.form.State {
	case huh.StateCompleted:
		m.form.done <- nil
		m.form = nil
	case huh.StateAborted:
		m.form.done <- huh.ErrUserAborted
		m.form = nil
	}
	return cmd
}

func (m *model) key(k tea.KeyPressMsg) tea.Cmd {
	if m.form != nil {
		return m.updateForm(k)
	}
	if m.diff != nil {
		m.diffKey(k)
		return nil
	}
	if m.doc != nil {
		m.docKey(k.String())
		return nil
	}
	if m.help {
		m.help = false
		return nil
	}
	s := k.String()
	if s != "ctrl+c" {
		m.armed = false
	}
	switch s {
	case "ctrl+c":
		switch {
		case m.busy() && m.cancel != nil:
			m.cancel()
			m.note = "stopping…"
		case m.input.Value() != "":
			m.input.Reset()
		case m.armed:
			m.quit()
		default:
			m.armed = true
			m.note = "Ctrl-C again quits (so does Ctrl-D)"
		}
		return nil
	case "ctrl+d":
		if m.input.Value() == "" {
			m.quit()
		}
		return nil
	case "f1":
		m.help = true
		return nil
	case "ctrl+b":
		m.chatsOn = !m.chatsOn
		return nil
	case "ctrl+p":
		m.sideOn = !m.sideOn
		return nil
	case "ctrl+t":
		m.thinkOpen = !m.thinkOpen
		return nil
	case "ctrl+y":
		if m.busy() {
			m.note = "busy — copy when the reply is done"
			return nil
		}
		m.submit("/copy")
		return nil
	case "alt+t":
		if m.busy() {
			m.note = "busy — change the temperature when the reply is done"
			return nil
		}
		m.submit("/temp")
		return nil
	case "pgup":
		m.view.PageUp()
		m.follow = false
		return nil
	case "pgdown":
		m.view.PageDown()
		m.follow = m.view.AtBottom()
		return nil
	case "shift+tab":
		m.cycle(-1)
		return nil
	case "tab":
		if m.focus == inInput && m.complete() {
			return nil
		}
		m.cycle(1)
		return nil
	case "esc":
		if m.focus == inChats && m.chatQuery != "" {
			m.chatQuery = ""
			return m.loadChats()
		}
		if m.focus != inInput {
			m.focusOn(inInput)
			return nil
		}
	}
	switch m.focus {
	case inChats:
		return m.chatsKey(k)
	case inTranscript:
		m.transcriptKey(s)
		return nil
	case inModels:
		m.modelsKey(s)
		return nil
	}
	return m.inputKey(k)
}

func (m *model) quit() {
	if m.busy() {
		m.note = "wait for this to finish, or Ctrl-C to stop it"
		return
	}
	if len(m.pulls) > 0 && !m.pullWarned {
		m.pullWarned = true
		m.note = "a download is still running — quit again to stop it and leave"
		return
	}
	m.note = "closing…"
	m.closeFrom = len(m.tr.entries) // what the end-of-chat questions print is kept for the terminal
	m.tr.entries = append(m.tr.entries, &entry{kind: note, lines: []string{""}})
	m.enqueue(job{kind: jobQuit})
}

// tail is what was printed while closing (or, after a failed start,
// everything), to print in the normal terminal once the full screen closes.
func (m *model) tail() string {
	if m.closeFrom < 0 || m.closeFrom > len(m.tr.entries) {
		return ""
	}
	var parts []string
	for _, e := range m.tr.entries[m.closeFrom:] {
		if e.kind == note {
			if s := m.tr.draw(e, 80); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// order is the panes Tab visits: hidden ones are skipped.
func (m *model) order() []focus {
	o := []focus{inInput}
	left, _, right := m.columns()
	if left > 0 {
		o = append(o, inChats)
	}
	o = append(o, inTranscript)
	if right > 0 {
		o = append(o, inModels)
	}
	return o
}

func (m *model) cycle(step int) {
	o := m.order()
	i := 0
	for j, f := range o {
		if f == m.focus {
			i = j
		}
	}
	m.focusOn(o[(i+step+len(o))%len(o)])
}

func (m *model) focusOn(f focus) {
	m.focus = f
	if f == inInput {
		m.input.Focus()
	} else {
		m.input.Blur()
	}
}

func (m *model) inputKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "enter":
		text := strings.TrimSpace(m.input.Value())
		if text == "" {
			return nil
		}
		if text == `"""` {
			m.note = "no need for \"\"\" here: Alt-Enter adds a new line"
			m.input.Reset()
			return nil
		}
		if m.busy() {
			m.note = "busy — wait, or Ctrl-C to stop"
			return nil
		}
		m.input.Reset()
		return m.submit(text)
	case "up":
		if !strings.Contains(m.input.Value(), "\n") && m.histAt > 0 {
			if m.histAt == len(m.hist) {
				m.draft = m.input.Value()
			}
			m.histAt--
			m.input.SetValue(m.hist[m.histAt])
			m.input.CursorEnd()
			return nil
		}
	case "down":
		if !strings.Contains(m.input.Value(), "\n") && m.histAt < len(m.hist) {
			m.histAt++
			v := m.draft
			if m.histAt < len(m.hist) {
				v = m.hist[m.histAt]
			}
			m.input.SetValue(v)
			m.input.CursorEnd()
			return nil
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	return cmd
}

// submit sends a message or command, as Enter does.
func (m *model) submit(text string) tea.Cmd {
	m.remember(text)
	m.note = ""
	if text == "/" {
		m.enqueue(job{kind: jobMenu})
		return nil
	}
	m.tr.addUser(text)
	m.trDirty, m.follow = true, true
	if name, args := commandName(text); name == "pull" && args != "" {
		return m.startPull(args)
	}
	m.enqueue(job{kind: jobText, text: text})
	return nil
}

func (m *model) remember(text string) {
	if n := len(m.hist); n == 0 || m.hist[n-1] != text {
		m.hist = append(m.hist, text)
		if !strings.Contains(text, "\n") {
			appendHistory(m.app.Paths.HistoryFile, text)
		}
	}
	m.histAt, m.draft = len(m.hist), ""
}

// loadHistory reads the history file the inline prompt keeps too.
func loadHistory(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if l := sc.Text(); l != "" {
			out = append(out, l)
		}
	}
	return out[max(len(out)-500, 0):]
}

func appendHistory(path, line string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

// suggestions are the commands the typed /prefix could mean.
func (m *model) suggestions() []repl.Command {
	v := m.input.Value()
	if m.focus != inInput || !strings.HasPrefix(v, "/") || strings.ContainsAny(v, " \n") {
		return nil
	}
	var out []repl.Command
	for _, c := range repl.Registry() {
		if strings.HasPrefix(c.Name, v[1:]) {
			out = append(out, c)
		}
	}
	return out
}

// complete finishes the command name or argument being typed. It reports
// whether it did anything (else Tab moves focus).
func (m *model) complete() bool {
	v := m.input.Value()
	if !strings.HasPrefix(v, "/") || strings.Contains(v, "\n") {
		return false
	}
	name, arg, hasArg := strings.Cut(v[1:], " ")
	if !hasArg {
		if cmd, ok, _ := repl.ResolveCommand(name); ok {
			v = "/" + cmd.Name
			if cmd.Args != "" {
				v += " "
			}
			m.setInput(v)
			return true
		}
		var names []string
		for _, c := range m.suggestions() {
			names = append(names, c.Name)
		}
		if !m.completeFrom("/", name, names) {
			m.note = "no command starts with /" + name + " — /help lists them"
		}
		return true
	}
	cmd, ok, _ := repl.ResolveCommand(name)
	if !ok {
		return false
	}
	var cands []string
	switch cmd.Name {
	case "model", "rm", "pull":
		for _, r := range m.snap.Models {
			cands = append(cands, ui.ShortModel(r.ID), r.ID)
		}
	case "resume", "export":
		for _, c := range m.chats {
			cands = append(cands, c.id)
		}
	case "effort":
		cands = []string{"off", "low", "med", "high"}
	case "think":
		cands = []string{"always", "auto"}
	case "temp":
		cands = repl.TempPresets()
	case "memory":
		cands = []string{"on", "off"}
	case "view":
		cands = m.app.CompleteFile(arg) // reads the folder only; App's state is untouched
	}
	return m.completeFrom("/"+cmd.Name+" ", arg, cands)
}

// completeFrom completes word from cands: all the way when one matches,
// else to their common prefix, listing them when that adds nothing.
func (m *model) completeFrom(before, word string, cands []string) bool {
	var match []string
	seen := map[string]bool{}
	for _, c := range cands {
		if strings.HasPrefix(c, word) && !seen[c] {
			match, seen[c] = append(match, c), true
		}
	}
	switch len(match) {
	case 0:
		return false
	case 1:
		if strings.HasSuffix(match[0], "/") { // a folder: keep going inside it
			m.setInput(before + match[0])
		} else {
			m.setInput(before + match[0] + " ")
		}
		return true
	}
	p := match[0]
	for _, c := range match[1:] {
		for !strings.HasPrefix(c, p) {
			p = p[:len(p)-1]
		}
	}
	if len(p) > len(word) {
		m.setInput(before + p)
	} else {
		m.note = strings.Join(match, "  ")
	}
	return true
}

func (m *model) setInput(v string) {
	m.input.SetValue(v)
	m.input.CursorEnd()
}

func (m *model) diffKey(k tea.KeyPressMsg) {
	d := m.diff
	answer := func(a diffAnswer) { d.done <- a; m.diff = nil }
	switch k.String() {
	case "y", "Y":
		answer(diffAnswer{ok: true})
	case "n", "N":
		answer(diffAnswer{})
	case "esc", "ctrl+c":
		answer(diffAnswer{err: huh.ErrUserAborted})
	case "up", "k":
		d.vp.ScrollUp(1)
	case "down", "j":
		d.vp.ScrollDown(1)
	case "pgup":
		d.vp.PageUp()
	case "pgdown", "space":
		d.vp.PageDown()
	case "home", "g":
		d.vp.GotoTop()
	case "end", "G":
		d.vp.GotoBottom()
	}
}

func (m *model) docKey(s string) {
	vp := &m.doc.vp
	switch s {
	case "esc", "q", "ctrl+c", "enter":
		m.doc = nil
	case "up", "k":
		vp.ScrollUp(1)
	case "down", "j":
		vp.ScrollDown(1)
	case "pgup", "b":
		vp.PageUp()
	case "pgdown", "space", "f":
		vp.PageDown()
	case "home", "g":
		vp.GotoTop()
	case "end", "G":
		vp.GotoBottom()
	}
}

func (m *model) transcriptKey(s string) {
	switch s {
	case "up", "k":
		m.view.ScrollUp(1)
	case "down", "j":
		m.view.ScrollDown(1)
	case "home", "g":
		m.view.GotoTop()
	case "end", "G":
		m.view.GotoBottom()
	default:
		return
	}
	m.follow = m.view.AtBottom()
}

func (m *model) modelsKey(s string) {
	switch s {
	case "up", "k":
		m.modelAt = max(m.modelAt-1, 0)
	case "down", "j":
		m.modelAt = min(m.modelAt+1, max(len(m.snap.Models)-1, 0))
	case "enter":
		if m.modelAt < len(m.snap.Models) && !m.busy() {
			m.submit("/model " + m.snap.Models[m.modelAt].ID)
			m.focusOn(inInput)
		}
	case "b":
		if m.busy() {
			m.note = "busy — browse when this is done"
			return
		}
		m.submit("/browse")
		m.focusOn(inInput)
	}
}

func (m *model) chatsKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "up":
		m.chatAt = max(m.chatAt-1, 0)
		return nil
	case "down":
		m.chatAt = min(m.chatAt+1, max(len(m.chats)-1, 0))
		return nil
	case "enter":
		if m.chatAt < len(m.chats) && !m.busy() {
			m.submit("/resume " + m.chats[m.chatAt].id)
			m.focusOn(inInput)
		}
		return nil
	case "backspace":
		if m.chatQuery != "" {
			r := []rune(m.chatQuery)
			m.chatQuery = string(r[:len(r)-1])
			m.chatAt = 0
			return m.loadChats()
		}
		return nil
	}
	if t := k.Key().Text; t != "" {
		m.chatQuery += t
		m.chatAt = 0
		return m.loadChats()
	}
	return nil
}

// loadChats reads the saved chats, or the ones matching the search.
func (m *model) loadChats() tea.Cmd {
	q, st := m.chatQuery, m.app.Store
	if st == nil {
		return nil
	}
	return func() tea.Msg { return chatsMsg{query: q, rows: readChats(st, q)} }
}

func readChats(st *store.Store, q string) []chatRow {
	var rows []chatRow
	if strings.TrimSpace(q) == "" {
		ss, _ := st.Sessions(100)
		for _, s := range ss {
			rows = append(rows, chatRow{id: s.ID, title: s.Title, model: s.Model, updated: s.Updated})
		}
		return rows
	}
	hits, _ := st.SearchAsYouType(strings.Fields(q), 50)
	for _, h := range hits {
		rows = append(rows, chatRow{id: h.Session.ID, title: h.Session.Title, model: h.Session.Model, updated: h.Session.Updated, snippet: h.Snippet})
	}
	return rows
}

// sampleMachine reads memory use and the loaded models after d.
func (m *model) sampleMachine(d time.Duration) tea.Cmd {
	local, client := m.snap.HW != nil, m.app.DMR
	sample := func() tea.Msg {
		var msg machineMsg
		if local {
			msg.usage, msg.ok = hw.Now()
		}
		if client != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()
			if rs, err := client.Loaded(ctx); err == nil {
				for _, r := range rs {
					msg.loaded = append(msg.loaded, r.Model)
				}
			}
		}
		return msg
	}
	if d == 0 {
		return sample
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return sample() })
}

// startPull downloads ref in the background, reporting into the models panel.
func (m *model) startPull(ref string) tea.Cmd {
	for _, p := range m.pulls {
		if p.ref == ref {
			m.note = ref + " is already downloading"
			return nil
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.pulls = append(m.pulls, &pull{ref: ref, cancel: cancel})
	send, client := m.send, m.app.DMR
	m.tr.write(m.app.Term.Dim("↓ downloading "+ref+" in the background — see the models panel") + "\n")
	go func() {
		defer func() {
			if r := recover(); r != nil {
				send(pullMsg{ref: ref, done: true, err: fmt.Errorf("pull of %s: internal error: %v", ref, r)})
			}
		}()
		var prog dmr.PullProgress
		last := time.Time{}
		err := client.Pull(ctx, ref, func(e dmr.PullEvent) {
			cur, tot := prog.Add(e)
			if e.Type == "progress" && time.Since(last) >= 200*time.Millisecond {
				last = time.Now()
				send(pullMsg{ref: ref, cur: cur, total: tot})
			}
		})
		send(pullMsg{ref: ref, done: true, err: err})
	}()
	return nil
}

func (m *model) pulled(msg pullMsg) tea.Cmd {
	for i, p := range m.pulls {
		if p.ref != msg.ref {
			continue
		}
		if !msg.done {
			p.cur, p.total = msg.cur, msg.total
			return nil
		}
		p.cancel()
		m.pulls = append(m.pulls[:i], m.pulls[i+1:]...)
		break
	}
	t := m.app.Term
	if msg.err != nil {
		m.tr.write(t.Err(msg.err.Error()) + "\n")
	} else {
		m.tr.write(t.OK("pulled "+msg.ref) + "\n")
		m.enqueue(job{kind: jobRefresh})
	}
	m.trDirty = true
	return nil
}
