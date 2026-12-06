package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"burrow/internal/hw"
	"burrow/internal/ui"
)

const (
	chatsWidth = 28
	sideWidth  = 34
	minCenter  = 40
)

var (
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	accentStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("5")).Bold(true)
	goodStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	warnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	badStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	selStyle    = lipgloss.NewStyle().Reverse(true)
)

func dim(s string) string    { return dimStyle.Render(s) }
func accent(s string) string { return accentStyle.Render(s) }

// columns are the widths of the chats sidebar, the middle and the side
// panels. A sidebar that would squeeze the middle below minCenter hides.
func (m *model) columns() (left, center, right int) {
	if m.chatsOn {
		left = chatsWidth
	}
	if m.sideOn && m.h-1 >= m.sideRows() {
		right = sideWidth
	}
	center = m.w - left - right
	if center < minCenter && left > 0 {
		center, left = center+left, 0
	}
	if center < minCenter && right > 0 {
		center, right = center+right, 0
	}
	return left, center, right
}

// sideRows is the height the side panels need: dashboard, machine and at
// least one row of models.
func (m *model) sideRows() int {
	return len(m.dashboard(sideWidth-2)) + len(m.machine(sideWidth-2)) + 4 + 3
}

// rows are the heights of the middle column's parts: transcript, thinking
// pane (0 when hidden), suggestions (0 when none) and input, plus the
// one-line footer under everything.
func (m *model) rows() (transcript, think, sugg, input int) {
	avail := m.h - 1
	input = min(max(m.input.LineCount(), 1), 6) + 2
	room := avail - input - 3 // the transcript keeps 3 rows
	if n := len(m.suggestions()); n > 0 && room >= 3 {
		sugg = min(min(n, 6)+2, room)
		room -= sugg
	}
	if m.thinkOpen && m.reasoning != "" && room >= 4 {
		think = min(max((avail-input-sugg)/3, 4), room)
	}
	transcript = max(avail-input-sugg-think, 3)
	return
}

// layout sizes the panes and refreshes the transcript after each update.
func (m *model) layout() {
	if !m.sized {
		return
	}
	if !slices.Contains(m.order(), m.focus) { // its pane was hidden
		m.focusOn(inInput)
	}
	_, center, _ := m.columns()
	tH, thinkH, _, inH := m.rows()
	inner := max(center-2, 10)
	m.input.SetWidth(inner)
	m.input.SetHeight(inH - 2)
	if m.view.Width() != inner || m.view.Height() != tH-2 {
		m.view.SetWidth(inner)
		m.view.SetHeight(max(tH-2, 1))
		m.trDirty = true
	}
	if m.trDirty {
		m.width.Store(int64(inner))
		m.view.SetContent(m.tr.view(inner))
		m.trDirty = false
		if m.follow {
			m.view.GotoBottom()
		}
	}
	if thinkH > 0 {
		m.think.SetWidth(inner)
		m.think.SetHeight(thinkH - 2)
		m.think.SetContent(dim(strings.TrimSpace(m.reasoning)))
		if m.live.on {
			m.think.GotoBottom()
		}
	}
	if m.diff != nil {
		w, h := m.modalSize()
		m.diff.vp.SetWidth(w - 2)
		m.diff.vp.SetHeight(h - 4)
	}
	if d := m.doc; d != nil {
		w, h := m.modalSize()
		d.vp.SetWidth(w - 2)
		d.vp.SetHeight(h - 4)
	}
}

func (m *model) modalSize() (w, h int) {
	return max(min(m.w-8, 100), 30), max(m.h-6, 8)
}

func (m *model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "burrow"
	return v
}

