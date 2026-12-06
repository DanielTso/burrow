package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"burrow/internal/chat"
	"burrow/internal/dmr"
)

// MinReflectParamsB is the smallest model (billions of params) trusted to suggest facts.
const MinReflectParamsB = 3.0

// ShouldReflect decides whether to ask for memory suggestions at session end.
// reflectModelSet means the user configured memory.reflect_model, which is always trusted.
func ShouldReflect(userTurns int, caps chat.Caps, model string, reflectModelSet bool) (bool, string) {
	if userTurns < 2 {
		return false, "session too short"
	}
	if reflectModelSet || caps.ParamsB >= MinReflectParamsB {
		return true, ""
	}
	return false, fmt.Sprintf("%s is too small to suggest facts; set memory.reflect_model", model)
}

const reflectPrompt = `Read the conversation below and list durable facts about the USER (not the assistant):
who they are, what they use, what they are learning, how they like answers.
Skip one-off details and anything already known. Return at most 3 facts.
Reply with only JSON, exactly in this shape: {"facts": ["short fact", "..."]}
If there is nothing new, reply {"facts": []}.

Already known:
%s

Conversation:
%s`

// Reflect asks model for up to 3 new facts. Unusable output yields nil, nil:
// a bad suggestion is never worth an error message. Only the newest part of
// the transcript that fits in half of window is sent.
func Reflect(ctx context.Context, cl chat.Chatter, model string, transcript []dmr.Message, existing []string, window int) ([]string, error) {
	known := "(nothing yet)"
	if len(existing) > 0 {
		known = "- " + strings.Join(existing, "\n- ")
	}
	budget := (window*50/100-300)*3 - len(reflectPrompt) - len(known) // in characters
	var lines []string
	for i := len(transcript) - 1; i >= 0; i-- {
		m := transcript[i]
		if (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Content) == "" {
			continue // tool calls and web results say nothing about the user
		}
		l := fmt.Sprintf("%s: %s\n", m.Role, m.Content)
		if len(l) > budget {
			if len(lines) == 0 && budget > 0 { // always keep the newest message, cut to fit
				lines = append(lines, l[:budget])
			}
			break
		}
		budget -= len(l)
		lines = append(lines, l)
	}
	var conv strings.Builder
	for i := len(lines) - 1; i >= 0; i-- {
		conv.WriteString(lines[i])
	}
	t := 0.2
	req := dmr.ChatRequest{
		Model:              model,
		Messages:           []dmr.Message{{Role: "user", Content: fmt.Sprintf(reflectPrompt, known, conv.String())}},
		MaxTokens:          300,
		Temperature:        &t,
		ChatTemplateKwargs: chat.LeastThinking(),
	}
	var out strings.Builder
	if _, err := cl.Stream(ctx, req, func(d dmr.Delta) { out.WriteString(d.Content) }); err != nil {
		return nil, err
	}
	s := out.String()
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j <= i {
		return nil, nil
	}
	var parsed struct {
		Facts []string `json:"facts"`
	}
	if json.Unmarshal([]byte(s[i:j+1]), &parsed) != nil {
		return nil, nil
	}
	seen := map[string]bool{}
	for _, e := range existing {
		seen[strings.ToLower(strings.TrimSpace(e))] = true
	}
	var facts []string
	for _, f := range parsed.Facts {
		f = strings.Join(strings.Fields(f), " ")
		k := strings.ToLower(f)
		if f == "" || seen[k] {
			continue
		}
		seen[k] = true
		facts = append(facts, f)
		if len(facts) == 3 {
			break
		}
	}
	return facts, nil
}
