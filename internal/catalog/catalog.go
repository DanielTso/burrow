// Package catalog lists the models Docker Hub offers in its ai/ namespace,
// keeping the ones burrow can chat with and saying what kind each is.
//
// burrow itself still talks only to the local Model Runner: the list comes
// from the docker CLI (`docker model search`), run only when the user asks.
package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

// Entry is one model on Docker Hub.
type Entry struct {
	Ref       string // ai/gemma3n
	Desc      string // Docker Hub's short description, or a sibling's ("ai/x-vllm")
	Size      int64  // bytes of the default tag; 0 when unknown
	Backend   string // llama.cpp, vllm, …
	Downloads int64
	Tags      []string // what it is: thinking, MoE, vision, audio, coding, tools, long context
}

// Runner runs argv and returns its standard output.
type Runner func(ctx context.Context, argv []string) ([]byte, error)

// Docker runs a command for real. stderr is dropped: the CLI logs registry
// chatter there even when the search works.
func Docker(ctx context.Context, argv []string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("/browse needs the docker command, and it isn't installed here")
	}
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		lines := strings.Split(strings.TrimSpace(string(ee.Stderr)), "\n")
		return nil, fmt.Errorf("docker model search: %s", lines[len(lines)-1])
	}
	return out, err
}

// Search asks Docker Hub, through run, for models matching term ("" for
// all) and returns the ones burrow can chat with on a backend that is
// installed (backends: Model Runner's status by backend; nil when unknown).
func Search(ctx context.Context, term string, backends map[string]string, run Runner) ([]Entry, error) {
	// Docker Hub answers 403 to a limit over 100 (checked 2026-12-05), and
	// the CLI can't page, so words are how to reach past the 100 most popular.
	argv := []string{"docker", "model", "search", "--json", "--source=dockerhub", "--limit", "100"}
	if term != "" {
		argv = append(argv, term)
	}
	out, err := run(ctx, argv)
	if err != nil {
		return nil, err
	}
	return Parse(out, backends)
}

type wire struct {
	Name, Description, Backend string
	Downloads, Size            int64
}

// Parse reads `docker model search --json` output and keeps the chat
// models whose backend can run here.
func Parse(data []byte, backends map[string]string) ([]Entry, error) {
	var ws []wire
	if err := json.Unmarshal(data, &ws); err != nil {
		return nil, fmt.Errorf("docker model search: unexpected output: %w", err)
	}
	descs := map[string]string{} // a description for each base name, from a sibling that names it
	for _, w := range ws {
		if b := base(w.Name); descs[b] == "" && w.Description != "" && namesModel(w.Description, b) {
			descs[b] = w.Description
		}
	}
	var out []Entry
	for _, w := range ws {
		e := Entry{Ref: w.Name, Desc: w.Description, Size: w.Size, Backend: w.Backend, Downloads: w.Downloads}
		if e.Desc == "" {
			e.Desc = descs[base(w.Name)]
		}
		if !canChat(e) || !runs(e.Backend, backends) {
			continue
		}
		e.Tags = tags(e)
		out = append(out, e)
	}
	return out, nil
}

// base drops the packaging suffix, so ai/glm-4.7-flash-vllm and
// ai/glm-4.7-flash share a description. (-qat isn't packaging: it's a
// different build, described as one.)
func base(ref string) string {
	for _, s := range []string{"-vllm", "-safetensors"} {
		ref = strings.TrimSuffix(ref, s)
	}
	return ref
}

// namesModel rejects a description that opens with another model's name
// ("SmolVLM: …" on ai/smollm2-vllm): a "Name:" lead must match ref.
func namesModel(desc, ref string) bool {
	lead, _, ok := strings.Cut(desc, ":")
	if !ok || len(lead) > 40 {
		return true
	}
	squash := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r == ' ' || r == '-' || r == '.' || r == '_' {
				return -1
			}
			return r
		}, strings.ToLower(s))
	}
	return strings.Contains(squash(lead), squash(strings.TrimPrefix(ref, "ai/")))
}

// runs says whether Model Runner here has the backend. With no status, only
// llama.cpp (always there) counts.
func runs(backend string, status map[string]string) bool {
	if status == nil {
		return backend == "llama.cpp"
	}
	s, ok := status[backend]
	return ok && !strings.HasPrefix(strings.ToLower(s), "not installed")
}

// notChat are words in a name or description that mark a model burrow
// can't hold a conversation with.
var notChat = []string{"embed", "rerank", "minilm", "image generation", "diffusion", "text-to-speech", "tts", "speech synthesis", "speech recognition", "whisper"}

func canChat(e Entry) bool {
	if e.Size <= 0 || e.Backend == "" || e.Backend == "unknown" || e.Backend == "diffusers" {
		return false
	}
	name := strings.ToLower(e.Ref)
	text := name + " " + strings.ToLower(e.Desc)
	if strings.HasSuffix(name, "-image") || strings.Contains(name, "-image-") {
		return false
	}
	for _, w := range notChat {
		if strings.Contains(text, w) {
			return false
		}
	}
	return true
}

var activeRe = regexp.MustCompile(`\d+b-a\d+b|\(\d+(\.\d+)?b active|\d+(\.\d+)?b active`)

// hints are what a name alone says, for the many entries with no
// description: words in the name, then the tags they imply.
var hints = []struct {
	words []string
	tags  []string
}{
	{[]string{"gemma3n"}, []string{"vision", "audio"}},
	{[]string{"gemma3", "gemma4", "-vl", "vlm", "moondream", "llava", "pixtral", "ministral3"}, []string{"vision"}},
	{[]string{"-r1", "qwq", "magistral", "gpt-oss", "think"}, []string{"thinking"}},
	{[]string{"coder", "devstral", "codestral"}, []string{"coding"}},
	{[]string{"moe"}, []string{"MoE"}},
}

// tags says what kind of model e is, from its description and name, in a
// fixed order. A guess: Docker Hub has no field for it.
func tags(e Entry) []string {
	name := strings.ToLower(strings.TrimPrefix(e.Ref, "ai/"))
	desc := strings.ToLower(e.Desc)
	has := map[string]bool{}
	if name == "qwen3" { // the family's own builds think; its -coder, -vl and later names vary
		has["thinking"] = true
	}
	for _, h := range hints {
		for _, w := range h.words {
			if strings.Contains(name, w) {
				for _, t := range h.tags {
					has[t] = true
				}
			}
		}
	}
	any := func(s string, words ...string) bool {
		for _, w := range words {
			if strings.Contains(s, w) {
				return true
			}
		}
		return false
	}
	if any(desc, "reasoning", "thinking", "reason ") {
		has["thinking"] = true
	}
	if any(desc, "moe", "mixture of experts", "mixture-of-experts") || activeRe.MatchString(desc) || activeRe.MatchString(name) {
		has["MoE"] = true
	}
	if any(desc, "vision", "visual", "image", "multimodal", "video") {
		has["vision"] = true
	}
	if any(desc, "audio", "speech") {
		has["audio"] = true
	}
	if any(desc, "code ", "coding", "coder", "programming") {
		has["coding"] = true
	}
	if any(desc, "agent", "tool use", "tool-use", "function call", "function-call") || strings.Contains(name, "functiongemma") {
		has["tools"] = true
	}
	if any(desc, "long-context", "long context", "1m token", "1m-token") {
		has["long context"] = true
	}
	var out []string
	for _, t := range []string{"thinking", "MoE", "vision", "audio", "coding", "tools", "long context"} {
		if has[t] {
			out = append(out, t)
		}
	}
	return out
}
