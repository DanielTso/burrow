package catalog

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

// A cut of what `docker model search --json --source=dockerhub` printed on
// 2026-12-05.
const sample = `[
 {"Name":"ai/gemma3n","Description":"","Downloads":900,"Source":"Docker Hub","Backend":"llama.cpp","Size":4539054208},
 {"Name":"ai/smollm2","Description":"","Downloads":800,"Source":"Docker Hub","Backend":"llama.cpp","Size":270601982},
 {"Name":"ai/glm-4.7-flash","Description":"","Downloads":700,"Source":"Docker Hub","Backend":"llama.cpp","Size":18312339808},
 {"Name":"ai/glm-4.7-flash-vllm","Description":"GLM-4.7-Flash is a top 30B-A3B MoE, balancing speed and quality","Downloads":600,"Source":"Docker Hub","Backend":"vllm","Size":62465293397},
 {"Name":"ai/qwen3-embedding","Description":"","Downloads":500,"Source":"Docker Hub","Backend":"llama.cpp","Size":4676804928},
 {"Name":"ai/stable-diffusion","Description":"Image generation model, uses a base latent diffusion","Downloads":400,"Source":"Docker Hub","Backend":"diffusers","Size":6941191559},
 {"Name":"ai/qwen3-reranker","Description":"Multilingual reranking model for text retrieval","Downloads":300,"Source":"Docker Hub","Backend":"llama.cpp","Size":8049935376},
 {"Name":"ai/llmman","Description":"llmman with llama.cpp","Downloads":200,"Source":"Docker Hub","Backend":"unknown","Size":0},
 {"Name":"ai/deepcoder-preview","Description":"DeepCoder-14B-Preview is a code reasoning LLM fine-tuned","Downloads":100,"Source":"Docker Hub","Backend":"llama.cpp","Size":8988113157},
 {"Name":"ai/moondream2","Description":"An open-source visual language model that interprets images","Downloads":90,"Source":"Docker Hub","Backend":"llama.cpp","Size":3749325680},
 {"Name":"ai/kokoro-tts","Description":"Text-to-speech model","Downloads":80,"Source":"Docker Hub","Backend":"llama.cpp","Size":300000000}
]`

func names(es []Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Ref)
	}
	return out
}

func find(es []Entry, ref string) Entry {
	for _, e := range es {
		if e.Ref == ref {
			return e
		}
	}
	return Entry{}
}

func TestParseKeepsOnlyModelsYouCanChatWith(t *testing.T) {
	es, err := Parse([]byte(sample), map[string]string{"llama.cpp": "Running: llama.cpp", "vllm": "Not Installed: binary not found"})
	require(t, err == nil, err)
	got := names(es)
	want := []string{"ai/gemma3n", "ai/smollm2", "ai/glm-4.7-flash", "ai/deepcoder-preview", "ai/moondream2"}
	require(t, slices.Equal(got, want), got)
}

func TestBackendsNobodyInstalledAreHidden(t *testing.T) {
	es, _ := Parse([]byte(sample), map[string]string{"llama.cpp": "Running", "vllm": "Running: vllm"})
	require(t, find(es, "ai/glm-4.7-flash-vllm").Ref != "", "vllm model hidden though vllm runs")
	es, _ = Parse([]byte(sample), nil) // status unknown: keep llama.cpp only
	require(t, find(es, "ai/glm-4.7-flash-vllm").Ref == "" && find(es, "ai/smollm2").Ref != "", names(es))
}

func TestTagsSayWhatEachModelIs(t *testing.T) {
	es, _ := Parse([]byte(sample), map[string]string{"llama.cpp": "Running"})
	tags := func(ref string) string { return strings.Join(find(es, ref).Tags, " ") }
	require(t, tags("ai/glm-4.7-flash") == "MoE", "sibling description not borrowed:", tags("ai/glm-4.7-flash"))
	require(t, strings.Contains(find(es, "ai/glm-4.7-flash").Desc, "30B-A3B"), find(es, "ai/glm-4.7-flash").Desc)
	require(t, tags("ai/deepcoder-preview") == "thinking coding", tags("ai/deepcoder-preview"))
	require(t, tags("ai/moondream2") == "vision", tags("ai/moondream2"))
	require(t, tags("ai/gemma3n") == "vision audio", tags("ai/gemma3n"))
	require(t, tags("ai/smollm2") == "", tags("ai/smollm2"))
}

func TestSearchRunsDockerWithoutAShell(t *testing.T) {
	var argv []string
	run := func(_ context.Context, a []string) ([]byte, error) { argv = a; return []byte(sample), nil }
	es, err := Search(context.Background(), "gemma; rm -rf /", map[string]string{"llama.cpp": "Running"}, run)
	require(t, err == nil && len(es) > 0, err)
	require(t, argv[0] == "docker" && argv[1] == "model" && argv[2] == "search", argv)
	require(t, argv[len(argv)-1] == "gemma; rm -rf /", "term must be one argument:", argv)
	i := slices.Index(argv, "--limit")
	require(t, i > 0 && argv[i+1] == "100", "Docker Hub answers 403 to a limit over 100:", argv)

	run = func(context.Context, []string) ([]byte, error) { return nil, errors.New("exit status 1") }
	_, err = Search(context.Background(), "", nil, run)
	require(t, err != nil, "error lost")
}

// Docker Hub's ai/smollm2-vllm carries SmolVLM's description (2026-12-05);
// borrowing it would call smollm2 a vision model.
func TestBorrowedDescriptionMustNameTheModel(t *testing.T) {
	data := `[
	 {"Name":"ai/smollm2","Backend":"llama.cpp","Size":270601982},
	 {"Name":"ai/smollm2-vllm","Description":"SmolVLM: lightweight multimodal model for video","Backend":"vllm","Size":272526104},
	 {"Name":"ai/gemma4","Backend":"llama.cpp","Size":7296977280},
	 {"Name":"ai/gemma4-safetensors","Description":"Gemma 4: multimodal open AI models by Google","Backend":"vllm","Size":16024892141},
	 {"Name":"ai/gemma3-qat","Description":"Google's latest Gemma, in its QAT form","Backend":"llama.cpp","Size":3388942982},
	 {"Name":"ai/gemma3","Backend":"llama.cpp","Size":8154978784},
	 {"Name":"ai/qwen3","Backend":"llama.cpp","Size":5027784512}
	]`
	es, err := Parse([]byte(data), map[string]string{"llama.cpp": "Running"})
	require(t, err == nil, err)
	require(t, find(es, "ai/smollm2").Desc == "" && len(find(es, "ai/smollm2").Tags) == 0, find(es, "ai/smollm2"))
	require(t, strings.HasPrefix(find(es, "ai/gemma4").Desc, "Gemma 4:"), find(es, "ai/gemma4"))
	require(t, !strings.Contains(find(es, "ai/gemma3").Desc, "QAT"), find(es, "ai/gemma3").Desc)
	require(t, strings.Join(find(es, "ai/qwen3").Tags, " ") == "thinking", find(es, "ai/qwen3").Tags)
}
