package chat

import (
	"errors"
	"strings"
	"testing"

	"burrow/internal/config"
	"burrow/internal/dmr"
)

func realModels() []dmr.Model {
	return []dmr.Model{
		{ID: "ai/mistral:latest", Params: "7.25 B"},
		{ID: "ai/smollm2", Params: "361.82 M"},
		{ID: "docker.io/ai/qwen3:4b-instruct-2507"},
		{ID: "docker.io/ai/granite-4.0-micro:latest", Params: "3.19 B"},
		{ID: "docker.io/ai/granite-4.0-h-tiny:latest", Params: "6.94 B"},
	}
}

func TestMatchRealModelNames(t *testing.T) {
	ms := realModels()
	cases := map[string]string{
		"qwen3":                               "docker.io/ai/qwen3:4b-instruct-2507",
		"ai/qwen3:4b-instruct-2507":           "docker.io/ai/qwen3:4b-instruct-2507",
		"docker.io/ai/qwen3:4b-instruct-2507": "docker.io/ai/qwen3:4b-instruct-2507",
		"QWEN3":                               "docker.io/ai/qwen3:4b-instruct-2507",
		"granite-4.0-micro":                   "docker.io/ai/granite-4.0-micro:latest",
		"ai/granite-4.0-micro":                "docker.io/ai/granite-4.0-micro:latest",
		"smollm2":                             "ai/smollm2",
		"ai/smollm2":                          "ai/smollm2",
		"ai/smollm2:latest":                   "ai/smollm2",
		"mistral":                             "ai/mistral:latest",
	}
	for in, want := range cases {
		m, err := Match(ms, in)
		if err != nil || m.ID != want {
			t.Errorf("Match(%q) = %q, %v; want %q", in, m.ID, err, want)
		}
	}
	if _, err := Match(ms, "qwen3:4b"); !errors.Is(err, ErrNoModel) {
		t.Errorf("qwen3:4b: %v", err)
	}
}

func TestMatchPrefersLatestThenAmbiguous(t *testing.T) {
	m, err := Match([]dmr.Model{{ID: "ai/qwen3:4b"}, {ID: "ai/qwen3:latest"}, {ID: "ai/qwen3:8b"}}, "qwen3")
	require(t, err == nil && m.ID == "ai/qwen3:latest", m, err)
	_, err = Match([]dmr.Model{{ID: "ai/qwen3:4b"}, {ID: "ai/qwen3:8b"}}, "qwen3")
	require(t, errors.Is(err, ErrAmbiguousModel) && strings.Contains(err.Error(), "qwen3:4b") && strings.Contains(err.Error(), "qwen3:8b"), err)
}

func TestShortNameAndNormalize(t *testing.T) {
	require(t, ShortName("docker.io/ai/qwen3:4b-instruct-2507") == "qwen3:4b-instruct-2507")
	require(t, ShortName("ai/smollm2") == "smollm2")
	require(t, NormalizeRef("smollm2") == "ai/smollm2:latest", NormalizeRef("smollm2"))
	require(t, NormalizeRef("docker.io/AI/Granite-4.0-micro") == "ai/granite-4.0-micro:latest", NormalizeRef("docker.io/AI/Granite-4.0-micro"))
}

func TestOverrideMatchesDockerIOModel(t *testing.T) {
	m := dmr.Model{ID: "docker.io/ai/qwen3:4b-instruct-2507"}
	c := CapsFor(m, map[string]config.ModelOverride{"ai/qwen3": {Context: 16384}}, 8192)
	require(t, c.Context == 16384, c)
	c = CapsFor(m, map[string]config.ModelOverride{"ai/qwen3": {Context: 16384}, "ai/qwen3:4b-instruct-2507": {Context: 4096}}, 8192)
	require(t, c.Context == 4096, c)
}

func TestCapsRealModels(t *testing.T) {
	c := CapsFor(dmr.Model{ID: "docker.io/ai/qwen3:4b-instruct-2507"}, nil, 8192)
	require(t, !c.Thinking && c.Tools && c.ParamsB == 4, c)
	require(t, CapsFor(dmr.Model{ID: "ai/qwen3:4b"}, nil, 8192).Thinking)
	c = CapsFor(dmr.Model{ID: "docker.io/ai/granite-4.0-micro:latest", Params: "3.19 B"}, nil, 8192)
	require(t, c.Tools && !c.Thinking && c.ParamsB == 3.19, c)
	require(t, ParamsFromName("ai/smollm2:360m") == 0.36 && ParamsFromName("ai/mistral") == 0, ParamsFromName("ai/smollm2:360m"))
}
