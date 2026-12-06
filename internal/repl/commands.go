package repl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"burrow/internal/chat"
	"burrow/internal/dmr"
	"burrow/internal/export"
	"burrow/internal/hw"
	"burrow/internal/memory"
	"burrow/internal/store"
	"burrow/internal/ui"
)

type Command struct {
	Name, Args, Help string
	Run              func(ctx context.Context, a *App, args string) error
}

var errQuit = errors.New("quit")

// Registry lists every slash command. Names are never renamed once shipped.
func Registry() []Command {
	return []Command{
		{"model", "[name]", "switch model (picker if no name)", cmdModel},
		{"models", "", "list local models", cmdModels},
		{"doctor", "", "check this machine and Model Runner before running local models", cmdDoctor},
		{"pull", "<ref>", "download or update a model, e.g. /pull ai/qwen3:4b", cmdPull},
		{"rm", "<ref>", "delete a local model", cmdRm},
		{"effort", "[off|low|med|high]", "how hard the model works", cmdEffort},
		{"new", "", "start a new chat", cmdNew},
		{"sessions", "", "list past chats", cmdSessions},
		{"resume", "<id>", "continue a past chat", cmdResume},
		{"export", "[last|<id>] [path]", "save a chat as Markdown", cmdExport},
		{"remember", "<text>", "add a fact about you to memory", cmdRemember},
		{"forget", "", "remove a fact from memory", cmdForget},
		{"memory", "[on|off]", "open USER.md in $EDITOR, or turn memory on or off", cmdMemory},
		{"reflect", "", "suggest facts to remember from this chat now", cmdReflect},
		{"system", "[text]", "extra instructions for this chat", cmdSystem},
		{"think", "[always|auto]", "show the last reasoning, or change how it's shown", cmdThink},
		{"copy", "", "copy the last answer to the clipboard", cmdCopy},
		{"code", "<what to fix> [@file]", "fix something small in up to 3 files; no @file: pick from suggestions", cmdCode},
		{"undo", "", "undo the last /code edit in this directory", cmdUndo},
		{"incognito", "", "new chat that isn't saved and doesn't use memory", cmdIncognito},
		{"help", "", "list commands", cmdHelp},
		{"exit", "", "quit (Ctrl-D also works)", func(context.Context, *App, string) error { return errQuit }},
		{"search", "<words>", "find words in past chats", cmdSearch},
		{"temp", "[0-2|auto]", "set the temperature (auto: effort picks it)", cmdTemp},
		{"settings", "", "model, effort, temperature, memory and thinking in one place", cmdSettings},
		{"browse", "[words]", "find models on Docker Hub you can chat with, and download one", cmdBrowse},
		{"view", "<file>", "show a Markdown (or any text) file, formatted", cmdView},
		{"web", "<question>|auto|ask|off", "answer from a web search (needs a Tavily key), or set when models may search", cmdWeb},
	}
}

// newerCommands were added after their prefixes already ran an older
// command, so they lose prefix ties: /t stays /think, /se stays /sessions.
var newerCommands = map[string]bool{"search": true, "temp": true, "settings": true, "browse": true, "view": true, "web": true}

// ResolveCommand is resolveCommand for other front ends (the TUI).
func ResolveCommand(name string) (cmd Command, ok bool, candidates []Command) {
	return resolveCommand(name)
}

// TempPresets are the /temp choices offered by pickers and completion.
func TempPresets() []string { return append([]string(nil), tempPresets...) }

// resolveCommand picks the command a typed name runs. An exact name wins,
// then a unique prefix, then the one older command among several matches.
// candidates lists the matches when the name is ambiguous.
func resolveCommand(name string) (cmd Command, ok bool, candidates []Command) {
	if name == "" {
		return Command{}, false, nil
	}
	var older []Command
	for _, c := range Registry() {
		if c.Name == name {
			return c, true, nil
		}
		if strings.HasPrefix(c.Name, name) {
			candidates = append(candidates, c)
			if !newerCommands[c.Name] {
				older = append(older, c)
			}
		}
	}
	switch {
	case len(candidates) == 1:
		return candidates[0], true, nil
	case len(candidates) > 1 && len(older) == 1:
		return older[0], true, nil
	}
	return Command{}, false, candidates
}

