package chat

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"burrow/internal/config"
	"burrow/internal/dmr"
	"burrow/internal/store"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

func bp(b bool) *bool { return &b }

// --- caps ---

func TestCapsQwen3(t *testing.T) {
	c := CapsFor(dmr.Model{ID: "ai/qwen3:4b", Params: "4.02 B"}, nil, 8192)
	require(t, c.Thinking && c.Tools && c.ParamsB > 4 && c.Context == 8192, c)
}

func TestCapsSmallM(t *testing.T) {
	c := CapsFor(dmr.Model{ID: "ai/smollm2", Params: "361.82 M"}, nil, 8192)
	require(t, math.Abs(c.ParamsB-0.36182) < 1e-6 && !c.Thinking && !c.Tools, c)
}

func TestCapsFamilies(t *testing.T) {
	require(t, CapsFor(dmr.Model{ID: "ai/smollm3:latest"}, nil, 1).Tools)
	require(t, CapsFor(dmr.Model{ID: "ai/llama3.2:3B"}, nil, 1).Tools)
	require(t, !CapsFor(dmr.Model{ID: "ai/mistral:latest"}, nil, 1).Tools)
}

func TestCapsOverride(t *testing.T) {
	ov := map[string]config.ModelOverride{"ai/mistral": {Context: 4096, Tools: bp(true)}}
	c := CapsFor(dmr.Model{ID: "ai/mistral:latest", Params: "7.25 B"}, ov, 8192)
	require(t, c.Tools && !c.Thinking && c.Context == 4096, c)
	ov = map[string]config.ModelOverride{"ai/qwen3:4b": {Thinking: bp(false)}}
	require(t, !CapsFor(dmr.Model{ID: "ai/qwen3:4b"}, ov, 8192).Thinking)
}

// --- effort ---

func TestParseEffort(t *testing.T) {
	e, err := ParseEffort("HIGH")
	require(t, err == nil && e == High, e, err)
	_, err = ParseEffort("max")
	require(t, err != nil)
}

func TestEffortThinkingOff(t *testing.T) {
	var r dmr.ChatRequest
	ApplyEffort(&r, Off, Caps{Thinking: true})
	require(t, r.ChatTemplateKwargs["enable_thinking"] == false && r.MaxTokens == 0 && r.Temperature == nil, r)
	r = dmr.ChatRequest{}
	ApplyEffort(&r, Med, Caps{Thinking: true})
	require(t, r.ChatTemplateKwargs["enable_thinking"] == true, r)
}

func TestEffortNonThinkingHigh(t *testing.T) {
	var r dmr.ChatRequest
	ApplyEffort(&r, High, Caps{})
	require(t, r.MaxTokens == 4096 && r.Temperature != nil && *r.Temperature == 0.8 && r.ChatTemplateKwargs == nil, r)
	r = dmr.ChatRequest{}
	ApplyEffort(&r, Off, Caps{})
	require(t, r.MaxTokens == 512 && *r.Temperature == 0.3, r)
	r = dmr.ChatRequest{}
	ApplyEffort(&r, Med, Caps{})
	require(t, r.MaxTokens == 1536 && *r.Temperature == 0.6, r)
}

func TestBudgets(t *testing.T) {
	for e, want := range map[Effort]int{Low: 512, Med: 2048, High: -1} {
		b, ok := BudgetFor(e)
		require(t, ok && b == want, e, b)
	}
	_, ok := BudgetFor(Off)
	require(t, !ok)
}

func TestDescribe(t *testing.T) {
	require(t, Describe(Med, Caps{Thinking: true}, nil) == "thinking · budget 2048", Describe(Med, Caps{Thinking: true}, nil))
	require(t, Describe(Off, Caps{Thinking: true}, nil) == "thinking off", Describe(Off, Caps{Thinking: true}, nil))
	require(t, Describe(Med, Caps{}, nil) == "≈1536 tokens · temp 0.6", Describe(Med, Caps{}, nil))
}

// --- trim ---

func msgs(n, size int) []dmr.Message {
	var out []dmr.Message
	for i := 0; i < n; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		out = append(out, dmr.Message{Role: role, Content: strings.Repeat("x", size)})
	}
	return out
}

// --- session ---

type fakeChat struct {
	deltas []dmr.Delta
	err    error
	got    []dmr.ChatRequest
}

func (f *fakeChat) Stream(ctx context.Context, r dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	f.got = append(f.got, r)
	for _, d := range f.deltas {
		on(d)
	}
	return dmr.Usage{PromptTokens: 7, CompletionTokens: 3}, f.err
}

