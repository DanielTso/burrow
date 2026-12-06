package chat

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"burrow/internal/dmr"
	"burrow/internal/store"
)

type step struct {
	usage   dmr.Usage
	err     error
	content string
}

// scriptChat answers each request with the next step (the last one repeats).
type scriptChat struct {
	steps []step
	got   []dmr.ChatRequest
}

func (f *scriptChat) Stream(ctx context.Context, r dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	f.got = append(f.got, r)
	st := f.steps[min(len(f.got)-1, len(f.steps)-1)]
	if st.content != "" {
		on(dmr.Delta{Content: st.content})
	}
	return st.usage, st.err
}

func reqTokens(r dmr.ChatRequest) int {
	n := 0
	for _, m := range r.Messages {
		n += len(m.Content)
	}
	return EstimateTokens(strings.Repeat("x", n))
}

func send(t *testing.T, s *Session, text string) Reply {
	t.Helper()
	r, err := s.Send(context.Background(), text, func(dmr.Delta) {})
	require(t, err == nil, err)
	return r
}

func TestFitUsesServerCount(t *testing.T) {
	fc := &scriptChat{steps: []step{{content: "ok", usage: dmr.Usage{PromptTokens: 5000, CompletionTokens: 200}}}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, High, "", true)
	send(t, s, "hi")
	send(t, s, strings.Repeat("y", 300))
	r := fc.got[1]
	require(t, len(r.Messages) == 4, len(r.Messages))
	require(t, r.MaxTokens == 2828, r.MaxTokens)
}

