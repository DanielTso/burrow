package chat

import (
	"context"
	"errors"
	"testing"

	"burrow/internal/config"
	"burrow/internal/dmr"
)

// Final review I5: a request that produced nothing must not leave an
// unanswered user message (two user turns in a row break strict templates).
func TestSendOtherErrorDropsUserMessage(t *testing.T) {
	st := newStore(t)
	fc := &fakeChat{err: errors.New("model runner: boom")}
	s, _ := NewSession(st, fc, "m", Caps{Context: 8192}, Med, "", false)
	_, err := s.Send(context.Background(), "hi", func(dmr.Delta) {})
	require(t, err != nil, err)
	ms, _ := st.Messages(s.ID)
	require(t, len(ms) == 0 && len(s.History) == 0 && s.UserTurns == 0, ms, s.History, s.UserTurns)
	fc.err, fc.deltas = nil, []dmr.Delta{{Content: "ok"}}
	s.Send(context.Background(), "hi", func(dmr.Delta) {})
	last := fc.got[len(fc.got)-1].Messages
	require(t, len(last) == 2 && last[1].Role == "user", last)
}

// Final review I1: model refs are matched without regard to case.
func TestCapsOverrideCaseInsensitive(t *testing.T) {
	ov := map[string]config.ModelOverride{"ai/Qwen3:4B": {Thinking: bp(false), Context: 4096}}
	c := CapsFor(dmr.Model{ID: "ai/qwen3:4b"}, ov, 8192)
	require(t, !c.Thinking && c.Context == 4096, c)
}
