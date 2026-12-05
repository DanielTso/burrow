package repl

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"burrow/internal/chat"
	"burrow/internal/config"
	"burrow/internal/dmr"
	"burrow/internal/hw"
)

const gib = int64(1) << 30

// The fake runner's models need (weights + 1 GiB cache at 8k + 0.5 GiB):
// ai/smollm2 1.1 GB, ai/qwen3:4b 3.8 GB, ai/mistral:latest 5.6 GB.

func withHW(a *App, budget int64) {
	a.HW = &hw.Memory{Budget: budget, Desc: "test machine"}
}

// psJSON is /engines/ps for the given loaded models, all last used at when.
func psJSON(when time.Time, models ...string) string {
	var items []string
	for _, m := range models {
		items = append(items, fmt.Sprintf(`{"backend_name":"llama.cpp","model_name":%q,"mode":"completion","last_used":%q}`,
			m, when.UTC().Format(time.RFC3339Nano)))
	}
	return "[" + strings.Join(items, ",") + "]"
}

func lineWith(out, needle string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, needle) {
			return l
		}
	}
	return ""
}

func TestModelsListShowsFit(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	withHW(a, 4*gib)
	_, _, err := Dispatch(context.Background(), a, "/models")
	require(t, err == nil, err)
	s := out.String()
	require(t, strings.HasPrefix(s, "memory for models: ~4.0 GB (test machine)\n"), s)
	require(t, strings.Contains(lineWith(s, "ai/mistral:latest"), "too big"), s)
	require(t, strings.Contains(lineWith(s, "ai/qwen3:4b"), "tight"), s)
	require(t, strings.Contains(lineWith(s, "ai/smollm2"), "fits"), s)
}

func TestModelsListUnchangedWithoutHW(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	_, _, err := Dispatch(context.Background(), a, "/models")
	require(t, err == nil, err)
	s := out.String()
	require(t, !strings.Contains(s, "memory for models") && !strings.Contains(s, "fits") &&
		!strings.Contains(s, "tight") && !strings.Contains(s, "too big"), s)
	require(t, strings.Contains(lineWith(s, "ai/mistral:latest"), "4.07 GiB"), s)
}

func TestFitUsesTheWindowBurrowWillRun(t *testing.T) {
	m := dmr.Model{ID: "ai/mistral:latest", Params: "7.25 B", Size: "4.07 GiB"}
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", &fakeRunner{}, nil)
	withHW(a, 6*gib)
	require(t, a.fit(m) == hw.Tight, a.fit(m)) // 4.07 + 1 + 0.5 GiB at the 8k fallback
	a.discovered["ai/mistral:latest"] = 32768  // Model Runner has a 32k window stored
	require(t, a.fit(m) == hw.TooBig, a.fit(m))
	a.Cfg.Models = map[string]config.ModelOverride{"ai/mistral:latest": {Context: 1024}} // the user's wins
	require(t, a.fit(m) == hw.Fits, a.fit(m))
}

func TestFitFromNameWhenRunnerReportsNothing(t *testing.T) {
	// Model Runner gave no size or parameters: 4B comes from the name.
	m := dmr.Model{ID: "ai/qwen3:4b-instruct-2507"}
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", &fakeRunner{}, nil)
	withHW(a, 6*gib)
	require(t, a.fit(m) == hw.Fits, a.fit(m)) // 2.4 + 1 + 0.5 GiB
	require(t, a.fit(dmr.Model{ID: "ai/mystery"}) == hw.Unknown, "nothing to estimate from")
	a.HW = nil
	require(t, a.fit(m) == hw.Unknown, "no HW, no verdict")
}

func TestPickerGetsFitNotes(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	p := a.Pickers.(*fakePickers)
	p.model = "ai/smollm2"
	withHW(a, 4*gib)
	_, _, err := Dispatch(context.Background(), a, "/model")
	require(t, err == nil, err)
	require(t, p.notes["ai/mistral:latest"] == "too big" && p.notes["ai/qwen3:4b"] == "tight" && p.notes["ai/smollm2"] == "fits", p.notes)

	a.HW = nil
	_, _, err = Dispatch(context.Background(), a, "/model")
	require(t, err == nil && p.notes == nil, err, p.notes)
}

