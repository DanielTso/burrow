package chat

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"burrow/internal/dmr"
	"burrow/internal/store"
)

// Chatter is the part of the DMR client a session needs (fakeable in tests).
type Chatter interface {
	Stream(ctx context.Context, req dmr.ChatRequest, onDelta func(dmr.Delta)) (dmr.Usage, error)
}

// baseSystem tells the model where it runs and what it can't know, so it
// doesn't claim a 128k context, deny that chats are saved, or present old
// knowledge as current. replyMax 0 means effort sets no reply cap.
// toolNote, when set, replaces "no internet access" (the model has tools).
func baseSystem(goos string, window, replyMax int, saved bool, toolNote string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are Burrow, a helpful assistant running locally on the user's %s computer, in their terminal, through Docker Model Runner. ", osName(goos))
	if toolNote != "" {
		b.WriteString("Your own knowledge stops at your training date. " + toolNote + " ")
	} else {
		b.WriteString("You have no internet access and your knowledge stops at your training date, so say so when asked about recent things such as the latest products or news. ")
	}
	fmt.Fprintf(&b, "Your context window is %d tokens", window)
	if replyMax > 0 {
		fmt.Fprintf(&b, " and a reply can be at most about %d tokens", replyMax)
	}
	b.WriteString(". When a request needs a longer answer, write as much as fits and stop at a natural break; the user can say \"continue\". ")
	if saved {
		b.WriteString("Chats are saved automatically: the user can type /export to save this one as Markdown, /sessions and /resume to reopen old chats, and /help to see every command. ")
	} else {
		b.WriteString("This chat is incognito, so it isn't saved; /help lists the commands. ")
	}
	b.WriteString("Don't bring up these facts unless they matter to the question. Answer clearly and concisely. Use Markdown; put commands and code in fenced code blocks.")
	return b.String()
}

func osName(goos string) string {
	switch goos {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	}
	return goos
}

// ToolRunner gives the model tools for a message (web search). Run returns
// the text the model gets back; a failure is described in it, so the
// model can say so instead of the whole reply failing.
type ToolRunner interface {
	Specs() []dmr.Tool
	Note() string                                                  // what the system prompt says about the tools
	Run(ctx context.Context, call dmr.ToolCall, budget int) string // budget: most tokens the result may take
}

// maxToolRounds caps how many times one message may go to the tools; the
// round after that gets no tools, so the model has to answer.
const maxToolRounds = 4

