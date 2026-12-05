package repl

import (
	"context"
	"fmt"
	"time"

	"burrow/internal/chat"
	"burrow/internal/dmr"
)

// ownGrace is how far past burrow's own last use Model Runner's "last used"
// stamp may sit and still count as burrow's: the two clocks and the moments
// they are read differ a little.
const ownGrace = 2 * time.Second

// tracked is the Chatter burrow talks to models through. Every request it
// finishes, whoever made it (a turn, /code, reflection), is recorded, so
// burrow can tell a model it used itself from one another app loaded.
type tracked struct {
	chat.Chatter
	a *App
}

func (t tracked) Stream(ctx context.Context, req dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	u, err := t.Chatter.Stream(ctx, req, on)
	t.a.markUsed(req.Model, time.Now())
	return u, err
}

// chatter is a.Chat with use tracking; use it wherever a model is called.
func (a *App) chatter() chat.Chatter { return tracked{a.Chat, a} }

// markUsed records that burrow finished using model at the given time.
func (a *App) markUsed(model string, at time.Time) {
	if a.usedAt == nil {
		a.usedAt = map[string]time.Time{}
	}
	a.usedAt[chat.NormalizeRef(model)] = at
}

// unload stops a loaded model and says so. A failure is only a warning: what
// the caller was doing goes on.
func (a *App) unload(ctx context.Context, name string) bool {
	if err := a.DMR.Unload(ctx, name); err != nil {
		a.warnln(fmt.Sprintf("couldn't unload %s: %v", shortName(name), err))
		return false
	}
	a.dimln("unloaded " + shortName(name) + " to free memory")
	return true
}

// leave unloads the model the session is switching away from, so models
// don't pile up in memory (Model Runner never evicts one). It does so only
// for burrow's own model: one burrow used in this process that Model Runner
// hasn't seen used since. A later use, or no timestamp to judge by, means
// another app may be using it, so it stays loaded and nothing is said.
func (a *App) leave(ctx context.Context, from, to string) {
	if chat.NormalizeRef(from) == chat.NormalizeRef(to) {
		return
	}
	used, ok := a.usedAt[chat.NormalizeRef(from)]
	if !ok {
		return
	}
	running, err := a.DMR.Loaded(ctx)
	if err != nil {
		a.warnln(fmt.Sprintf("couldn't check whether %s is still loaded: %v", shortName(from), err))
		return
	}
	for _, r := range running {
		if chat.NormalizeRef(r.Model) != chat.NormalizeRef(from) {
			continue
		}
		if r.LastUsed.IsZero() || r.LastUsed.After(used.Add(ownGrace)) {
			return
		}
		a.unload(ctx, r.Model)
		return
	}
}
