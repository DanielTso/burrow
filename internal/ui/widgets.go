package ui

import (
	"encoding/base64"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/huh/v2"

	"burrow/internal/chat"
	"burrow/internal/dmr"
	"burrow/internal/store"
)

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Spinner redraws one line every 100ms until stop is called, then clears it.
// It does nothing when the terminal isn't rich.
func Spinner(t Term, label func() string) (stop func()) {
	if !t.Rich {
		return func() {}
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; i++ {
			fmt.Fprintf(t.Out, "\r\x1b[K%s", t.Dim(spinFrames[i%len(spinFrames)]+" "+label()))
			select {
			case <-done:
				fmt.Fprint(t.Out, "\r\x1b[K")
				return
			case <-tick.C:
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done); wg.Wait() }) }
}

// ThinkingLine summarises hidden reasoning after the model finishes thinking.
func ThinkingLine(d time.Duration, tokens int) string {
	return fmt.Sprintf("▸ thought for %ds — /think to view", int(d.Round(time.Second)/time.Second))
}

const gib = 1 << 30

// ProgressLine is a pull progress bar: "[█████░░░░░] 42% · 1.2/2.9 GB".
func ProgressLine(current, total int64, width int) string {
	if total <= 0 {
		return fmt.Sprintf("%.1f GB", float64(current)/gib)
	}
	if current > total {
		current = total
	}
	bar := width - 24
	if bar < 10 {
		bar = 10
	}
	filled := int(int64(bar) * current / total)
	return fmt.Sprintf("[%s%s] %d%% · %.1f/%.1f GB", strings.Repeat("█", filled), strings.Repeat("░", bar-filled),
		current*100/total, float64(current)/gib, float64(total)/gib)
}

// OSC52 asks the terminal to put text on the clipboard. Works over SSH and
// inside containers, with no clipboard tool installed.
func OSC52(w io.Writer, text string) {
	fmt.Fprintf(w, "\x1b]52;c;%s\a", base64.StdEncoding.EncodeToString([]byte(text)))
}

// ShortModel drops the namespace: ai/smollm2 → smollm2.
func ShortModel(m string) string {
	if i := strings.LastIndex(m, "/"); i >= 0 {
		return m[i+1:]
	}
	return m
}

// StatusBar is the line printed above each prompt. used/window is how full
// the context is (≈ when estimated); window 0 leaves it out. Past 75%, where
// old turns start being dropped, it turns warning-colored.
func StatusBar(t Term, model, effortDesc string, memoryOn bool, used, window int, estimated bool, cwd string) string {
	mem := "memory off"
	if memoryOn {
		mem = "memory on"
	}
	ctx := ""
	if window > 0 {
		approx := ""
		if estimated {
			approx = "≈"
		}
		ctx = approx + fmtTokens(used) + " / " + fmtTokens(window) + " used"
	}
	if !t.Rich {
		parts := []string{ShortModel(model), effortDesc, mem}
		if ctx != "" {
			parts = append(parts, ctx)
		}
		return strings.Join(append(parts, cwd), " · ")
	}
	s := t.Accent(ShortModel(model)) + t.Dim(" · "+effortDesc+" · "+mem)
	switch {
	case ctx == "":
	case used > window*75/100:
		s += t.Dim(" · ") + t.Warn(ctx)
	default:
		s += t.Dim(" · " + ctx)
	}
	return s + t.Dim(" · "+cwd)
}

// fmtTokens writes a token count short: 850, 2.1k, 8k.
func fmtTokens(n int) string {
	if n < 1024 {
		return strconv.Itoa(n)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1024), ".0") + "k"
}

// IDWidth is the width of the longest model id, so model lists line up.
func IDWidth(models []dmr.Model) int {
	w := 0
	for _, m := range models {
		w = max(w, len(m.ID))
	}
	return w
}

// --- interactive pickers (huh) — kept thin and untested ---

// ErrCancelled is what a picker returns when it was closed with Esc or Ctrl-C.
var ErrCancelled = huh.ErrUserAborted

// newForm puts fields in one form where Esc closes it, as Ctrl-C does. The
// form checks Esc before the field, so while filtering a list Esc closes
// it too; the filter's own Esc bindings only relabel the help line.
func newForm(fields ...huh.Field) *huh.Form {
	km := huh.NewDefaultKeyMap()
	km.Quit = key.NewBinding(key.WithKeys("ctrl+c", "esc"))
	km.Select.SetFilter = key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "close"), key.WithDisabled())
	km.Select.ClearFilter = key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "close"), key.WithDisabled())
	return huh.NewForm(huh.NewGroup(fields...)).WithKeyMap(km)
}