func (m *model) render() string {
	if !m.sized {
		return "starting burrow…"
	}
	left, center, right := m.columns()
	tH, thinkH, suggH, inH := m.rows()

	title := "chat"
	if m.snap.Model != "" {
		title = ui.ShortModel(m.snap.Model)
		if m.snap.Incognito {
			title += " · incognito"
		}
	}
	mid := []string{box(title, strings.Split(m.view.View(), "\n"), center, tH, m.focus == inTranscript)}
	if thinkH > 0 {
		t := "thinking"
		if m.live.on && m.live.thinking && !m.live.sawAnswer {
			t = "thinking…"
		}
		mid = append(mid, box(t, strings.Split(m.think.View(), "\n"), center, thinkH, false))
	}
	if suggH > 0 {
		mid = append(mid, box("commands · Tab completes", m.suggestionLines(center-2), center, suggH, false))
	}
	inTitle := "message"
	if m.busy() {
		inTitle = "message · busy (Ctrl-C stops)"
	}
	mid = append(mid, box(inTitle, strings.Split(m.input.View(), "\n"), center, inH, m.focus == inInput))

	cols := []string{}
	if left > 0 {
		cols = append(cols, m.chatsPanel(left, m.h-1))
	}
	cols = append(cols, lipgloss.JoinVertical(lipgloss.Left, mid...))
	if right > 0 {
		cols = append(cols, m.sidePanel(right, m.h-1))
	}
	screen := lipgloss.JoinHorizontal(lipgloss.Top, cols...) + "\n" + m.footer()

	switch {
	case m.form != nil:
		return overlay(screen, m.formBox(), m.w, m.h)
	case m.diff != nil:
		return overlay(screen, m.diffBox(), m.w, m.h)
	case m.doc != nil:
		return overlay(screen, m.docBox(), m.w, m.h)
	case m.help:
		return overlay(screen, m.helpBox(), m.w, m.h)
	}
	return screen
}

// overlay draws top centered over base.
func overlay(base, top string, w, h int) string {
	x := max((w-lipgloss.Width(top))/2, 0)
	y := max((h-lipgloss.Height(top))/2, 0)
	return lipgloss.NewCompositor(lipgloss.NewLayer(base), lipgloss.NewLayer(top).X(x).Y(y).Z(1)).Render()
}