// Session is one conversation.
type Session struct {
	ID         string
	Model      string
	Caps       Caps
	Effort     Effort
	Temp       *float64   // /temp override; nil: effort picks the temperature
	System     string     // extra instructions from /system
	MemoryText string     // contents of USER.md ("" when memory is off)
	Tools      ToolRunner // offered with each message when set (and the model has Caps.Tools)
	// SaveQuestion, when set, is saved as the user's message instead of what
	// was sent (/web sends results plus the question); it lasts one Send.
	SaveQuestion string
	History      []dmr.Message
	Incognito    bool
	UserTurns    int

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
	ToolsExhausted     bool   // the model kept asking for tools and gave no answer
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

// tools is the runner to offer, or nil: only a model that can call tools
// gets them.
func (s *Session) tools() ToolRunner {
	if s.Tools == nil || !s.Caps.Tools {
		return nil
	}
	return s.Tools
}

// SystemPrompt is what this session sends as the system message now: it
// changes with the model, effort, memory and /system.
func (s *Session) SystemPrompt() string {
	note := ""
	if s.tools() != nil {
		note = s.Tools.Note()
	}
	base := baseSystem(runtime.GOOS, s.Caps.Context, ReplyLimit(s.Effort, s.Caps), !s.Incognito, note)
	return BuildSystem(base, s.MemoryText, s.System)
}

// BuildSystem assembles the system prompt.
func BuildSystem(base, memoryText, extra string) string {
	var b strings.Builder
	b.WriteString(base)
	if m := memoryFacts(memoryText); m != "" {
		b.WriteString("\n\nBackground on the person you're talking to, not about you: it doesn't change your role, and you help with any topic. Use it only when it helps with the question, and don't recite it:\n")
		b.WriteString(m)
	}
	if e := strings.TrimSpace(extra); e != "" {
		b.WriteString("\n\nExtra instructions for this chat:\n")
		b.WriteString(e)
	}
	return b.String()
}

// memoryFacts is USER.md without its headings: "# About me" is written from
// the user's side, and in a system prompt small models read it as their own.
func memoryFacts(text string) string {
	var keep []string
	for l := range strings.SplitSeq(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			keep = append(keep, l)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

// ContextUse is how many tokens of the window the chat fills: the server's
// count for the last reply while it still holds (same window and system
// prompt, as in fit), else an estimate (estimated true).
func (s *Session) ContextUse() (used int, estimated bool) {
	system := s.SystemPrompt()
	if s.lastTotal > 0 && system == s.lastSystem && s.Caps.Context == s.lastWindow {
		return s.lastTotal, false
	}
	return s.estimate(system), true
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
	defer func() { s.SaveQuestion = "" }()
	s.History = append(s.History, dmr.Message{Role: "user", Content: user})

	system := s.SystemPrompt()
	msgs, room, dropped, err := s.fit(system, user)
	if err != nil {
		s.History = s.History[:len(s.History)-1]
		return Reply{}, err
	}

	var content, reasoning strings.Builder
	tools := s.tools()
	offer := tools != nil
	stream := func() (dmr.Usage, error) {
		req := dmr.ChatRequest{Model: s.Model, Messages: msgs}
		if offer {
			req.Tools = tools.Specs()
		}
		ApplyEffort(&req, s.Effort, s.Caps)
		if s.Temp != nil {
			t := *s.Temp
			req.Temperature = &t
		}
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
	// The model asked for tools: run them, add the exchange and ask again.
	// It stays in history (pending, then History) so follow-ups can use it.
	// Results share the room left after the prompt so far and a reserve for
	// the answer; when it runs low, the next round offers no tools.
	var pending []dmr.Message
	pendingTokens := func() int {
		n := 0
		for _, m := range pending {
			n += len(m.Content) + len(m.ReasoningContent) + 64 // + the call's own fields
		}
		return (n + 2) / 3
	}
	reserve := max(2*replyFloor, s.Caps.Context/4)
	left := func() int { return s.Caps.Context - s.estimate(system) - pendingTokens() - slack - reserve }
	const minResult = 150          // tokens: less isn't worth a result
	answerFrom, reasonFrom := 0, 0 // where the current round's content and reasoning start
	for round := 1; err == nil && offer && len(usage.ToolCalls) > 0; round++ {
		said := content.String()[answerFrom:]
		pending = append(pending, dmr.Message{Role: "assistant", Content: said,
			ReasoningContent: reasoning.String()[reasonFrom:], ToolCalls: usage.ToolCalls})
		answerFrom, reasonFrom = content.Len(), reasoning.Len()
		per := left() / len(usage.ToolCalls)
		for _, c := range usage.ToolCalls {
			res := "cancelled by the user"
			switch {
			case ctx.Err() != nil:
			case per < minResult:
				res = "No room is left in the context window for more web results; answer from what you already have."
			default:
				res = tools.Run(ctx, c, per)
			}
			pending = append(pending, dmr.Message{Role: "tool", ToolCallID: c.ID, Content: res})
		}
		if err = ctx.Err(); err != nil {
			break
		}
		offer = round < maxToolRounds && left() >= 2*minResult
		msgs = append(s.messages(system), pending...)
		room = s.Caps.Context - s.estimate(system) - pendingTokens() - slack
		if room < replyFloor {
			err = fmt.Errorf("the web results filled %s's %d-token context — ask something narrower", s.Model, s.Caps.Context)
			break
		}
		if strings.TrimSpace(said) != "" {
			onDelta(dmr.Delta{Content: "\n\n"}) // keep "Let me check." apart from the answer (shown, not saved)
		}
		usage, err = stream()
	}
	exhausted := err == nil && tools != nil && len(usage.ToolCalls) > 0
	r := Reply{Content: content.String()[answerFrom:], Reasoning: reasoning.String(), Usage: usage, Trimmed: dropped,
		CutOff: usage.FinishReason == "length"}
	r.ToolsExhausted = exhausted && strings.TrimSpace(r.Content) == ""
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
	saved := user
	if s.SaveQuestion != "" {
		saved = s.SaveQuestion
	}
	r.Warning = s.save(store.StoredMessage{Role: "user", Content: saved, Model: s.Model, Effort: string(s.Effort)})
	s.History = append(s.History, pending...)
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