// Dispatch runs a slash command, chosen by resolveCommand.
func Dispatch(ctx context.Context, a *App, line string) (handled, quit bool, err error) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "/") {
		return false, false, nil
	}
	name, args, _ := strings.Cut(line[1:], " ")
	args = strings.TrimSpace(args)
	cmd, ok, cands := resolveCommand(name)
	switch {
	case !ok && len(cands) == 0:
		return true, false, fmt.Errorf("unknown command /%s — try /help", name)
	case !ok:
		var names []string
		for _, m := range cands {
			names = append(names, "/"+m.Name)
		}
		return true, false, fmt.Errorf("ambiguous command /%s: %s", name, strings.Join(names, ", "))
	}
	err = cmd.Run(ctx, a, args)
	if errors.Is(err, errQuit) {
		return true, true, nil
	}
	return true, false, err
}

func cmdModel(ctx context.Context, a *App, args string) error {
	if err := a.RefreshModels(ctx); err != nil {
		return err
	}
	if args == "" {
		if len(a.Models) == 0 {
			return errors.New("no models yet — try: /pull ai/qwen3:4b")
		}
		id, err := a.PickModel(a.Sess.Model)
		if err != nil {
			return err
		}
		args = id
	}
	m, err := a.resolveModel(args)
	if err != nil {
		return err
	}
	a.leave(ctx, a.Sess.Model, m.ID)
	caps := a.useModel(ctx, m, a.Sess.Effort)
	a.Sess.SwitchModel(m.ID, caps)
	a.okln("switched to " + m.ID + " · " + chat.Describe(a.Sess.Effort, caps, a.Sess.Temp))
	return nil
}

func capsLabel(c chat.Caps) string {
	var p []string
	if c.Tools {
		p = append(p, "tools")
	}
	if c.Thinking {
		p = append(p, "thinking")
	}
	return strings.Join(p, " · ")
}

func cmdModels(ctx context.Context, a *App, _ string) error { return listModels(ctx, a, true) }

// listModels prints the local models. With HW known, each row says whether
// the model fits this machine, and header adds the memory line above them.
func listModels(ctx context.Context, a *App, header bool) error {
	if err := a.RefreshModels(ctx); err != nil {
		return err
	}
	if len(a.Models) == 0 {
		a.dimln("no models yet — try: /pull ai/qwen3:4b")
		return nil
	}
	if header && a.HW != nil {
		a.dimln(fmt.Sprintf("memory for models: ~%s (%s)", hw.GB(a.HW.Budget), a.HW.Desc))
	}
	w := ui.IDWidth(a.Models)
	for _, m := range a.Models {
		mark := "  "
		if a.Sess != nil && m.ID == a.Sess.Model {
			mark = "* "
		}
		a.printf("%s%-*s %10s %9s  %s%s\n", mark, w, m.ID, m.Size, m.Params, a.fitCell(m), a.Term.Dim(capsLabel(a.capsFor(m))))
	}
	return nil
}

// fitCell is a model's fit column, padded to a fixed width; empty when HW is nil.
func (a *App) fitCell(m dmr.Model) string {
	if a.HW == nil {
		return ""
	}
	f := a.fit(m)
	label := f.String()
	switch f {
	case hw.Tight:
		label = a.Term.Dim(label)
	case hw.TooBig:
		label = a.Term.Warn(label)
	}
	return label + strings.Repeat(" ", max(0, 8-len(f.String())))
}