// PickModel shows an arrow-key list of local models. notes (by model id) add
// a remark to a row, like "· too big".
func PickModel(models []dmr.Model, current string, notes map[string]string) (string, error) {
	choice := current
	err := newForm(huh.NewSelect[string]().Title("Pick a model").Options(modelOptions(models, current, notes)...).Value(&choice)).Run()
	return choice, err
}

func modelOptions(models []dmr.Model, current string, notes map[string]string) []huh.Option[string] {
	opts := make([]huh.Option[string], 0, len(models))
	w := IDWidth(models)
	for _, m := range models {
		label := fmt.Sprintf("%-*s %10s  %s", w, m.ID, m.Size, m.Params)
		if note := notes[m.ID]; note != "" {
			label = fmt.Sprintf("%-*s %10s  %-9s · %s", w, m.ID, m.Size, m.Params, note)
		}
		opts = append(opts, huh.NewOption(label, m.ID).Selected(m.ID == current))
	}
	return opts
}

// Settings are the values /settings edits. Temp is "auto" or a number.
type Settings struct {
	Model               string
	Effort              chat.Effort
	Temp                string
	Memory, ThinkAlways bool
}

// SettingsChoices are what each /settings field offers.
type SettingsChoices struct {
	Models       []dmr.Model
	Notes        map[string]string // fit remarks by model id
	EffortLabels map[chat.Effort]string
	Temps        []string
}

// EditSettings is one form over every setting. Esc returns an error.
func EditSettings(cur Settings, ch SettingsChoices) (Settings, error) {
	s := cur
	temps := make([]huh.Option[string], len(ch.Temps))
	for i, t := range ch.Temps {
		temps[i] = huh.NewOption(t, t).Selected(t == s.Temp)
	}
	onOff := func(on, off string, v bool) []huh.Option[bool] {
		return []huh.Option[bool]{huh.NewOption(on, true).Selected(v), huh.NewOption(off, false).Selected(!v)}
	}
	err := newForm(
		huh.NewSelect[string]().Title("Model").Options(modelOptions(ch.Models, s.Model, ch.Notes)...).Value(&s.Model),
		effortSelect("Effort (for "+ShortModel(cur.Model)+")", ch.EffortLabels, &s.Effort),
		huh.NewSelect[string]().Title("Temperature (auto: effort picks it)").Options(temps...).Value(&s.Temp),
		huh.NewSelect[bool]().Title("Memory").Options(onOff("on", "off", s.Memory)...).Value(&s.Memory),
		huh.NewSelect[bool]().Title("Thinking").Options(onOff("always: stream it", "auto: a summary line", s.ThinkAlways)...).Value(&s.ThinkAlways),
	).Run()
	return s, err
}

// PickEffort shows the four effort levels, each with what it does.
func PickEffort(title string, current chat.Effort, labels map[chat.Effort]string) (chat.Effort, error) {
	choice := current
	err := newForm(effortSelect(title, labels, &choice)).Run()
	return choice, err
}

func effortSelect(title string, labels map[chat.Effort]string, choice *chat.Effort) *huh.Select[chat.Effort] {
	var opts []huh.Option[chat.Effort]
	for _, e := range []chat.Effort{chat.Off, chat.Low, chat.Med, chat.High} {
		opts = append(opts, huh.NewOption(fmt.Sprintf("%-4s  %s", e, labels[e]), e).Selected(e == *choice))
	}
	return huh.NewSelect[chat.Effort]().Title(title).Options(opts...).Value(choice)
}

// PickIndex shows items and returns the chosen index.
func PickIndex(title string, items []string) (int, error) {
	choice := 0
	opts := make([]huh.Option[int], len(items))
	for i, it := range items {
		opts[i] = huh.NewOption(it, i)
	}
	err := newForm(huh.NewSelect[int]().Title(title).Options(opts...).Value(&choice)).Run()
	return choice, err
}

// Confirm asks a yes/no question.
func Confirm(prompt string) (bool, error) {
	yes := false
	err := newForm(huh.NewConfirm().Title(prompt).Value(&yes)).Run()
	return yes, err
}

// EditLine lets the user edit one line of text.
func EditLine(title, initial string) (string, error) {
	v := initial
	err := newForm(huh.NewInput().Title(title).Value(&v)).Run()
	return v, err
}

// Highlight draws a search snippet with its matched words standing out:
// accent-colored in a rich terminal, [bracketed] otherwise.
func Highlight(t Term, snippet string) string {
	var b strings.Builder
	for {
		pre, rest, ok := strings.Cut(snippet, store.HitStart)
		b.WriteString(pre)
		if !ok {
			return b.String()
		}
		word, after, _ := strings.Cut(rest, store.HitEnd)
		if t.Rich {
			b.WriteString(t.Accent(word))
		} else {
			b.WriteString("[" + word + "]")
		}
		snippet = after
	}
}
