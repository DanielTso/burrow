package chat

import (
	"strings"
	"testing"
)

// The model is told the facts it otherwise gets wrong: the OS, that it can't
// know recent things, its real context and reply limit, and that chats are saved.
func TestBaseSystemSaysWhereTheModelRuns(t *testing.T) {
	s := baseSystem("darwin", 8192, 1536, true, "")
	for _, want := range []string{"macOS computer", "no internet access", "context window is 8192 tokens",
		"at most about 1536 tokens", "saved automatically", "/export"} {
		require(t, strings.Contains(s, want), want, s)
	}
	require(t, !strings.Contains(s, "Linux"), s)
}

func TestBaseSystemThinkingAndIncognito(t *testing.T) {
	s := baseSystem("windows", 16384, 0, false, "")
	require(t, strings.Contains(s, "Windows computer") && strings.Contains(s, "context window is 16384 tokens."), s)
	require(t, !strings.Contains(s, "at most about"), "no reply cap to mention", s)
	require(t, strings.Contains(s, "incognito") && !strings.Contains(s, "saved automatically"), s)
}

// What goes over the wire follows the session: effort changes the reply limit,
// incognito changes what it says about saving.
func TestSendUsesTheSessionsSystemPrompt(t *testing.T) {
	fc := &scriptChat{steps: []step{{content: "ok"}, {content: "ok"}}}
	s, _ := NewSession(nil, fc, "m", Caps{Context: 8192}, Med, "", true)
	send(t, s, "hi")
	sys := fc.got[0].Messages[0]
	require(t, sys.Role == "system" && strings.Contains(sys.Content, "at most about 1536 tokens") &&
		strings.Contains(sys.Content, "incognito"), sys)
	s.Effort = High
	send(t, s, "again")
	require(t, strings.Contains(fc.got[1].Messages[0].Content, "at most about 4096 tokens"), fc.got[1].Messages[0])
}

func TestReplyLimit(t *testing.T) {
	require(t, ReplyLimit(Med, Caps{}) == 1536 && ReplyLimit(High, Caps{}) == 4096, ReplyLimit(Med, Caps{}))
	require(t, ReplyLimit(High, Caps{Thinking: true}) == 0, "thinking models aren't capped by effort")
}

// USER.md is written from the user's side ("# About me"). In the system
// prompt that heading reads as the model's own, and small models then claim
// the user's interests as their job, so it is dropped and the facts are
// framed as the user's.
func TestMemoryIsFramedAsTheUsersNotTheModels(t *testing.T) {
	s := BuildSystem("base", "# About me\n\n- The user is building a TUI tool.\n", "")
	require(t, !strings.Contains(s, "About me"), s)
	require(t, strings.Contains(s, "- The user is building a TUI tool."), s)
	require(t, strings.Contains(s, "on the person you're talking to, not about you"), s)
}