func cmdPull(ctx context.Context, a *App, args string) error {
	if args == "" {
		return errors.New("usage: /pull <ref>, e.g. /pull ai/qwen3:4b")
	}
	var prog dmr.PullProgress
	last := time.Time{}
	err := a.DMR.Pull(ctx, args, func(e dmr.PullEvent) {
		cur, tot := prog.Add(e)
		if !a.Term.Rich || e.Type != "progress" || time.Since(last) < 100*time.Millisecond {
			return
		}
		last = time.Now()
		a.printf("\r\x1b[K%s", ui.ProgressLine(cur, tot, a.Term.Width()))
	})
	if a.Term.Rich {
		a.printf("\r\x1b[K")
	}
	if err != nil {
		return err
	}
	a.okln("pulled " + args)
	return a.RefreshModels(ctx)
}

func cmdRm(ctx context.Context, a *App, args string) error {
	if args == "" {
		return errors.New("usage: /rm <ref>")
	}
	m, err := a.resolveModel(args)
	if err != nil {
		return err
	}
	if m.ID == a.Sess.Model {
		return errors.New("that's the model you're using — /model to switch first")
	}
	ok, err := a.Pickers.Confirm("Delete " + m.ID + " (" + m.Size + ")?")
	if err != nil || !ok {
		return err
	}
	if err := a.DMR.Delete(ctx, m.ID); err != nil {
		return err
	}
	a.okln("deleted " + m.ID)
	return a.RefreshModels(ctx)
}

func cmdEffort(ctx context.Context, a *App, args string) error {
	var e chat.Effort
	var err error
	if args == "" {
		e, err = a.Pickers.PickEffort("Effort for "+ui.ShortModel(a.Sess.Model), a.Sess.Effort, a.effortLabels())
	} else {
		e, err = chat.ParseEffort(args)
	}
	if err != nil {
		return err
	}
	a.Sess.Effort = e
	if _, ok := chat.BudgetFor(e); ok && chat.UsesBudget(a.Sess.Caps) {
		applied, err := a.applyEffort(ctx, e)
		if err != nil {
			return fmt.Errorf("%w — effort is %s, but the model keeps its old thinking budget", err, e)
		}
		if !applied {
			a.dimln("kept the model's current thinking budget")
		}
	}
	a.okln("effort " + string(e) + " · " + chat.Describe(e, a.Sess.Caps, a.Sess.Temp))
	return nil
}

func cmdNew(ctx context.Context, a *App, _ string) error {
	EndSession(ctx, a)
	if err := a.StartSession(ctx, a.Sess.Model, false); err != nil {
		return err
	}
	a.okln("new chat")
	return nil
}

func cmdIncognito(ctx context.Context, a *App, _ string) error {
	EndSession(ctx, a)
	if err := a.StartSession(ctx, a.Sess.Model, true); err != nil {
		return err
	}
	a.okln("incognito chat — not saved, no memory")
	return nil
}

func cmdSessions(_ context.Context, a *App, _ string) error {
	ss, err := a.Store.Sessions(20)
	if err != nil {
		return err
	}
	if len(ss) == 0 {
		a.dimln("no saved chats yet")
	}
	for _, s := range ss {
		a.printf("%s  %s  %-40s %s\n", a.Term.Accent(s.ID), s.Updated.Format("2006-01-02 15:04"), s.Title, a.Term.Dim(fmt.Sprintf("%d msgs · %s", s.Count, s.Model)))
	}
	return nil
}

// tempPresets are what /temp offers; "auto" lets effort pick.
var tempPresets = []string{"auto", "0.2", "0.6", "0.8", "1.0"}

