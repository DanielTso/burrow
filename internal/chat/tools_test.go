package chat

import (
	"context"
	"strings"
	"testing"

	"burrow/internal/dmr"
)

// toolScript answers each Stream call with the next toolStep: some deltas and
// maybe tool calls.
type toolScript struct {
	steps []toolStep
	got   []dmr.ChatRequest
}

type toolStep struct {
	deltas []dmr.Delta
	calls  []dmr.ToolCall
}

func (f *toolScript) Stream(_ context.Context, r dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	f.got = append(f.got, r)
	st := f.steps[min(len(f.got)-1, len(f.steps)-1)]
	if len(r.Tools) == 0 && len(f.got) > 1 { // no tools offered: a real model answers
		st = f.steps[len(f.steps)-1]
	}
	for _, d := range st.deltas {
		on(d)
	}
	u := dmr.Usage{PromptTokens: 50, CompletionTokens: 5, FinishReason: "stop", ToolCalls: st.calls}
	if len(st.calls) > 0 {
		u.FinishReason = "tool_calls"
	}
	return u, nil
}

type fakeTools struct {
	ran     []string
	budgets []int
	result  string // what each call returns; "" means a short default
	onRun   func()
}

func (f *fakeTools) Specs() []dmr.Tool {
	return []dmr.Tool{{Type: "function", Function: dmr.ToolFunc{Name: "web_search", Description: "search"}}}
}
func (f *fakeTools) Note() string { return "You can search the web with web_search." }
func (f *fakeTools) Run(_ context.Context, c dmr.ToolCall, budget int) string {
	f.ran = append(f.ran, c.Function.Name+" "+c.Function.Arguments)
	f.budgets = append(f.budgets, budget)
	if f.onRun != nil {
		f.onRun()
	}
	if f.result != "" {
		return f.result[:min(len(f.result), budget*3)]
	}
	return "result for " + c.Function.Arguments
}

func call(id, args string) dmr.ToolCall {
	return dmr.ToolCall{ID: id, Type: "function", Function: dmr.ToolCallFunc{Name: "web_search", Arguments: args}}
}

func TestSendRunsToolsThenAnswers(t *testing.T) {
	st := newStore(t)
	fc := &toolScript{steps: []toolStep{
		{calls: []dmr.ToolCall{call("c1", `{"query":"go release"}`)}},
		{deltas: []dmr.Delta{{Content: "Go 1.27.4 [1]"}}},
	}}
	s, _ := NewSession(st, fc, "ai/gpt-oss", Caps{Thinking: true, Tools: true, ReasonLevels: true, Context: 8192}, Med, "", false)
	tools := &fakeTools{}
	s.Tools = tools
	r, err := s.Send(context.Background(), "latest go?", func(dmr.Delta) {})
	require(t, err == nil && r.Content == "Go 1.27.4 [1]", r, err)
	require(t, len(tools.ran) == 1 && tools.ran[0] == `web_search {"query":"go release"}`, tools.ran)
	require(t, len(fc.got) == 2 && len(fc.got[0].Tools) == 1 && len(fc.got[1].Tools) == 1, "tools not offered each round")
	second := fc.got[1].Messages
	n := len(second)
	require(t, second[n-2].Role == "assistant" && len(second[n-2].ToolCalls) == 1, second[n-2])
	require(t, second[n-1].Role == "tool" && second[n-1].ToolCallID == "c1" && strings.Contains(second[n-1].Content, "result for"), second[n-1])
	require(t, strings.Contains(fc.got[0].Messages[0].Content, "search the web with web_search"), "tool note missing from system prompt")
	require(t, !strings.Contains(fc.got[0].Messages[0].Content, "no internet access"), "system prompt still denies the web")

	// History keeps the exchange for follow-ups; the store keeps only the question and answer.
	roles := []string{}
	for _, m := range s.History {
		roles = append(roles, m.Role)
	}
	require(t, strings.Join(roles, ",") == "user,assistant,tool,assistant", roles)
	ms, _ := st.Messages(s.ID)
	require(t, len(ms) == 2 && ms[0].Role == "user" && ms[1].Content == "Go 1.27.4 [1]", ms)
}

func TestSendStopsOfferingToolsAfterFourRounds(t *testing.T) {
	fc := &toolScript{steps: []toolStep{{calls: []dmr.ToolCall{call("c", `{"query":"again"}`)}}}}
	s, _ := NewSession(nil, fc, "ai/gpt-oss", Caps{Tools: true, Context: 32768}, Med, "", true)
	tools := &fakeTools{}
	s.Tools = tools
	s.Send(context.Background(), "loop forever", func(dmr.Delta) {})
	require(t, len(tools.ran) == 4, "ran", len(tools.ran))
	require(t, len(fc.got) == 5 && fc.got[4].Tools == nil, "the last round must not offer tools")
}