// box draws lines in a rounded frame exactly w×h, the title in the top edge.
// Lines are cut or padded to fit.
func box(title string, lines []string, w, h int, focused bool) string {
	edge := dimStyle
	if focused {
		edge = accentStyle
	}
	inner := max(w-2, 0)
	t := ""
	if title != "" && inner > 4 {
		t = " " + ansi.Truncate(title, inner-4, "…") + " "
	}
	top := edge.Render("╭─") + edge.Render(t) + edge.Render(strings.Repeat("─", max(inner-1-ansi.StringWidth(t), 0))+"╮")
	out := []string{top}
	for i := 0; i < h-2; i++ {
		l := ""
		if i < len(lines) {
			l = ansi.Truncate(lines[i], inner, "…")
		}
		out = append(out, edge.Render("│")+l+strings.Repeat(" ", max(inner-ansi.StringWidth(l), 0))+edge.Render("│"))
	}
	out = append(out, edge.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return strings.Join(out, "\n")
}

func (m *model) suggestionLines(w int) []string {
	sugg := m.suggestions()
	pick, _ := commandName(m.input.Value())
	var out []string
	for i, c := range sugg {
		if i == 6 {
			break
		}
		name := fmt.Sprintf("/%-10s", c.Name)
		if c.Name == pick {
			name = accent(name)
		}
		out = append(out, name+" "+dim(ansi.Truncate(strings.TrimSpace(c.Args+"  "+c.Help), max(w-12, 0), "…")))
	}
	return out
}

func (m *model) footer() string {
	hints := map[focus]string{
		inInput:      "Enter send · Tab next pane · Alt-T temp · F1 keys",
		inChats:      "↑↓ pick · Enter open · type to search · Esc back",
		inTranscript: "↑↓ PgUp PgDn scroll · Esc back",
		inModels:     "↑↓ pick · Enter switch · b find more on Docker Hub",
	}[m.focus]
	right := m.note
	if right == "" {
		right = "shift+drag selects text · Ctrl-D quits"
	}
	gap := max(m.w-ansi.StringWidth(hints)-ansi.StringWidth(right)-2, 1)
	return ansi.Truncate(" "+dim(hints)+strings.Repeat(" ", gap)+warnOrDim(right, m.note != ""), m.w, "")
}

func warnOrDim(s string, warn bool) string {
	if warn {
		return warnStyle.Render(s)
	}
	return dim(s)
}

func (m *model) chatsPanel(w, h int) string {
	inner := w - 2
	var lines []string
	q := m.chatQuery
	switch {
	case q != "":
		lines = append(lines, accent("/ ")+q)
	case m.focus == inChats:
		lines = append(lines, dim("type to search"))
	default:
		lines = append(lines, dim("Tab here to browse"))
	}
	lines = append(lines, "")
	if len(m.chats) == 0 {
		lines = append(lines, dim("no saved chats"))
	}
	per := 2
	room := max((h-2-len(lines))/per, 1)
	first := max(min(m.chatAt-room/2, len(m.chats)-room), 0)
	for i := first; i < len(m.chats) && i < first+room; i++ {
		c := m.chats[i]
		mark := "  "
		if c.id == m.snap.SessionID {
			mark = accent("● ")
		}
		title := ansi.Truncate(c.title, inner-2, "…")
		if i == m.chatAt && m.focus == inChats {
			title = selStyle.Render(title)
		}
		sub := c.updated.Format("Jan 2") + " · " + ui.ShortModel(c.model)
		if c.snippet != "" {
			sub = ui.Highlight(m.app.Term, strings.Join(strings.Fields(c.snippet), " "))
		}
		lines = append(lines, mark+title, "  "+dim(ansi.Truncate(sub, inner-2, "…")))
	}
	return box("chats", lines, w, h, m.focus == inChats)
}

func (m *model) sidePanel(w, h int) string {
	dash := m.dashboard(w - 2)
	mach := m.machine(w - 2)
	dashH, machH := len(dash)+2, len(mach)+2
	modH := max(h-dashH-machH, 3)
	return lipgloss.JoinVertical(lipgloss.Left,
		box("dashboard", dash, w, dashH, false),
		box("machine", mach, w, machH, false),
		box("models", m.modelLines(w-2, modH-2), w, modH, m.focus == inModels))
}

func (m *model) dashboard(w int) []string {
	s := m.snap
	if s.Model == "" {
		return []string{dim("starting…")}
	}
	mem := "off"
	if s.Memory {
		mem = "on"
	}
	used, est := s.Used, s.Estimated
	if m.live.on {
		used, est = m.live.base+m.live.answerTokens, true
	}
	lines := []string{
		dim("effort ") + string(s.Effort),
		dim("       " + ansi.Truncate(s.EffortDesc, w-7, "…")),
		dim("temp   ") + s.Temp,
		dim("memory ") + mem,
		dim("think  ") + map[bool]string{true: "always", false: "auto"}[s.ThinkAlways],
		dim("web    ") + s.Web,
		"",
		dim("context ") + ctxFigure(used, s.Window, est),
		gauge(used, s.Window, w),
	}
	rate := m.live.lastRate
	if m.live.on && m.live.rate > 0 {
		rate = m.live.rate
	}
	sp := "—"
	if rate > 0 {
		sp = fmt.Sprintf("%.1f tok/s", rate)
		if m.live.on {
			sp = accent(sp)
		}
	}
	return append(lines, dim("speed   ")+sp)
}

func ctxFigure(used, window int, est bool) string {
	if window <= 0 {
		return "—"
	}
	approx := ""
	if est {
		approx = "≈"
	}
	s := approx + ui.FmtTokens(used) + " / " + ui.FmtTokens(window)
	if used > window*75/100 {
		return warnStyle.Render(s)
	}
	return s
}

// gauge is a bar of how full the context is; it turns warning-coloured
// past 75%, where old turns start being dropped.
func gauge(used, window, w int) string {
	if window <= 0 || w < 4 {
		return ""
	}
	n := min(used*w/window, w)
	bar := strings.Repeat("█", n)
	style := goodStyle
	if used > window*75/100 {
		style = warnStyle
	}
	return style.Render(bar) + dim(strings.Repeat("░", w-n))
}

func (m *model) machine(w int) []string {
	var lines []string
	s := m.snap
	switch {
	case s.HW == nil && s.OffMachine != "":
		lines = append(lines, dim(ansi.Truncate(s.OffMachine, w, "…")))
	case s.HW == nil:
		lines = append(lines, dim("memory unknown"))
	default:
		lines = append(lines, dim(ansi.Truncate(s.HW.Desc, w, "…")))
		lines = append(lines, dim("budget ")+hw.GB(s.HW.Budget))
		// Always both rows, so the panel's height (and whether the side
		// panels fit) doesn't change when the first sample arrives.
		gpu, ram := dim("—"), dim("—")
		if u := m.usage.usage; m.usage.ok && u.GPUUsed > 0 {
			gpu = hw.GB(u.GPUUsed) + dim(" in use")
		}
		if u := m.usage.usage; m.usage.ok && u.RAMFree > 0 {
			ram = hw.GB(u.RAMFree) + dim(" free")
		}
		lines = append(lines, dim("GPU    ")+gpu, dim("RAM    ")+ram)
	}
	loaded := dim("none")
	if len(m.usage.loaded) > 0 {
		var names []string
		for _, l := range m.usage.loaded {
			names = append(names, ui.ShortModel(l))
		}
		loaded = strings.Join(names, ", ")
	}
	return append(lines, dim("loaded ")+ansi.Truncate(loaded, w-7, "…"))
}

func (m *model) modelLines(w, h int) []string {
	var lines []string
	rows := m.snap.Models
	room := max(h-2*len(m.pulls), 1)
	first := max(min(m.modelAt-room/2, len(rows)-room), 0)
	for i := first; i < len(rows) && i < first+room; i++ {
		r := rows[i]
		mark := "  "
		if r.ID == m.snap.Model {
			mark = accent("● ")
		}
		fit := fitLabel(r.Fit)
		name := ansi.Truncate(ui.ShortModel(r.ID), max(w-2-ansi.StringWidth(fit)-1, 4), "…")
		if i == m.modelAt && m.focus == inModels {
			name = selStyle.Render(name)
		}
		gap := max(w-2-ansi.StringWidth(name)-ansi.StringWidth(fit), 1)
		lines = append(lines, mark+name+strings.Repeat(" ", gap)+fit)
	}
	for _, p := range m.pulls {
		lines = append(lines, accent("↓ ")+ansi.Truncate(p.ref, w-2, "…"), ui.ProgressLine(p.cur, p.total, w))
	}
	return lines
}

func fitLabel(f string) string {
	switch f {
	case "fits":
		return goodStyle.Render(f)
	case "tight":
		return warnStyle.Render(f)
	case "too big":
		return badStyle.Render(f)
	}
	return ""
}

func (m *model) formBox() string {
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("5")).Padding(0, 1).Render(m.form.form.View())
}