func cmdTemp(_ context.Context, a *App, args string) error {
	if args == "" {
		labels := map[string]string{"0.2": "0.2 precise", "0.6": "0.6 balanced", "1.0": "1.0 creative"}
		rows := make([]string, len(tempPresets))
		for i, p := range tempPresets {
			rows[i] = cmp.Or(labels[p], p)
		}
		rows[0] = "auto (effort picks: " + chat.Describe(a.Sess.Effort, a.Sess.Caps, nil) + ")"
		i, err := a.Pickers.PickIndex("Temperature", rows)
		if err != nil {
			return nil // Esc
		}
		args = tempPresets[i]
	}
	t, err := chat.ParseTemp(args)
	if err != nil {
		return err
	}
	a.Sess.Temp = t
	a.okln(chat.Describe(a.Sess.Effort, a.Sess.Caps, t))
	return nil
}

func cmdSettings(ctx context.Context, a *App, _ string) error {
	cur := a.currentSettings()
	if !a.Term.Rich {
		on := map[bool]string{true: "on", false: "off"}
		think := map[bool]string{true: "always", false: "auto"}
		web := cur.Web
		if a.Web == nil {
			web += " (no key)"
		}
		a.printf("model        %s\neffort       %s\ntemperature  %s\nmemory       %s\nthinking     %s\nweb          %s\n",
			cur.Model, cur.Effort, cur.Temp, on[cur.Memory], think[cur.ThinkAlways], web)
		return nil
	}
	temps := tempPresets
	if !slices.Contains(temps, cur.Temp) {
		temps = append(slices.Clone(temps), cur.Temp)
	}
	models := a.Models
	if !slices.ContainsFunc(models, func(m dmr.Model) bool { return m.ID == cur.Model }) {
		models = append([]dmr.Model{{ID: cur.Model}}, models...)
	}
	next, err := a.Pickers.EditSettings(cur, ui.SettingsChoices{Models: models, Notes: a.fitNotes(), EffortLabels: a.effortLabels(), Temps: temps, WebKey: a.Web != nil})
	if err != nil {
		return nil // Esc
	}
	return a.applySettings(ctx, cur, next)
}

// currentSettings reads what /settings shows. Temp names the preset it
// equals, so an unchanged value compares equal.
func (a *App) currentSettings() ui.Settings {
	s := ui.Settings{Model: a.Sess.Model, Effort: a.Sess.Effort, Temp: "auto",
		Memory: a.Cfg.Memory.Enabled && !a.Sess.Incognito, ThinkAlways: a.ThinkAlways, Web: a.Cfg.Web.Mode}
	if t := a.Sess.Temp; t != nil {
		s.Temp = strconv.FormatFloat(*t, 'f', -1, 64)
		for _, p := range tempPresets {
			if v, err := chat.ParseTemp(p); err == nil && v != nil && *v == *t {
				s.Temp = p
			}
		}
	}
	return s
}

// applySettings applies each changed field through its command, so their
// checks and warnings still run, in order: model, effort, temperature,
// memory, thinking, web. It stops at the first failure and says what was applied.
func (a *App) applySettings(ctx context.Context, old, next ui.Settings) error {
	onOff := map[bool]string{true: "on", false: "off"}
	think := map[bool]string{true: "always", false: "auto"}
	steps := []struct {
		name    string
		changed bool
		run     func() error
	}{
		{"model", next.Model != old.Model, func() error { return cmdModel(ctx, a, next.Model) }},
		{"effort", next.Effort != old.Effort, func() error { return cmdEffort(ctx, a, string(next.Effort)) }},
		{"temperature", next.Temp != old.Temp, func() error { return cmdTemp(ctx, a, next.Temp) }},
		{"memory", next.Memory != old.Memory, func() error { return cmdMemory(ctx, a, onOff[next.Memory]) }},
		{"thinking", next.ThinkAlways != old.ThinkAlways, func() error { return cmdThink(ctx, a, think[next.ThinkAlways]) }},
		{"web", next.Web != old.Web, func() error { return cmdWeb(ctx, a, next.Web) }},
	}
	var applied []string
	for _, s := range steps {
		if !s.changed {
			continue
		}
		if err := s.run(); err != nil {
			return fmt.Errorf("%w (applied: %s)", err, cmp.Or(strings.Join(applied, ", "), "nothing"))
		}
		applied = append(applied, s.name)
	}
	return nil
}