func TestSendWithoutToolsIsUnchanged(t *testing.T) {
	fc := &toolScript{steps: []toolStep{{deltas: []dmr.Delta{{Content: "hi"}}}}}
	s, _ := NewSession(nil, fc, "ai/smollm2", Caps{Context: 8192}, Med, "", true)
	s.Send(context.Background(), "hello", func(dmr.Delta) {})
	require(t, fc.got[0].Tools == nil, "tools offered without a runner")
	require(t, strings.Contains(fc.got[0].Messages[0].Content, "no internet access"), "system prompt changed")
}

// Final review W3: several big results must not overflow the window: each
// round gets a share of the room that's left, and when it runs low the
// model gets no more tools and answers from what it has.
func TestToolResultsShareTheRoomLeft(t *testing.T) {
	three := []dmr.ToolCall{call("a", `{"query":"1"}`), call("b", `{"query":"2"}`), call("c", `{"query":"3"}`)}
	fc := &toolScript{steps: []toolStep{{calls: three}, {calls: three}, {calls: three}, {deltas: []dmr.Delta{{Content: "done"}}}}}
	s, _ := NewSession(nil, fc, "ai/qwen3", Caps{Tools: true, Context: 8192}, Med, "", true)
	s.Tools = &fakeTools{result: strings.Repeat("web text. ", 2000)}
	r, err := s.Send(context.Background(), "big question", func(dmr.Delta) {})
	require(t, err == nil && r.Content == "done", r, err)
	for i, req := range fc.got {
		n := 0
		for _, m := range req.Messages {
			n += len(m.Content)
		}
		require(t, (n+2)/3 <= 8192-replyFloor, "request", i, "overflows:", (n+2)/3)
	}
	require(t, fc.got[len(fc.got)-1].Tools == nil, "tools still offered with no room")
}

func TestExhaustedToolRoundsAreReported(t *testing.T) {
	fc := &toolScript{steps: []toolStep{{calls: []dmr.ToolCall{call("c", `{"query":"again"}`)}}}}
	s, _ := NewSession(nil, fc, "ai/gpt-oss", Caps{Tools: true, Context: 32768}, Med, "", true)
	s.Tools = &fakeTools{}
	r, _ := s.Send(context.Background(), "loop", func(dmr.Delta) {})
	require(t, r.ToolsExhausted && r.Content == "", r)
}

func TestTextBeforeAToolCallIsKeptApart(t *testing.T) {
	fc := &toolScript{steps: []toolStep{
		{deltas: []dmr.Delta{{Content: "Let me check."}}, calls: []dmr.ToolCall{call("c1", `{"query":"x"}`)}},
		{deltas: []dmr.Delta{{Content: "Answer."}}},
	}}
	s, _ := NewSession(nil, fc, "ai/qwen3", Caps{Tools: true, Context: 8192}, Med, "", true)
	s.Tools = &fakeTools{}
	var shown strings.Builder
	r, _ := s.Send(context.Background(), "q", func(d dmr.Delta) { shown.WriteString(d.Content) })
	require(t, shown.String() == "Let me check.\n\nAnswer.", shown.String())
	require(t, r.Content == "Answer.", r.Content)
}

func TestCtrlCDuringToolsStopsTheRest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	fc := &toolScript{steps: []toolStep{{deltas: []dmr.Delta{{Content: "Checking."}}, calls: []dmr.ToolCall{call("a", `{}`), call("b", `{}`)}}}}
	s, _ := NewSession(nil, fc, "ai/qwen3", Caps{Tools: true, Context: 8192}, Med, "", true)
	ft := &fakeTools{onRun: cancel}
	s.Tools = ft
	r, err := s.Send(ctx, "q", func(dmr.Delta) {})
	require(t, err == nil && r.Interrupted, r, err)
	require(t, len(ft.ran) == 1, "kept running tools after Ctrl-C:", ft.ran)
	n := 0
	for _, m := range s.History {
		if m.Role == "assistant" && strings.Contains(m.Content, "Checking.") {
			n++
		}
	}
	require(t, n == 1, "pre-call text stored", n, "times")
	tools := 0
	for _, m := range s.History {
		if m.Role == "tool" {
			tools++
		}
	}
	require(t, tools == 2, "every call needs an answer in history, got", tools)
}

// /web: the model sees the results, the saved chat keeps the question.
func TestSaveQuestionKeepsTheStoreShort(t *testing.T) {
	st := newStore(t)
	fc := &toolScript{steps: []toolStep{{deltas: []dmr.Delta{{Content: "It's 1.27.4 [1]."}}}}}
	s, _ := NewSession(st, fc, "ai/smollm2", Caps{Context: 8192}, Med, "", false)
	s.SaveQuestion = "latest go?"
	s.Send(context.Background(), "Here are web results ... Question: latest go?", func(dmr.Delta) {})
	ms, _ := st.Messages(s.ID)
	require(t, ms[0].Content == "latest go?", ms[0].Content)
	require(t, strings.Contains(s.History[0].Content, "web results"), "the model's history lost the results")
	require(t, s.SaveQuestion == "", "SaveQuestion must last one message")
}
