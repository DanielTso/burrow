// Package chat holds the conversation core: model capabilities, effort,
// history, trimming and sending. It has no terminal code.
package chat

import (
	"strconv"
	"strings"

	"burrow/internal/config"
	"burrow/internal/dmr"
)

// Caps is what burrow believes a model can do.
type Caps struct {
	Thinking, Tools bool
	ParamsB         float64 // billions of parameters, 0 if unknown
	Context         int     // context window burrow configures and trims to
}

// family strips "ai/" style namespaces and ":tag": "ai/qwen3:4b" -> "qwen3".
func family(ref string) string {
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		ref = ref[i+1:]
	}
	if i := strings.Index(ref, ":"); i >= 0 {
		ref = ref[:i]
	}
	return strings.ToLower(ref)
}

func untagged(ref string) string {
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i]
	}
	return ref
}

var builtin = map[string]Caps{
	"qwen3":    {Thinking: true, Tools: true},
	"smollm3":  {Tools: true},
	"llama3.2": {Tools: true},
	"llama3.1": {Tools: true},
}

// ParseParams turns DMR's "7.25 B" / "361.82 M" into billions.
func ParseParams(s string) float64 {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0
	}
	if len(f) > 1 && strings.EqualFold(f[1], "M") {
		v /= 1000
	}
	return v
}

// CapsFor combines the built-in table with user overrides (exact ref first,
// then the ref without its tag).
func CapsFor(m dmr.Model, overrides map[string]config.ModelOverride, defaultCtx int) Caps {
	c := builtin[family(m.ID)]
	c.ParamsB = ParseParams(m.Params)
	c.Context = defaultCtx
	for _, key := range []string{untagged(m.ID), m.ID} { // exact applied last, so it wins
		o, ok := lookupFold(overrides, key)
		if !ok {
			continue
		}
		if o.Context > 0 {
			c.Context = o.Context
		}
		if o.Thinking != nil {
			c.Thinking = *o.Thinking
		}
		if o.Tools != nil {
			c.Tools = *o.Tools
		}
	}
	return c
}

// lookupFold finds key in m ignoring case (model refs are matched that way).
func lookupFold(m map[string]config.ModelOverride, key string) (config.ModelOverride, bool) {
	if o, ok := m[key]; ok {
		return o, true
	}
	for k, o := range m {
		if strings.EqualFold(k, key) {
			return o, true
		}
	}
	return config.ModelOverride{}, false
}