func cmdSearch(ctx context.Context, a *App, args string) error {
	words := strings.Fields(args)
	if len(words) == 0 {
		return errors.New("usage: /search <words>")
	}
	hits, err := a.Store.Search(words, 10)
	if err != nil {
		return err
	}
	if len(hits) == 0 {
		a.dimln("no saved chat mentions that")
		return nil
	}
	snip := func(h store.Hit) string { return ui.Highlight(a.Term, strings.Join(strings.Fields(h.Snippet), " ")) }
	if !a.Term.Rich {
		for _, h := range hits {
			a.printf("%s  %s  %s\n    %s\n", h.Session.ID, h.Session.Updated.Format("2006-01-02"), h.Session.Title, snip(h))
		}
		a.dimln("/resume <id> opens one")
		return nil
	}
	rows := make([]string, len(hits))
	for i, h := range hits {
		rows[i] = h.Session.Updated.Format("2006-01-02") + "  " + h.Session.Title + "  " + snip(h)
	}
	i, err := a.Pickers.PickIndex("Open which chat?", rows)
	if err != nil {
		return nil // Esc
	}
	return cmdResume(ctx, a, hits[i].Session.ID)
}

func cmdResume(ctx context.Context, a *App, args string) error {
	if args == "" {
		ss, err := a.Store.Sessions(20)
		if err != nil || len(ss) == 0 {
			return errors.New("no saved chats yet")
		}
		items := make([]string, len(ss))
		for i, s := range ss {
			items[i] = s.ID + "  " + s.Title
		}
		i, err := a.Pickers.PickIndex("Resume which chat?", items)
		if err != nil {
			return err
		}
		args = ss[i].ID
	}
	sess, err := a.Store.Session(args)
	if err != nil {
		return err
	}
	EndSession(ctx, a)
	m, err := a.resolveModel(sess.Model)
	if err != nil { // model gone: keep the current one
		m, _ = a.resolveModel(a.Sess.Model)
	}
	a.leave(ctx, a.Sess.Model, m.ID)
	caps := a.useModel(ctx, m, a.Sess.Effort)
	s, err := chat.Resume(a.Store, a.chatter(), sess.ID, caps, a.Sess.Effort, a.memoryText())
	if err != nil {
		return err
	}
	s.SwitchModel(m.ID, caps)
	s.Temp = a.Sess.Temp
	a.Sess = s
	a.okln(fmt.Sprintf("resumed %s · %d messages", sess.ID, len(s.History)))
	return nil
}

func cmdExport(_ context.Context, a *App, args string) error {
	fields := strings.Fields(args)
	last, id, path := false, a.Sess.ID, ""
	for _, f := range fields {
		switch {
		case f == "last":
			last = true
		case len(f) == 8 && isHex(f):
			id = f
		default:
			path = f
		}
	}
	if id == "" && a.Sess.Incognito {
		return errors.New("this is an incognito chat — it isn't saved, so it can't be exported")
	}
	if id == "" {
		return errors.New("nothing to export yet")
	}
	sess, err := a.Store.Session(id)
	if err != nil {
		return err
	}
	msgs, err := a.Store.Messages(id)
	if err != nil {
		return err
	}
	if len(msgs) == 0 {
		return errors.New("nothing to export yet")
	}
	data := export.Render(sess, msgs)
	if last {
		data = export.RenderLast(sess, msgs)
	}
	dir := a.Paths.ExportDir
	if a.Cfg.Export.Dir != "" {
		dir = a.Cfg.Export.Dir
	}
	p, err := export.Write(dir, data, time.Now(), sess.Title, path)
	if err != nil {
		return err
	}
	a.okln("saved " + p)
	return nil
}