func newStore(t *testing.T) *store.Store {
	s, err := store.Open(filepath.Join(t.TempDir(), "b.db"))
	require(t, err == nil, err)
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSendSavesBothMessages(t *testing.T) {
	st := newStore(t)
	fc := &fakeChat{deltas: []dmr.Delta{{Reasoning: "hmm"}, {Content: "Hel"}, {Content: "lo"}}}
	s, err := NewSession(st, fc, "ai/qwen3", Caps{Thinking: true, Context: 8192}, Med, "- likes Go", false)
	require(t, err == nil, err)
	var streamed string
	r, err := s.Send(context.Background(), "hi", func(d dmr.Delta) { streamed += d.Content })
	require(t, err == nil && r.Content == "Hello" && r.Reasoning == "hmm" && streamed == "Hello" && !r.Interrupted, r, err)
	require(t, r.Usage.CompletionTokens == 3 && s.UserTurns == 1, r.Usage, s.UserTurns)
	ms, _ := st.Messages(s.ID)
	require(t, len(ms) == 2 && ms[1].Effort == "med" && ms[1].Reasoning == "hmm" && ms[1].TokensOut == 3, ms)
	req := fc.got[0]
	require(t, req.Messages[0].Role == "system" && strings.Contains(req.Messages[0].Content, "likes Go"), req.Messages)
	require(t, req.Model == "ai/qwen3" && req.ChatTemplateKwargs["enable_thinking"] == true, req)
	require(t, len(s.History) == 2 && s.History[1].ReasoningContent == "", s.History)
}

func TestSendCancelledKeepsPartial(t *testing.T) {
	st := newStore(t)
	fc := &fakeChat{deltas: []dmr.Delta{{Content: "Hel"}}, err: context.Canceled}
	s, _ := NewSession(st, fc, "m", Caps{Context: 8192}, Med, "", false)
	r, err := s.Send(context.Background(), "hi", func(dmr.Delta) {})
	require(t, err == nil && r.Content == "Hel" && r.Interrupted, r, err)
	ms, _ := st.Messages(s.ID)
	require(t, len(ms) == 2 && ms[1].Interrupted && ms[1].Content == "Hel", ms)
}

func TestSendStreamInterruptedReturnsError(t *testing.T) {
	st := newStore(t)
	fc := &fakeChat{deltas: []dmr.Delta{{Content: "Hel"}}, err: dmr.ErrStreamInterrupted}
	s, _ := NewSession(st, fc, "m", Caps{Context: 8192}, Med, "", false)
	r, err := s.Send(context.Background(), "hi", func(dmr.Delta) {})
	require(t, errors.Is(err, dmr.ErrStreamInterrupted) && r.Content == "Hel" && r.Interrupted, r, err)
	ms, _ := st.Messages(s.ID)
	require(t, len(ms) == 2 && ms[1].Interrupted, ms)
}

func TestSendIncognitoWritesNothing(t *testing.T) {
	st := newStore(t)
	s, _ := NewSession(st, &fakeChat{deltas: []dmr.Delta{{Content: "x"}}}, "m", Caps{Context: 8192}, Med, "", true)
	s.Send(context.Background(), "hi", func(dmr.Delta) {})
	ss, _ := st.Sessions(10)
	require(t, len(ss) == 0, ss)
}

func TestSendReportsTrim(t *testing.T) {
	st := newStore(t)
	fc := &fakeChat{deltas: []dmr.Delta{{Content: "ok"}}}
	s, _ := NewSession(st, fc, "m", Caps{Context: 2048}, Med, "", false)
	s.History = msgs(4, 2000)
	r, _ := s.Send(context.Background(), "hi", func(dmr.Delta) {})
	require(t, r.Trimmed > 0, r.Trimmed)
	require(t, len(fc.got[0].Messages) < 6, len(fc.got[0].Messages))
}

func TestSwitchModelKeepsHistory(t *testing.T) {
	st := newStore(t)
	fc := &fakeChat{deltas: []dmr.Delta{{Content: "ok"}}}
	s, _ := NewSession(st, fc, "a", Caps{Context: 8192}, Med, "", false)
	s.Send(context.Background(), "hi", func(dmr.Delta) {})
	s.SwitchModel("b", Caps{Context: 4096})
	s.Send(context.Background(), "again", func(dmr.Delta) {})
	last := fc.got[1]
	require(t, last.Model == "b" && len(last.Messages) == 4, last) // system + 3
	ms, _ := st.Messages(s.ID)
	require(t, ms[3].Model == "b", ms[3])
}

func TestParseTemp(t *testing.T) {
	v, err := ParseTemp("0.2")
	require(t, err == nil && v != nil && *v == 0.2, v, err)
	v, err = ParseTemp(" AUTO ")
	require(t, err == nil && v == nil, v, err)
	v, err = ParseTemp("0")
	require(t, err == nil && *v == 0, v, err)
	for _, bad := range []string{"hot", "3", "-1", "NaN", "Inf", "", "2.01"} {
		_, err := ParseTemp(bad)
		require(t, err != nil && strings.Contains(err.Error(), "between 0 and 2"), bad, err)
	}
}

// /temp overrides the temperature effort picks, on every model: thinking
// models otherwise send none.
func TestTempOverridesEffortForEveryModel(t *testing.T) {
	two := 0.2
	for _, c := range []struct {
		caps Caps
		temp *float64
		want any
	}{
		{Caps{Context: 8192}, &two, 0.2},
		{Caps{Context: 8192}, nil, 0.6},
		{Caps{Context: 8192, Thinking: true}, &two, 0.2},
		{Caps{Context: 8192, Thinking: true}, nil, nil},
	} {
		fc := &scriptChat{steps: []step{{content: "ok"}}}
		s, _ := NewSession(nil, fc, "m", c.caps, Med, "", true)
		s.Temp = c.temp
		send(t, s, "hi")
		got := fc.got[0].Temperature
		switch c.want {
		case nil:
			require(t, got == nil, c.caps, got)
		default:
			require(t, got != nil && *got == c.want.(float64), c.caps, got)
		}
	}
}

func TestDescribeWithTemp(t *testing.T) {
	two := 0.2
	require(t, Describe(Med, Caps{}, &two) == "≈1536 tokens · temp 0.2 (set)", Describe(Med, Caps{}, &two))
	require(t, Describe(Med, Caps{Thinking: true}, &two) == "thinking · budget 2048 · temp 0.2 (set)", Describe(Med, Caps{Thinking: true}, &two))
}

// The status line shows the temperature that's sent, not a rounding of it
// (Final review M6).
func TestDescribeShowsTheExactTemp(t *testing.T) {
	v, _ := ParseTemp("0.25")
	require(t, strings.HasSuffix(Describe(Med, Caps{}, v), "temp 0.25 (set)"), Describe(Med, Caps{}, v))
	v, _ = ParseTemp("-0")
	require(t, strings.HasSuffix(Describe(Med, Caps{}, v), "temp 0 (set)"), Describe(Med, Caps{}, v))
	v, _ = ParseTemp("1.0")
	require(t, strings.HasSuffix(Describe(Med, Caps{}, v), "temp 1 (set)"), Describe(Med, Caps{}, v))
}

// gpt-oss takes its reasoning level with each message and ignores
// enable_thinking, so effort maps to reasoning_effort (measured on
// ai/gpt-oss 2026-12-06: low 128, medium 344, high 757 characters of
// reasoning; enable_thinking=false still reasoned).
func TestGptOssThinksInLevels(t *testing.T) {
	for _, id := range []string{"ai/gpt-oss", "docker.io/ai/gpt-oss:latest", "ai/gpt-oss-safeguard"} {
		c := CapsFor(dmr.Model{ID: id}, nil, 8192)
		require(t, c.Thinking && c.ReasonLevels && c.Tools, id, c)
		require(t, !UsesBudget(c), id, "gpt-oss must not reload for a budget")
	}
	require(t, UsesBudget(CapsFor(dmr.Model{ID: "ai/qwen3:4b"}, nil, 8192)), "qwen3 keeps its budget")

	c := CapsFor(dmr.Model{ID: "ai/gpt-oss"}, nil, 8192)
	for e, want := range map[Effort]string{Off: "low", Low: "low", Med: "medium", High: "high"} {
		var req dmr.ChatRequest
		ApplyEffort(&req, e, c)
		require(t, req.ChatTemplateKwargs["reasoning_effort"] == want, e, req.ChatTemplateKwargs)
		_, has := req.ChatTemplateKwargs["enable_thinking"]
		require(t, !has && req.MaxTokens == 0 && req.Temperature == nil, e, req)
	}
	require(t, ReplyLimit(Med, c) == 0, "effort caps a thinking model's reply")
	require(t, Describe(Med, c, nil) == "thinking medium", Describe(Med, c, nil))
	require(t, Describe(Off, c, nil) == "thinking low (gpt-oss can't turn it off)", Describe(Off, c, nil))

	ov := map[string]config.ModelOverride{"ai/gpt-oss": {Thinking: bp(false)}}
	var req dmr.ChatRequest
	ApplyEffort(&req, Med, CapsFor(dmr.Model{ID: "ai/gpt-oss"}, ov, 8192))
	require(t, req.ChatTemplateKwargs == nil && req.MaxTokens > 0, "thinking = false override ignored", req)
}