func TestSwitchToTooBigModelWarns(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	withHW(a, 4*gib)
	_, _, err := Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, err == nil && a.Sess.Model == "ai/mistral:latest", err, a.Sess.Model) // a warning, not a refusal
	want := "mistral:latest needs about 5.6 GB at an 8k context, more than the ~4.0 GB this machine has for models; " +
		"it may be very slow or crash your desktop. /model picks another."
	require(t, strings.Contains(out.String(), want), out.String())
}

func TestSwitchToFittingModelDoesNotWarn(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	withHW(a, 6*gib)
	for _, cmd := range []string{"/model ai/qwen3:4b", "/model ai/mistral"} { // fits, then tight
		out.Reset()
		_, _, err := Dispatch(context.Background(), a, cmd)
		require(t, err == nil, err)
		require(t, !strings.Contains(out.String(), "needs about") && !strings.Contains(out.String(), "loaded"), out.String())
	}
}

func TestNoWarningWithoutHW(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	_, _, err := Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, err == nil && !strings.Contains(out.String(), "needs about"), err, out.String())
}

func TestUnknownFitDoesNotWarn(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	a.HW = &hw.Memory{Budget: 1, Desc: "tiny"}
	a.useModel(context.Background(), dmr.Model{ID: "ai/mystery:latest"}, chat.Med)
	require(t, !strings.Contains(out.String(), "needs about"), out.String())
}

// The warning names the window useModel settled on, not a guess.
func TestWarningUsesTheSettledWindow(t *testing.T) {
	f := &fakeRunner{}
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, func(c *config.Config) { c.Context = 4096 })
	withHW(a, 4*gib)
	Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, strings.Contains(out.String(), "needs about 5.1 GB at a 4k context"), out.String())

	f2 := &fakeRunner{ctxSize: 16384} // Model Runner has 16k stored
	a, out = newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f2, nil)
	withHW(a, 4*gib)
	Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, strings.Contains(out.String(), "needs about 6.6 GB at a 16k context"), out.String())
}

func TestStartAndResumeWarnToo(t *testing.T) {
	f := &fakeRunner{}
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, nil)
	withHW(a, 4*gib)
	require(t, a.StartSession(context.Background(), "ai/mistral", false) == nil)
	require(t, strings.Contains(out.String(), "mistral:latest needs about"), out.String())
	a.Sess.Send(context.Background(), "first", func(dmr.Delta) {})
	id := a.Sess.ID
	Dispatch(context.Background(), a, "/model ai/smollm2")
	out.Reset()
	_, _, err := Dispatch(context.Background(), a, "/resume "+id)
	require(t, err == nil && a.Sess.Model == "ai/mistral:latest", err, a.Sess.Model)
	require(t, strings.Contains(out.String(), "mistral:latest needs about"), out.String())
}

// --- the target fits alone, but not beside what is already loaded ---

func crowdedApp(t *testing.T, ps string) (*App, *fakeRunner, *bytes.Buffer) {
	t.Helper()
	f := &fakeRunner{get: map[string]string{"/engines/ps": ps}}
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, nil)
	withHW(a, 6*gib)
	return a, f, out
}

func TestLoadedModelsCountOneShotPrintsTheCommand(t *testing.T) {
	a, f, out := crowdedApp(t, psJSON(time.Now(), "ai/mistral")) // 5.6 GB loaded
	var errb bytes.Buffer
	a.Err = &errb // one-shot
	_, _, err := Dispatch(context.Background(), a, "/model ai/qwen3:4b")
	require(t, err == nil && a.Sess.Model == "ai/qwen3:4b", err)
	want := "burrow: ai/mistral is still loaded; with qwen3:4b that's about 9.4 GB, more than the ~6.0 GB this machine " +
		"has for models. Stop it with: docker model unload ai/mistral\n"
	require(t, errb.String() == want, errb.String())
	require(t, len(a.Pickers.(*fakePickers).asked) == 0 && f.unloads == 0, "one-shot must never prompt or unload", a.Pickers.(*fakePickers).asked)
	require(t, !strings.Contains(out.String(), "loaded"), out.String()) // nothing in the answer stream
}

