// Package chat holds the conversation core: model capabilities, effort,
// history, trimming and sending. It has no terminal code.
package chat

import (
	"regexp"
	"strconv"
	"strings"

	"burrow/internal/config"
	"burrow/internal/dmr"
)

// Caps is what burrow believes a model can do.
type Caps struct {
	Thinking, Tools bool
	// ReasonLevels: thinking is set per message as low, medium or high and
	// can't be turned off (gpt-oss), instead of a reasoning budget.
	ReasonLevels    bool
	ParamsB         float64 // billions of parameters, 0 if unknown
	Context         int     // context window burrow trims to (0 until known)
	ContextExplicit bool    // Context came from the user's config, so burrow sets it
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
	"qwen3": {Thinking: true, Tools: true},

	"gpt-oss":           {Thinking: true, Tools: true, ReasonLevels: true},
	"gpt-oss-safeguard": {Thinking: true, Tools: true, ReasonLevels: true},
	"smollm3":           {Tools: true},
	"llama3.2":          {Tools: true},
	"llama3.1":          {Tools: true},

	"granite-4.0-micro":   {Tools: true},
	"granite-4.0-h-tiny":  {Tools: true},
	"granite-4.0-h-micro": {Tools: true},
}

var sizeRe = regexp.MustCompile(`(?:^|[^a-z0-9.])(\d+(?:\.\d+)?)([bm])(?:$|[^a-z0-9])`)

// ParamsFromName reads a size like "4b" or "360m" from a model reference,
// in billions; 0 when there is none.
func ParamsFromName(ref string) float64 {
	m := sizeRe.FindStringSubmatch(strings.ToLower(ShortName(ref)))
	if m == nil {
		return 0
	}
	v, _ := strconv.ParseFloat(m[1], 64)
	if m[2] == "m" {
		v /= 1000
	}
	return v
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

// CapsFor combines the built-in table with user overrides. Override keys
// match the way names do (case, "docker.io/", missing tag); a key with no
// tag covers every tag of that model, and an exact key is applied last.
// explicitCtx is the config's global context (0 when unset).
func CapsFor(m dmr.Model, overrides map[string]config.ModelOverride, explicitCtx int) Caps {
	c := builtin[family(m.ID)]
	if family(m.ID) == "qwen3" && strings.Contains(strings.ToLower(m.ID[len(untagged(m.ID)):]), "instruct") {
		c.Thinking = false // the instruct builds never think
	}
	c.ParamsB = ParseParams(m.Params)
	if c.ParamsB == 0 {
		c.ParamsB = ParamsFromName(m.ID)
	}
	c.Context, c.ContextExplicit = explicitCtx, explicitCtx > 0
	id := NormalizeRef(m.ID)
	var repo, exact []config.ModelOverride
	for k, o := range overrides {
		switch {
		case NormalizeRef(k) == id:
			exact = append(exact, o)
		case !hasTag(k) && untagged(NormalizeRef(k)) == untagged(id):
			repo = append(repo, o)
		}
	}
	for _, o := range append(repo, exact...) {
		if o.Context > 0 {
			c.Context, c.ContextExplicit = o.Context, true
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
