package chat

import (
	"context"
	"errors"
	"fmt"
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

	warned bool // a save failure was already reported

	store *store.Store
	cl    Chatter

	// The prompt is History[start:]. start only moves forward, in one big
	// step when the chat gets full, so the prefix llama.cpp has cached stays
	// the same from one request to the next.
	start      int
	lastTotal  int // server's prompt+completion tokens for the last reply
	lastSystem string
	lastWindow int
}

// Reply is the result of one Send.
type Reply struct {
	Content, Reasoning string
	Usage              dmr.Usage
	Interrupted        bool
	CutOff             bool   // the reply hit the length limit
	Warning            string // set once per chat when saving failed
	Trimmed            int    // old messages dropped by this send to fit the context window
}

// NewSession starts a conversation. Its store row is created by the first
// saved message, so a chat that never starts leaves nothing behind.
// Incognito sessions are never written to the store.
func NewSession(st *store.Store, cl Chatter, model string, caps Caps, eff Effort, memoryText string, incognito bool) (*Session, error) {
	return &Session{Model: model, Caps: caps, Effort: eff, MemoryText: memoryText, Incognito: incognito, store: st, cl: cl}, nil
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

// EstimateTokens is a deliberately high token estimate: characters / 3.
func EstimateTokens(s string) int { return (len(s) + 2) / 3 }

const replyFloor, slack = 256, 64

func (s *Session) estimate(system string) int {
	n := len(system)
	for _, m := range s.History[s.start:] {
		n += len(m.Content)
	}
	return (n + 2) / 3
}

// fit picks the messages to send and the room left for the reply. The input
// size comes from the server's count for the last reply when that is still
// valid, else from the estimate. Past 75% of the window (or with too little
// room for a reply) it drops whole old turns down to 40% in one step.
// A message that leaves no room for a reply even alone is refused, and the
// history is left as it was.
func (s *Session) fit(system, user string) (msgs []dmr.Message, maxTokens, dropped int, err error) {
	w := s.Caps.Context
	input := s.estimate(system)
	if s.lastTotal > 0 && system == s.lastSystem && w == s.lastWindow {
		input = s.lastTotal + EstimateTokens(user)
	}
	if input > w*75/100 || w-input-slack < replyFloor {
		before, total := s.start, s.lastTotal
		dropped = s.trim(system, false)
		input = s.estimate(system)
		if w-input-slack < replyFloor {
			s.start, s.lastTotal = before, total
			if sys := EstimateTokens(system); w-sys-slack < replyFloor {
				return nil, 0, 0, fmt.Errorf("the system prompt (memory and /system) is ~%d tokens; %s's context is %d — shorten /system or USER.md", sys, s.Model, w)
			}
			return nil, 0, 0, fmt.Errorf("that message is ~%d tokens; %s's context is %d — shorten it or split it",
				EstimateTokens(user), s.Model, w)
		}
	}
	return s.messages(system), w - input - slack, dropped, nil
}

func (s *Session) messages(system string) []dmr.Message {
	return append([]dmr.Message{{Role: "system", Content: system}}, s.History[s.start:]...)
}

// trim advances start by whole turns (to the next user message) until the
// estimate is at most 40% of the window, never past the newest message.
// atLeastOne drops a turn even when the estimate already fits.
func (s *Session) trim(system string, atLeastOne bool) int {
	before := s.start
	for atLeastOne || s.estimate(system) > s.Caps.Context*40/100 {
		next := -1
		for i := s.start + 1; i < len(s.History); i++ {
			if s.History[i].Role == "user" {
				next = i
				break
			}
		}
		if next < 0 {
			break
		}
		s.start, atLeastOne = next, false
	}
	s.lastTotal = 0
	return s.start - before
}

// Send adds the user's message, streams the reply, and saves both.
// If the request fails before anything is generated, neither is kept.
// A cancelled reply (Ctrl-C) is kept and saved as interrupted, with a nil error.
// A connection that drops mid-reply is kept and saved too, and its error returned.
func (s *Session) Send(ctx context.Context, user string, onDelta func(dmr.Delta)) (Reply, error) {
	s.History = append(s.History, dmr.Message{Role: "user", Content: user})

	system := BuildSystem(BaseSystem, s.MemoryText, s.System)
	msgs, room, dropped, err := s.fit(system, user)
	if err != nil {
		s.History = s.History[:len(s.History)-1]
		return Reply{}, err
	}

	var content, reasoning strings.Builder
	stream := func() (dmr.Usage, error) {
		req := dmr.ChatRequest{Model: s.Model, Messages: msgs}
		ApplyEffort(&req, s.Effort, s.Caps)
		if req.MaxTokens == 0 || room < req.MaxTokens {
			req.MaxTokens = room
		}
		return s.cl.Stream(ctx, req, func(d dmr.Delta) {
			content.WriteString(d.Content)
			reasoning.WriteString(d.Reasoning)
			onDelta(d)
		})
	}
	usage, err := stream()
	if errors.Is(err, dmr.ErrContextExceeded) && content.Len() == 0 && reasoning.Len() == 0 {
		// Our estimate was off: drop more and try once more (if there is more to drop).
		if n := s.trim(system, true); n > 0 {
			dropped += n
			msgs, room = s.messages(system), max(s.Caps.Context-s.estimate(system)-slack, 1)
			usage, err = stream()
		}
	}
	r := Reply{Content: content.String(), Reasoning: reasoning.String(), Usage: usage, Trimmed: dropped,
		CutOff: usage.FinishReason == "length"}
	if err == nil && usage.PromptTokens > 0 {
		s.lastTotal, s.lastSystem, s.lastWindow = usage.PromptTokens+usage.CompletionTokens, system, s.Caps.Context
	} else {
		s.lastTotal = 0
	}
	generated := content.Len() > 0 || reasoning.Len() > 0
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled), errors.Is(err, dmr.ErrStreamInterrupted), generated:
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
	r.Warning = s.save(store.StoredMessage{Role: "user", Content: user, Model: s.Model, Effort: string(s.Effort)})
	s.History = append(s.History, dmr.Message{Role: "assistant", Content: r.Content})
	if w := s.save(store.StoredMessage{Role: "assistant", Content: r.Content, Reasoning: r.Reasoning, Model: s.Model,
		Effort: string(s.Effort), TokensIn: usage.PromptTokens, TokensOut: usage.CompletionTokens, Interrupted: r.Interrupted}); w != "" {
		r.Warning = w
	}
	return r, err
}

// save stores m. A failure never breaks the chat; the first one in a chat
// comes back as a warning for the caller to show.
func (s *Session) save(m store.StoredMessage) string {
	if s.Incognito || s.store == nil {
		return ""
	}
	err := error(nil)
	if s.ID == "" {
		s.ID, err = s.store.NewSession(s.Model)
	}
	if err == nil {
		err = s.store.AddMessage(s.ID, m)
	}
	if err != nil && !s.warned {
		s.warned = true
		return "couldn't save this chat: " + err.Error()
	}
	return ""
}
