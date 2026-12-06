package repl

import (
	"strconv"

	"burrow/internal/chat"
	"burrow/internal/hw"
)

// Snapshot is what a front end shows about the running chat, read in one
// go so the front end never touches App while a command runs.
type Snapshot struct {
	Model, SessionID string
	Effort           chat.Effort
	EffortDesc       string // what effort does on this model, temp override included
	Temp             string // "auto" or the /temp override
	Memory           bool   // on for this chat (off when incognito)
	Incognito        bool
	ThinkAlways      bool
	Used, Window     int // context tokens used / the window
	Estimated        bool
	Cwd              string
	Models           []ModelRow
	HW               *hw.Memory // nil: fit checks are off
	OffMachine       string     // why the machine's memory isn't Model Runner's ("" when it is)
	Web              string     // "tavily · auto", "off", "no key"
}

// ModelRow is one local model, with how it fits this machine ("" unknown).
type ModelRow struct {
	ID, Size, Params, Fit string
}

// Snapshot reads the chat's state. Call it only where App is safe to read
// (between commands).
func (a *App) Snapshot() Snapshot {
	s := Snapshot{Cwd: a.displayCwd(), ThinkAlways: a.ThinkAlways, HW: a.HW, OffMachine: a.offMachine(), Web: "no key"}
	if a.Web != nil {
		s.Web = a.Web.Name() + " · " + a.Cfg.Web.Mode
	}
	for _, m := range a.Models {
		s.Models = append(s.Models, ModelRow{ID: m.ID, Size: m.Size, Params: m.Params, Fit: a.fit(m).String()})
	}
	if a.Sess == nil {
		return s
	}
	s.Model, s.SessionID, s.Effort, s.Incognito = a.Sess.Model, a.Sess.ID, a.Sess.Effort, a.Sess.Incognito
	s.EffortDesc = chat.Describe(a.Sess.Effort, a.Sess.Caps, a.Sess.Temp)
	s.Temp = "auto"
	if a.Sess.Temp != nil {
		s.Temp = strconv.FormatFloat(*a.Sess.Temp, 'f', -1, 64)
	}
	s.Memory = a.Cfg.Memory.Enabled && !a.Sess.Incognito
	s.Used, s.Estimated = a.Sess.ContextUse()
	s.Window = a.Sess.Caps.Context
	return s
}