func TestFitTrimsInOneBigStep(t *testing.T) {
	fc := &scriptChat{steps: []step{
		{content: "ok", usage: dmr.Usage{PromptTokens: 6400, CompletionTokens: 100}},
		{content: "ok", usage: dmr.Usage{PromptTokens: 3000, CompletionTokens: 100}},
	}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	s.History = msgs(20, 850) // with the system prompt, just under 75% of the window
	r1 := send(t, s, "one")
	require(t, r1.Trimmed == 0 && len(fc.got[0].Messages) == 22, r1.Trimmed, len(fc.got[0].Messages))
	r2 := send(t, s, "two")
	require(t, r2.Trimmed > 0, r2.Trimmed)
	require(t, reqTokens(fc.got[1]) <= 8192*40/100, reqTokens(fc.got[1]))
	require(t, fc.got[1].Messages[1].Role == "user", fc.got[1].Messages[1]) // TestFitDropsWholeTurns, below, too
	r3 := send(t, s, "three")
	require(t, r3.Trimmed == 0 && reflect.DeepEqual(fc.got[2].Messages[1], fc.got[1].Messages[1]), r3.Trimmed)
}

func TestFitDropsWholeTurns(t *testing.T) {
	fc := &scriptChat{steps: []step{{content: "ok"}}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	s.History = msgs(40, 1000) // ~13k tokens
	r := send(t, s, "now")
	require(t, r.Trimmed > 0 && r.Trimmed%2 == 0, r.Trimmed)
	m := fc.got[0].Messages
	require(t, m[1].Role == "user" && m[len(m)-1].Content == "now", m[1].Role)
}

func TestFitRecomputesAfterSystemChange(t *testing.T) {
	fc := &scriptChat{steps: []step{{content: "ok", usage: dmr.Usage{PromptTokens: 50, CompletionTokens: 10}}}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	s.History = msgs(10, 300)
	send(t, s, "a")
	s.System = strings.Repeat("z", 18000)
	r := send(t, s, "b")
	require(t, r.Trimmed > 0, "a /system change must not reuse the old server count")
}

func TestFitResumedSessionTrims(t *testing.T) {
	st := newStore(t)
	id, err := st.NewSession("m")
	require(t, err == nil, err)
	for i, m := range msgs(36, 1000) { // ~12k tokens
		require(t, st.AddMessage(id, store.StoredMessage{Role: m.Role, Content: fmt.Sprint(i) + m.Content, Model: "m"}) == nil)
	}
	fc := &scriptChat{steps: []step{{content: "ok"}}}
	s, err := Resume(st, fc, id, Caps{Context: 8192}, Med, "")
	require(t, err == nil, err)
	send(t, s, "again")
	require(t, reqTokens(fc.got[0]) <= 8192*40/100, reqTokens(fc.got[0]))
}

func TestFitAfterSwitchToSmallerWindow(t *testing.T) {
	fc := &scriptChat{steps: []step{{content: "ok", usage: dmr.Usage{PromptTokens: 20000, CompletionTokens: 100}}}}
	s, _ := NewSession(nil, fc, "big", Caps{Context: 32768}, Med, "", true)
	s.History = msgs(40, 1500) // ~20k tokens
	r := send(t, s, "one")
	require(t, r.Trimmed == 0, r.Trimmed)
	s.SwitchModel("small", Caps{Context: 8192})
	r = send(t, s, "two")
	require(t, r.Trimmed > 0 && reqTokens(fc.got[1]) <= 8192*40/100, r.Trimmed, reqTokens(fc.got[1]))
}

func TestContextExceededRetriesOnce(t *testing.T) {
	fc := &scriptChat{steps: []step{
		{err: fmt.Errorf("model runner: too long: %w", dmr.ErrContextExceeded)},
		{content: "ok"},
	}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	s.History = msgs(6, 100)
	r, err := s.Send(context.Background(), "q", func(dmr.Delta) {})
	require(t, err == nil && r.Content == "ok", r, err)
	require(t, len(fc.got) == 2 && len(fc.got[1].Messages) < len(fc.got[0].Messages), len(fc.got))
}

func TestContextExceededTwiceReturnsError(t *testing.T) {
	fc := &scriptChat{steps: []step{{err: fmt.Errorf("x: %w", dmr.ErrContextExceeded)}}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	s.History = msgs(6, 100)
	_, err := s.Send(context.Background(), "q", func(dmr.Delta) {})
	require(t, err != nil && len(fc.got) == 2 && len(s.History) == 6, err, len(fc.got))
}

func TestCutOffFlag(t *testing.T) {
	fc := &scriptChat{steps: []step{{content: "ok", usage: dmr.Usage{FinishReason: "length"}}}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	require(t, send(t, s, "q").CutOff)
}

func TestNoSessionRowUntilFirstMessage(t *testing.T) {
	st := newStore(t)
	s, err := NewSession(st, &scriptChat{steps: []step{{content: "ok"}}}, "m", Caps{Context: 8192}, Med, "", false)
	require(t, err == nil, err)
	ss, _ := st.Sessions(10)
	require(t, len(ss) == 0 && s.ID == "", ss)
	send(t, s, "hello")
	ss, _ = st.Sessions(10)
	require(t, len(ss) == 1 && s.ID == ss[0].ID, ss, s.ID)
}

func TestSaveFailureWarnsOnce(t *testing.T) {
	st := newStore(t)
	s, _ := NewSession(st, &scriptChat{steps: []step{{content: "ok"}}}, "m", Caps{Context: 8192}, Med, "", false)
	st.Close()
	r1, r2 := send(t, s, "one"), send(t, s, "two")
	require(t, strings.Contains(r1.Warning, "couldn't save") && r2.Warning == "", r1.Warning, r2.Warning)
}

// Final review I1: a message too big for the window is refused before
// sending, and the earlier history is not lost.
func TestOversizedMessageRefusedKeepsHistory(t *testing.T) {
	fc := &scriptChat{steps: []step{{content: "ok"}}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	s.History = msgs(4, 100)
	_, err := s.Send(context.Background(), strings.Repeat("p", 30000), func(dmr.Delta) {})
	require(t, err != nil && strings.Contains(err.Error(), "tokens") && len(fc.got) == 0, err, len(fc.got))
	require(t, len(s.History) == 4, len(s.History))
	send(t, s, "q")
	require(t, len(fc.got[0].Messages) == 6, len(fc.got[0].Messages)) // system + 4 + q
}

// Final review: nothing left to drop means no identical resend.
func TestContextExceededNothingToDropNoResend(t *testing.T) {
	fc := &scriptChat{steps: []step{{err: fmt.Errorf("x: %w", dmr.ErrContextExceeded)}}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	_, err := s.Send(context.Background(), "q", func(dmr.Delta) {})
	require(t, err != nil && len(fc.got) == 1, err, len(fc.got))
}

func TestHugeSystemPromptNamedInError(t *testing.T) {
	s, _ := NewSession(nil, &scriptChat{steps: []step{{content: "ok"}}}, "m", Caps{Context: 8192}, Med, "", true)
	s.System = strings.Repeat("z", 30000)
	_, err := s.Send(context.Background(), "q", func(dmr.Delta) {})
	require(t, err != nil && strings.Contains(err.Error(), "system prompt"), err)
}

// Before the first reply the use is an estimate of the system prompt; after
// it, the server's count.
func TestContextUse(t *testing.T) {
	fc := &scriptChat{steps: []step{{content: "ok", usage: dmr.Usage{PromptTokens: 100, CompletionTokens: 20}}}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	used, est := s.ContextUse()
	require(t, est && used > 0 && used == EstimateTokens(s.SystemPrompt()), used, est)
	send(t, s, "hi")
	used, est = s.ContextUse()
	require(t, !est && used == 120, used, est)
}

// The server's count stops counting once the window or the system prompt
// changes, as fit already treats it (Final review M5).
func TestContextUseFallsBackWhenStale(t *testing.T) {
	fc := &scriptChat{steps: []step{{content: "ok", usage: dmr.Usage{PromptTokens: 100, CompletionTokens: 20}}}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	send(t, s, "hi")
	s.SwitchModel("small", Caps{Context: 4096})
	_, est := s.ContextUse()
	require(t, est, "a new window: estimate")
	s.SwitchModel("m", Caps{Context: 8192})
	s.System = "be brief"
	_, est = s.ContextUse()
	require(t, est, "a new system prompt: estimate")
}
