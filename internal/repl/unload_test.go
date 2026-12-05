package repl

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"burrow/internal/chat"
	"burrow/internal/dmr"
)

// setPS changes what the fake runner says is loaded.
func setPS(f *fakeRunner, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.get == nil {
		f.get = map[string]string{}
	}
	f.get["/engines/ps"] = body
}

// usedApp starts on ai/smollm2 and has it answer once, as a real turn does.
func usedApp(t *testing.T) (*App, *fakeRunner, *bytes.Buffer) {
	t.Helper()
	f := &fakeRunner{}
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, nil)
	_, err := a.Sess.Send(context.Background(), "hello", func(dmr.Delta) {})
	require(t, err == nil, err)
	out.Reset()
	return a, f, out
}

func TestSwitchUnloadsBurrowsOwnIdleModel(t *testing.T) {
	a, f, out := usedApp(t)
	setPS(f, psJSON(time.Now().Add(-time.Minute), "ai/smollm2")) // idle since before burrow's turn ended
	_, _, err := Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, err == nil && a.Sess.Model == "ai/mistral:latest", err, a.Sess.Model)
	require(t, len(f.unloaded) == 1 && f.unloaded[0] == "ai/smollm2", f.unloaded)
	require(t, strings.Contains(out.String(), "unloaded smollm2 to free memory"), out.String())
}

// Model Runner's stamp can land a moment after burrow's own clock reading.
func TestSwitchUnloadsWithinTheGraceWindow(t *testing.T) {
	a, f, _ := usedApp(t)
	setPS(f, psJSON(time.Now().Add(time.Second), "ai/smollm2"))
	Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, len(f.unloaded) == 1, f.unloaded)
}

// A later use means another app is on the model: leave it, say nothing.
func TestSwitchKeepsAModelAnotherAppUsedLater(t *testing.T) {
	a, f, out := usedApp(t)
	setPS(f, psJSON(time.Now().Add(time.Minute), "ai/smollm2"))
	_, _, err := Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, err == nil && a.Sess.Model == "ai/mistral:latest", err)
	require(t, f.unloads == 0 && !strings.Contains(out.String(), "unload") && !strings.Contains(out.String(), "couldn't"), f.unloads, out.String())
}

func TestSwitchKeepsAModelWithNoTimestamp(t *testing.T) {
	a, f, _ := usedApp(t)
	setPS(f, `[{"backend_name":"llama.cpp","model_name":"ai/smollm2","mode":"completion"}]`)
	Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, f.unloads == 0, "can't tell who used it last, so it stays")
}

// A model burrow never used in this process isn't burrow's to unload.
func TestSwitchLeavesAModelBurrowNeverUsed(t *testing.T) {
	f := &fakeRunner{get: map[string]string{"/engines/ps": psJSON(time.Now().Add(-time.Hour), "ai/smollm2")}}
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, nil) // started, never answered
	Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, f.unloads == 0 && !strings.Contains(out.String(), "unloaded"), f.unloads, out.String())
}

func TestSwitchWhenTheModelIsNoLongerLoaded(t *testing.T) {
	a, f, out := usedApp(t)
	setPS(f, `[]`)
	_, _, err := Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, err == nil && f.unloads == 0 && !strings.Contains(out.String(), "unload"), err, out.String())
}

func TestSwitchToTheSameModelUnloadsNothing(t *testing.T) {
	a, f, _ := usedApp(t)
	setPS(f, psJSON(time.Now().Add(-time.Minute), "ai/smollm2"))
	Dispatch(context.Background(), a, "/model ai/smollm2")
	require(t, f.unloads == 0, f.unloaded)
}

func TestUnloadFailureWarnsAndStillSwitches(t *testing.T) {
	a, f, out := usedApp(t)
	setPS(f, psJSON(time.Now().Add(-time.Minute), "ai/smollm2"))
	f.mu.Lock()
	f.unloadErr = true
	f.mu.Unlock()
	_, _, err := Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, err == nil && a.Sess.Model == "ai/mistral:latest", err, a.Sess.Model)
	require(t, strings.Contains(out.String(), "couldn't unload smollm2") && !strings.Contains(out.String(), "unloaded smollm2"), out.String())
}

func TestLoadedErrorWarnsAndStillSwitches(t *testing.T) {
	a, f, out := usedApp(t) // the fake has no /engines/ps: 404
	_, _, err := Dispatch(context.Background(), a, "/model ai/mistral")
	require(t, err == nil && a.Sess.Model == "ai/mistral:latest" && f.unloads == 0, err, a.Sess.Model)
	require(t, strings.Contains(out.String(), "couldn't check whether smollm2 is still loaded"), out.String())
}

func TestResumeUnloadsThePreviousOwnModel(t *testing.T) {
	f := &fakeRunner{get: map[string]string{"/engines/ps": psJSON(time.Now().Add(-time.Hour), "ai/mistral")}}
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, nil)
	ctx := context.Background()
	a.Sess.Send(ctx, "first", func(dmr.Delta) {})
	id := a.Sess.ID // a chat on smollm2
	Dispatch(ctx, a, "/new")
	Dispatch(ctx, a, "/model ai/mistral")
	a.Sess.Send(ctx, "second", func(dmr.Delta) {}) // burrow now uses mistral
	require(t, f.unloads == 0, f.unloaded)
	_, _, err := Dispatch(ctx, a, "/resume "+id)
	require(t, err == nil && a.Sess.Model == "ai/smollm2", err, a.Sess.Model)
	require(t, len(f.unloaded) == 1 && f.unloaded[0] == "ai/mistral", f.unloaded)
}

func TestResumeOnTheSameModelUnloadsNothing(t *testing.T) {
	f := &fakeRunner{get: map[string]string{"/engines/ps": psJSON(time.Now().Add(-time.Hour), "ai/smollm2")}}
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, nil)
	a.Sess.Send(context.Background(), "first", func(dmr.Delta) {})
	_, _, err := Dispatch(context.Background(), a, "/resume "+a.Sess.ID)
	require(t, err == nil && f.unloads == 0, err, f.unloaded)
}

// Every request burrow finishes marks its model used, whoever made it, and
// however the model is spelled.
func TestTrackedChatterMarksTheModelUsed(t *testing.T) {
	a, _, _ := usedApp(t)
	key := chat.NormalizeRef("ai/qwen3:4b")
	require(t, a.usedAt[key].IsZero(), "not used yet")
	before := time.Now()
	_, err := a.chatter().Stream(context.Background(), dmr.ChatRequest{Model: "qwen3:4b"}, func(dmr.Delta) {})
	require(t, err == nil && !a.usedAt[key].Before(before), err, a.usedAt)

	a.usedAt = nil
	a.Chat = &fakeChat{err: errors.New("boom")} // a failed request may still have loaded the model
	_, err = a.chatter().Stream(context.Background(), dmr.ChatRequest{Model: "ai/qwen3:4b"}, func(dmr.Delta) {})
	require(t, err != nil && !a.usedAt[key].IsZero(), err, a.usedAt)
}

func TestTurnsMarkTheSessionsModel(t *testing.T) {
	a, _, _ := usedApp(t) // usedApp sent through Sess, which talks via the tracked chatter
	require(t, !a.usedAt[chat.NormalizeRef("ai/smollm2")].IsZero(), a.usedAt)
}