func isHex(s string) bool {
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

func (a *App) reloadMemory() {
	if a.Sess != nil && !a.Sess.Incognito {
		a.Sess.MemoryText = a.memoryText()
	}
}

func cmdRemember(_ context.Context, a *App, args string) error {
	if args == "" {
		return errors.New("usage: /remember <something about you>")
	}
	if err := a.Mem.Append(args); err != nil {
		return err
	}
	a.reloadMemory()
	a.okln("remembered")
	return nil
}

func cmdForget(_ context.Context, a *App, _ string) error {
	facts, err := a.Mem.Facts()
	if err != nil {
		return err
	}
	if len(facts) == 0 {
		a.dimln("memory is empty")
		return nil
	}
	i, err := a.Pickers.PickIndex("Forget which?", facts)
	if err != nil {
		return err
	}
	if err := a.Mem.Remove(i); err != nil {
		return err
	}
	a.reloadMemory()
	a.okln("forgot: " + facts[i])
	return nil
}

func cmdMemory(_ context.Context, a *App, args string) error {
	switch args {
	case "on", "off":
		return a.setMemory(args == "on")
	case "":
	default:
		return errors.New("usage: /memory [on|off]")
	}
	editor := a.Getenv("VISUAL")
	if editor == "" {
		editor = a.Getenv("EDITOR")
	}
	if editor != "" {
		parts := strings.Fields(editor)
		if bin, err := exec.LookPath(parts[0]); err == nil {
			if err := os.MkdirAll(filepath.Dir(a.Mem.Path), 0o700); err != nil {
				return err
			}
			cmd := exec.Command(bin, append(parts[1:], a.Mem.Path)...)
			run := a.Exec
			if run == nil {
				run = func(c *exec.Cmd) error {
					c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
					return c.Run()
				}
			}
			if err := run(cmd); err != nil {
				return fmt.Errorf("editor: %w", err)
			}
			a.reloadMemory()
			a.okln("memory reloaded")
			return nil
		}
	}
	text, _, err := a.Mem.Load()
	if err != nil {
		return err
	}
	a.dimln("memory file: " + a.Mem.Path)
	if strings.TrimSpace(text) == "" {
		a.dimln("(empty)")
	} else {
		a.printf("%s\n", strings.TrimRight(text, "\n"))
	}
	a.dimln("no $EDITOR set — use /remember <fact> and /forget, or edit the file directly")
	return nil
}

func cmdReflect(ctx context.Context, a *App, _ string) error {
	return reflect(ctx, a, true)
}

func cmdSystem(_ context.Context, a *App, args string) error {
	if args == "" {
		if a.Sess.System == "" {
			a.dimln("no extra instructions — /system <text> to add some")
		} else {
			a.printf("%s\n", a.Sess.System)
		}
		return nil
	}
	if args == "clear" {
		a.Sess.System = ""
		a.okln("instructions cleared")
		return nil
	}
	a.Sess.System = args
	a.okln("instructions set for this chat")
	return nil
}

func cmdThink(_ context.Context, a *App, args string) error {
	switch args {
	case "always":
		a.ThinkAlways = true
		a.okln("thinking will stream as it happens")
	case "auto", "hide":
		a.ThinkAlways = false
		a.okln("thinking hidden behind a summary line")
	case "":
		if a.LastReasoning == "" {
			a.dimln("no reasoning from the last answer")
			return nil
		}
		a.printf("%s\n", a.Term.Dim(strings.TrimSpace(a.LastReasoning)))
	default:
		return errors.New("usage: /think [always|auto]")
	}
	return nil
}

func lastAnswer(s *chat.Session) string {
	for i := len(s.History) - 1; i >= 0; i-- {
		if s.History[i].Role == "assistant" {
			return s.History[i].Content
		}
	}
	return ""
}

func cmdCopy(_ context.Context, a *App, _ string) error {
	text := lastAnswer(a.Sess)
	if text == "" {
		return errors.New("nothing to copy yet")
	}
	if a.Term.Rich {
		ui.OSC52(a.Term.Out, text)
		a.okln("copied (via your terminal)")
		return nil
	}
	for _, tool := range [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}} {
		if _, err := exec.LookPath(tool[0]); err == nil {
			cmd := exec.Command(tool[0], tool[1:]...)
			cmd.Stdin = strings.NewReader(text)
			if err := cmd.Run(); err == nil {
				a.okln("copied")
				return nil
			}
		}
	}
	return errors.New("no clipboard available here")
}

