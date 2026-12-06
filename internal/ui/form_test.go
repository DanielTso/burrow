package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

func press(f *huh.Form, keys ...tea.KeyPressMsg) {
	f.Init()
	for _, k := range keys {
		m, _ := f.Update(k)
		f = m.(*huh.Form)
	}
}

var (
	escKey   = tea.KeyPressMsg{Code: tea.KeyEscape}
	slashKey = tea.KeyPressMsg{Code: '/', Text: "/"}
	aKey     = tea.KeyPressMsg{Code: 'a', Text: "a"}
)

// Esc closes every picker, as Ctrl-C does; the caller sees it as cancelled.
func TestEscClosesPickers(t *testing.T) {
	choice := 0
	sel := newForm(huh.NewSelect[int]().Options(huh.NewOptions(1, 2, 3)...).Value(&choice))
	press(sel, escKey)
	require(t, sel.State == huh.StateAborted, "select", sel.State)

	filtering := newForm(huh.NewSelect[int]().Options(huh.NewOptions(1, 2, 3)...).Value(&choice))
	press(filtering, slashKey, aKey, escKey)
	require(t, filtering.State == huh.StateAborted, "while filtering", filtering.State)

	yes := false
	conf := newForm(huh.NewConfirm().Value(&yes))
	press(conf, escKey)
	require(t, conf.State == huh.StateAborted, "confirm", conf.State)

	v := ""
	in := newForm(huh.NewInput().Value(&v))
	press(in, escKey)
	require(t, in.State == huh.StateAborted, "input", in.State)
}