func TestLoadedModelsCountInteractiveConfirmYesUnloads(t *testing.T) {
	a, f, out := crowdedApp(t, psJSON(time.Now(), "ai/mistral"))
	p := a.Pickers.(*fakePickers)
	p.confirm = true
	_, _, err := Dispatch(context.Background(), a, "/model ai/qwen3:4b")
	require(t, err == nil && a.Sess.Model == "ai/qwen3:4b", err)
	require(t, len(p.asked) == 1 && p.asked[0] == "unload ai/mistral to make room? another app may be using it", p.asked)
	require(t, len(f.unloaded) == 1 && f.unloaded[0] == "ai/mistral", f.unloaded)
	s := out.String()
	require(t, strings.Contains(s, "ai/mistral is still loaded; with qwen3:4b that's about 9.4 GB") &&
		!strings.Contains(s, "docker model unload") && strings.Contains(s, "unloaded mistral to free memory"), s)
}

func TestLoadedModelsCountInteractiveConfirmNoKeepsIt(t *testing.T) {
	a, f, out := crowdedApp(t, psJSON(time.Now(), "ai/mistral"))
	p := a.Pickers.(*fakePickers) // confirm is false
	_, _, err := Dispatch(context.Background(), a, "/model ai/qwen3:4b")
	require(t, err == nil && a.Sess.Model == "ai/qwen3:4b", err)
	require(t, len(p.asked) == 1 && f.unloads == 0 && !strings.Contains(out.String(), "unloaded"), p.asked, f.unloads, out.String())
}

// Once enough is unloaded to fit, the remaining models are not asked about.
func TestLoadedModelsAskUntilItFits(t *testing.T) {
	a, f, _ := crowdedApp(t, psJSON(time.Now(), "ai/mistral", "ai/smollm2")) // 5.6 + 1.1 GB loaded
	p := a.Pickers.(*fakePickers)
	p.confirm = true
	Dispatch(context.Background(), a, "/model ai/qwen3:4b")
	require(t, len(p.asked) == 1 && len(f.unloaded) == 1 && f.unloaded[0] == "ai/mistral", p.asked, f.unloaded)
}

func TestSeveralLoadedModelsOneShotMessage(t *testing.T) {
	a, _, _ := crowdedApp(t, psJSON(time.Now(), "ai/mistral", "ai/smollm2"))
	var errb bytes.Buffer
	a.Err = &errb
	Dispatch(context.Background(), a, "/model ai/qwen3:4b")
	want := "burrow: ai/mistral, ai/smollm2 are still loaded; with qwen3:4b that's about 10.5 GB, more than the ~6.0 GB this machine " +
		"has for models. Stop them with: docker model unload ai/mistral ai/smollm2\n"
	require(t, errb.String() == want, errb.String())
}

func TestLoadedModelsThatDontCrowdSaySomethingNever(t *testing.T) {
	for name, ps := range map[string]string{
		"the target itself":        psJSON(time.Now(), "ai/qwen3:4b"),
		"a model burrow can't see": psJSON(time.Now(), "ai/not-pulled"), // counts 0
		"a small one that fits":    psJSON(time.Now(), "ai/smollm2"),    // 3.8 + 1.1 < 6
		"nothing":                  `[]`,
	} {
		a, f, out := crowdedApp(t, ps)
		var errb bytes.Buffer
		a.Err = &errb
		Dispatch(context.Background(), a, "/model ai/qwen3:4b")
		require(t, errb.Len() == 0 && !strings.Contains(out.String(), "loaded") && f.unloads == 0, name, errb.String(), out.String())
	}
}

func TestLoadedErrorSkipsTheCheck(t *testing.T) {
	f := &fakeRunner{} // no /engines/ps: 404
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, nil)
	withHW(a, 6*gib)
	_, _, err := Dispatch(context.Background(), a, "/model ai/qwen3:4b")
	require(t, err == nil && a.Sess.Model == "ai/qwen3:4b" && !strings.Contains(out.String(), "loaded"), err, out.String())
	require(t, len(a.Pickers.(*fakePickers).asked) == 0, a.Pickers.(*fakePickers).asked)
}

func TestTooBigTargetDoesNotAskAboutLoadedModels(t *testing.T) {
	a, f, out := crowdedApp(t, psJSON(time.Now(), "ai/smollm2"))
	withHW(a, 4*gib)
	Dispatch(context.Background(), a, "/model ai/mistral") // too big on its own
	require(t, strings.Contains(out.String(), "needs about") && len(a.Pickers.(*fakePickers).asked) == 0 && f.unloads == 0, out.String())
}