func cmdHelp(_ context.Context, a *App, _ string) error {
	for _, c := range Registry() {
		a.printf("  %s %s\n", a.Term.Accent(fmt.Sprintf("/%-10s", c.Name)), a.Term.Dim(strings.TrimSpace(c.Args+"  "+c.Help)))
	}
	a.dimln(`Ctrl-C stops a reply · Ctrl-D quits · """ starts and ends multi-line input`)
	return nil
}

// EndSession offers to remember new facts from the chat that's ending.
func EndSession(ctx context.Context, a *App) error {
	return reflect(ctx, a, false)
}

// setMemory turns memory on or off for the rest of the run: the chat's
// system prompt gains or loses USER.md, and reflection follows.
func (a *App) setMemory(on bool) error {
	if on && a.Sess.Incognito {
		return errors.New("this chat is incognito, so it can't use memory — /new starts a normal chat")
	}
	a.Cfg.Memory.Enabled = on
	a.Sess.MemoryText = a.memoryText()
	if on {
		a.okln("memory on for this run")
	} else {
		a.okln("memory off for this run")
	}
	return nil
}

func reflect(ctx context.Context, a *App, explicit bool) error {
	s := a.Sess
	if s == nil || s.Incognito || !a.Cfg.Memory.Enabled || (!a.Cfg.Memory.Reflect && !explicit) {
		if explicit {
			return errors.New("memory is off for this chat")
		}
		return nil
	}
	rm := a.Cfg.Memory.ReflectModel
	ok, why := memory.ShouldReflect(s.UserTurns, s.Caps, s.Model, rm != "")
	if !ok {
		if explicit || why != "session too short" {
			a.dimln("memory: skipped — " + why)
		}
		return nil
	}
	model := s.Model
	if rm != "" {
		model = rm
	}
	window := s.Caps.Context
	if rm != "" { // another model: its window is unknown, so stay small
		window = min(window, fallbackContext)
	}
	// Ctrl-C skips this (it runs on the way out, so it must never trap the user).
	rctx, stopSig := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSig()
	existing, _ := a.Mem.Facts()
	stop := ui.Spinner(a.Term, func() string { return "looking for things worth remembering…" })
	facts, err := memory.Reflect(rctx, a.chatter(), model, s.History, existing, window)
	stop()
	if rctx.Err() != nil && ctx.Err() == nil {
		a.dimln("(skipped)")
		return nil
	}
	if err != nil {
		a.dimln("memory: " + err.Error())
		return nil
	}
	if len(facts) == 0 {
		if explicit {
			a.dimln("nothing new to remember")
		}
		return nil
	}
	saved := 0
	for _, f := range facts {
		i, err := a.Pickers.PickIndex(fmt.Sprintf("Remember this about you? %q", f), []string{"yes", "no", "edit first"})
		if err != nil || rctx.Err() != nil {
			a.dimln("(skipped)")
			break
		}
		switch i {
		case 2:
			if f, err = a.Pickers.EditLine("Edit", f); err != nil || strings.TrimSpace(f) == "" {
				continue
			}
			fallthrough
		case 0:
			if a.Mem.Append(f) == nil {
				saved++
			}
		}
	}
	if saved > 0 {
		a.reloadMemory()
		a.okln(fmt.Sprintf("remembered %d new thing(s) — /memory to review", saved))
	}
	return nil
}
