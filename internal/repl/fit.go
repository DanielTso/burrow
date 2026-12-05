package repl

import (
	"context"
	"fmt"
	"strings"

	"burrow/internal/chat"
	"burrow/internal/dmr"
	"burrow/internal/hw"
)

// offMachine says why this machine's memory isn't the memory Model Runner's
// models get, or "" when it is. Inside burrow's own container the host's
// memory isn't visible.
func (a *App) offMachine() string {
	switch {
	case a.Getenv("BURROW_DOCKER") == "1":
		return "burrow runs in its Docker image"
	case !hw.Local(a.DMR.BaseURL):
		return "Model Runner is on another machine"
	}
	return ""
}

// DetectHW sets HW when Model Runner runs on this machine and its memory can
// be read. Otherwise HW stays nil and every fit check is skipped.
func (a *App) DetectHW() {
	if a.offMachine() != "" {
		return
	}
	if m, err := hw.Detect(); err == nil {
		a.HW = &m
	}
}

// windowFor is the context window burrow would run m with.
func (a *App) windowFor(m dmr.Model) int {
	caps := a.capsFor(m)
	switch {
	case caps.ContextExplicit:
		return caps.Context
	case a.discovered[m.ID] > 0:
		return a.discovered[m.ID]
	}
	return fallbackContext
}

// needAt estimates the bytes m needs at window tokens of context (0: unknown).
func (a *App) needAt(m dmr.Model, window int) int64 {
	return hw.Need(hw.ParseSize(m.Size), a.capsFor(m).ParamsB, window)
}

// fit rates m against this machine's memory (Unknown when HW is nil).
func (a *App) fit(m dmr.Model) hw.Fit {
	if a.HW == nil {
		return hw.Unknown
	}
	return a.HW.Fit(a.needAt(m, a.windowFor(m)))
}

// fitNotes labels each model for the picker; nil when HW is nil.
func (a *App) fitNotes() map[string]string {
	if a.HW == nil {
		return nil
	}
	notes := map[string]string{}
	for _, m := range a.Models {
		if f := a.fit(m).String(); f != "" {
			notes[m.ID] = f
		}
	}
	return notes
}

// PickModel asks the user for a model, with each one's fit shown.
func (a *App) PickModel(current string) (string, error) {
	return a.Pickers.PickModel(a.Models, current, a.fitNotes())
}

// modelByRef finds a listed model by reference, as Model Runner may spell it
// without a tag or namespace.
func (a *App) modelByRef(ref string) (dmr.Model, bool) {
	want := chat.NormalizeRef(ref)
	for _, m := range a.Models {
		if chat.NormalizeRef(m.ID) == want {
			return m, true
		}
	}
	return dmr.Model{}, false
}

// kContext writes a window the way people say it: "an 8k context".
func kContext(window int) string {
	k := fmt.Sprintf("%dk", window/1024)
	if strings.HasPrefix(k, "8") || strings.HasPrefix(k, "11") || strings.HasPrefix(k, "18") {
		return "an " + k + " context"
	}
	return "a " + k + " context"
}

// warnIfTooBig warns before a model that won't fit is loaded: on its own, or
// together with the models Model Runner already has loaded. window is the
// context useModel settled on. It says nothing when the fit is unknown.
func (a *App) warnIfTooBig(ctx context.Context, m dmr.Model, window int) {
	if a.HW == nil {
		return
	}
	need := a.needAt(m, window)
	switch a.HW.Fit(need) {
	case hw.TooBig:
		a.warnln(fmt.Sprintf("%s needs about %s at %s, more than the ~%s this machine has for models; it may be very slow or crash your desktop. /model picks another.",
			shortName(m.ID), hw.GB(need), kContext(window), hw.GB(a.HW.Budget)))
	case hw.Fits, hw.Tight:
		a.warnIfCrowded(ctx, m, need)
	}
}

// crowder is a model Model Runner has loaded that takes memory the new one needs.
type crowder struct {
	name string // as Model Runner names it, so it can be unloaded by that name
	need int64
}

// warnIfCrowded handles a model that fits alone but not beside the models
// already loaded. An interactive session is offered to unload them, since
// another app may be using one. A one-shot run never prompts: it prints the
// command instead.
func (a *App) warnIfCrowded(ctx context.Context, m dmr.Model, need int64) {
	running, err := a.DMR.Loaded(ctx)
	if err != nil {
		return
	}
	total := need
	var others []crowder
	for _, r := range running {
		if chat.NormalizeRef(r.Model) == chat.NormalizeRef(m.ID) {
			continue
		}
		o, ok := a.modelByRef(r.Model)
		if !ok {
			continue
		}
		if n := a.needAt(o, a.windowFor(o)); n > 0 {
			total += n
			others = append(others, crowder{r.Model, n})
		}
	}
	if len(others) == 0 || total <= a.HW.Budget {
		return
	}
	names := make([]string, len(others))
	for i, o := range others {
		names[i] = o.name
	}
	verb, them := "is", "it"
	if len(others) > 1 {
		verb, them = "are", "them"
	}
	msg := fmt.Sprintf("%s %s still loaded; with %s that's about %s, more than the ~%s this machine has for models.",
		strings.Join(names, ", "), verb, shortName(m.ID), hw.GB(total), hw.GB(a.HW.Budget))
	if a.Err != nil {
		a.warnln(msg + " Stop " + them + " with: docker model unload " + strings.Join(names, " "))
		return
	}
	a.warnln(msg)
	for _, o := range others {
		ok, err := a.Pickers.Confirm("unload " + o.name + " to make room? another app may be using it")
		if err != nil {
			return
		}
		if ok && a.unload(ctx, o.name) {
			total -= o.need
		}
		if total <= a.HW.Budget {
			return
		}
	}
}
