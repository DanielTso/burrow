package chat

import (
	"fmt"
	"strconv"
	"strings"

	"burrow/internal/dmr"
)

// Effort is how hard the model should work. Local models have no single
// knob for this, so its meaning depends on the model (see ApplyEffort).
type Effort string

const (
	Off  Effort = "off"
	Low  Effort = "low"
	Med  Effort = "med"
	High Effort = "high"
)

func ParseEffort(s string) (Effort, error) {
	switch e := Effort(strings.ToLower(strings.TrimSpace(s))); e {
	case Off, Low, Med, High:
		return e, nil
	case "medium":
		return Med, nil
	}
	return "", fmt.Errorf("effort must be off, low, med or high (got %q)", s)
}

// ParseTemp reads a temperature override: a number from 0 to 2, or "auto"
// (nil), which lets effort pick it.
func ParseTemp(s string) (*float64, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	if t == "auto" {
		return nil, nil
	}
	v, err := strconv.ParseFloat(t, 64)
	if err != nil || !(v >= 0 && v <= 2) {
		return nil, fmt.Errorf("temperature must be between 0 and 2, or auto (got %q)", s)
	}
	if v == 0 {
		v = 0 // not -0
	}
	return &v, nil
}

type sampling struct {
	maxTokens int
	temp      float64
}

var nonThinking = map[Effort]sampling{
	Off:  {512, 0.3},
	Low:  {512, 0.3},
	Med:  {1536, 0.6},
	High: {4096, 0.8},
}

// ApplyEffort sets the per-request fields for e.
// Thinking models: toggle thinking (the budget is set via BudgetFor + Configure).
// Other models: answer length and temperature.
func ApplyEffort(req *dmr.ChatRequest, e Effort, c Caps) {
	if c.Thinking && c.ReasonLevels {
		req.ChatTemplateKwargs = map[string]any{"reasoning_effort": reasonLevel(e)}
		return
	}
	if c.Thinking {
		req.ChatTemplateKwargs = map[string]any{"enable_thinking": e != Off}
		return
	}
	s := nonThinking[e]
	if s.maxTokens == 0 {
		s = nonThinking[Med]
	}
	req.MaxTokens = s.maxTokens
	t := s.temp
	req.Temperature = &t
}

// reasonLevel is a ReasonLevels model's level for e; off is low, its least.
func reasonLevel(e Effort) string {
	switch e {
	case Med:
		return "medium"
	case High:
		return "high"
	}
	return "low"
}

// LeastThinking is the template settings for a request that should think
// as little as the model allows: off for qwen3-style models, low for
// gpt-oss, which ignores enable_thinking. Other templates ignore both.
func LeastThinking() map[string]any {
	return map[string]any{"enable_thinking": false, "reasoning_effort": "low"}
}

// UsesBudget says whether effort sets c's thinking through a llama.cpp
// reasoning budget, which needs a reload (qwen3). A ReasonLevels model
// takes its level with each message instead.
func UsesBudget(c Caps) bool { return c.Thinking && !c.ReasonLevels }

// ReplyLimit is the most tokens one reply may use at e: 0 for thinking
// models, which effort doesn't cap (the context window still does).
func ReplyLimit(e Effort, c Caps) int {
	if c.Thinking {
		return 0
	}
	if s := nonThinking[e]; s.maxTokens > 0 {
		return s.maxTokens
	}
	return nonThinking[Med].maxTokens
}

// BudgetFor is the llama.cpp reasoning budget for a thinking model.
func BudgetFor(e Effort) (int, bool) {
	switch e {
	case Low:
		return 512, true
	case Med:
		return 2048, true
	case High:
		return -1, true
	}
	return 0, false
}

// Describe says what e means for this model, for the status bar. temp is
// the /temp override (nil: none).
func Describe(e Effort, c Caps, temp *float64) string {
	set := ""
	if temp != nil {
		set = " · temp " + strconv.FormatFloat(*temp, 'f', -1, 64) + " (set)"
	}
	if c.Thinking && c.ReasonLevels {
		if e == Off {
			return "thinking low (gpt-oss can't turn it off)" + set
		}
		return "thinking " + reasonLevel(e) + set
	}
	if c.Thinking {
		b, ok := BudgetFor(e)
		switch {
		case !ok:
			return "thinking off" + set
		case b < 0:
			return "thinking · no budget limit" + set
		default:
			return fmt.Sprintf("thinking · budget %d", b) + set
		}
	}
	s := nonThinking[e]
	if temp != nil {
		return fmt.Sprintf("≈%d tokens", s.maxTokens) + set
	}
	return fmt.Sprintf("≈%d tokens · temp %.1f", s.maxTokens, s.temp)
}
