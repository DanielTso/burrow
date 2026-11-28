package chat

import (
	"context"
	"errors"
	"strings"

	"burrow/internal/dmr"
	"burrow/internal/store"
)

// Chatter is the part of the DMR client a session needs (fakeable in tests).
type Chatter interface {
	Stream(ctx context.Context, req dmr.ChatRequest, onDelta func(dmr.Delta)) (dmr.Usage, error)
}

const BaseSystem = "You are Burrow, a helpful assistant running locally in the user's Linux terminal. " +
	"Answer clearly and concisely. Use Markdown; put commands and code in fenced code blocks."

// Session is one conversation.
type Session struct {
	ID         string
	Model      string
	Caps       Caps
	Effort     Effort
	System     string // extra instructions from /system
	MemoryText string // contents of USER.md ("" when memory is off)
	History    []dmr.Message
	Incognito  bool
	UserTurns  int

	store *store.Store
	cl    Chatter
}

// Reply is the result of one Send.
type Reply struct {
	Content, Reasoning string
	Usage              dmr.Usage
	Interrupted        bool
	Trimmed            int // old messages not sent to fit the context window
}

// NewSession starts a conversation. Incognito sessions are never written to the store.
func NewSession(st *store.Store, cl Chatter, model string, caps Caps, eff Effort, memoryText string, incognito bool) (*Session, error) {
	s := &Session{Model: model, Caps: caps, Effort: eff, MemoryText: memoryText, Incognito: incognito, store: st, cl: cl}
	if !incognito && st != nil {
		id, err := st.NewSession(model)
		if err != nil {
			return nil, err
		}
		s.ID = id
	}
	return s, nil
}

// Resume reopens a stored session with its history.
func Resume(st *store.Store, cl Chatter, id string, caps Caps, eff Effort, memoryText string) (*Session, error) {
	sess, err := st.Session(id)
	if err != nil {
		return nil, err
	}
	ms, err := st.Messages(id)
	if err != nil {
		return nil, err
	}
	s := &Session{ID: id, Model: sess.Model, Caps: caps, Effort: eff, MemoryText: memoryText, store: st, cl: cl}
	for _, m := range ms {
		s.History = append(s.History, dmr.Message{Role: m.Role, Content: m.Content})
		if m.Role == "user" {
			s.UserTurns++
		}
	}
	return s, nil
}

func (s *Session) SwitchModel(model string, caps Caps) { s.Model, s.Caps = model, caps }

// BuildSystem assembles the system prompt.
func BuildSystem(base, memoryText, extra string) string {
	var b strings.Builder
	b.WriteString(base)
	if m := strings.TrimSpace(memoryText); m != "" {
		b.WriteString("\n\nWhat you know about the user (use it when relevant; don't recite it):\n")
		b.WriteString(m)
	}
	if e := strings.TrimSpace(extra); e != "" {
		b.WriteString("\n\nExtra instructions for this chat:\n")
		b.WriteString(e)
	}
	return b.String()
}

// EstimateTokens is the v1 token estimate: characters / 4.
func EstimateTokens(s string) int { return len(s) / 4 }

// Trim drops the oldest messages (two at a time, a user turn and its reply)
// until the estimate fits in 85% of window. The newest message is always kept.
func Trim(system string, hist []dmr.Message, window int) ([]dmr.Message, int) {
	limit := window * 85 / 100
	total := len(system)
	for _, m := range hist {
		total += len(m.Content)
	}
	start := 0
	for total/4 > limit && len(hist)-start > 1 {
		n := 2
		if len(hist)-start-n < 1 {
			n = len(hist) - start - 1
		}
		for i := 0; i < n; i++ {
			total -= len(hist[start+i].Content)
		}
		start += n
	}
	return hist[start:], start
}

// Send adds the user's message, streams the reply, and saves both.
// If the request fails before anything is generated, neither is kept.
// A cancelled reply (Ctrl-C) is kept and saved as interrupted, with a nil error.
// A connection that drops mid-reply is kept and saved too, and its error returned.
func (s *Session) Send(ctx context.Context, user string, onDelta func(dmr.Delta)) (Reply, error) {
	s.History = append(s.History, dmr.Message{Role: "user", Content: user})

	system := BuildSystem(BaseSystem, s.MemoryText, s.System)
	kept, dropped := Trim(system, s.History, s.Caps.Context)
	req := dmr.ChatRequest{Model: s.Model, Messages: append([]dmr.Message{{Role: "system", Content: system}}, kept...)}
	ApplyEffort(&req, s.Effort, s.Caps)

	var content, reasoning strings.Builder
	usage, err := s.cl.Stream(ctx, req, func(d dmr.Delta) {
		content.WriteString(d.Content)
		reasoning.WriteString(d.Reasoning)
		onDelta(d)
	})
	r := Reply{Content: content.String(), Reasoning: reasoning.String(), Usage: usage, Trimmed: dropped}
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled), errors.Is(err, dmr.ErrStreamInterrupted):
		r.Interrupted = true
		if errors.Is(err, context.Canceled) {
			err = nil
		}
	default:
		// Nothing was generated: forget the user message so a retry doesn't
		// send two user turns in a row (strict chat templates reject that).
		s.History = s.History[:len(s.History)-1]
		return r, err
	}
	s.UserTurns++
	s.save(store.StoredMessage{Role: "user", Content: user, Model: s.Model, Effort: string(s.Effort)})
	s.History = append(s.History, dmr.Message{Role: "assistant", Content: r.Content})
	s.save(store.StoredMessage{Role: "assistant", Content: r.Content, Reasoning: r.Reasoning, Model: s.Model,
		Effort: string(s.Effort), TokensIn: usage.PromptTokens, TokensOut: usage.CompletionTokens, Interrupted: r.Interrupted})
	return r, err
}

func (s *Session) save(m store.StoredMessage) {
	if s.Incognito || s.store == nil || s.ID == "" {
		return
	}
	_ = s.store.AddMessage(s.ID, m) // a failed save must not break the chat
}