func (m *model) diffBox() string {
	w, h := m.modalSize()
	lines := strings.Split(m.diff.vp.View(), "\n")
	lines = append(lines, "", accent("apply? ")+dim("y yes · n no · ↑↓ PgUp PgDn scroll · Esc cancel"))
	return box("/code wants to make this change", lines, w, h, true)
}

func (m *model) docBox() string {
	w, h := m.modalSize()
	lines := strings.Split(m.doc.vp.View(), "\n")
	if m.doc.formatting && m.doc.w == 0 {
		lines = []string{dim("formatting…")}
	}
	pct := int(m.doc.vp.ScrollPercent() * 100)
	lines = append(lines, "", dim(fmt.Sprintf("↑↓ PgUp PgDn scroll · Esc closes · %d%%", pct)))
	return box(m.doc.title, lines, w, h, true)
}

func (m *model) helpBox() string {
	keys := [][2]string{
		{"Enter", "send the message or command"},
		{"Alt-Enter", "new line in the message"},
		{"/", "commands: type to filter, Tab completes"},
		{"Up / Down", "earlier messages"},
		{"Tab", "complete, or move to the next pane"},
		{"Ctrl-T", "show or hide thinking"},
		{"Alt-T", "change the temperature"},
		{"Ctrl-B", "show or hide the chats sidebar"},
		{"Ctrl-P", "show or hide the side panels"},
		{"Ctrl-Y", "copy the last answer"},
		{"PgUp / PgDn", "scroll the chat (the mouse wheel too)"},
		{"Shift-drag", "select text with the mouse"},
		{"Ctrl-C", "stop a reply or command; twice quits"},
		{"Ctrl-D", "quit"},
	}
	var lines []string
	for _, k := range keys {
		lines = append(lines, accent(fmt.Sprintf(" %-12s", k[0]))+" "+k[1])
	}
	lines = append(lines, "", dim(" any key closes"))
	return box("keys", lines, 60, len(lines)+2, true)
}
