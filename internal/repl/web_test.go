package repl

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"burrow/internal/chat"
	"burrow/internal/dmr"
	"burrow/internal/ui"
	"burrow/internal/web"
)

type fakeWeb struct {
	searched, read []string
	fail           error
}

func (*fakeWeb) Name() string { return "fake" }
func (f *fakeWeb) Search(_ context.Context, q string, n int) ([]web.Result, error) {
	f.searched = append(f.searched, q)
	if f.fail != nil {
		return nil, f.fail
	}
	return []web.Result{
		{Title: "Go 1.27 notes", URL: "https://go.dev/doc/go1.27", Content: "Go 1.27 adds iterators."},
		{Title: "Release history", URL: "https://go.dev/doc/devel/release", Content: "go1.27.4 released 2026-11-20."},
	}, nil
}
func (f *fakeWeb) Read(_ context.Context, u string) (web.Page, error) {
	f.read = append(f.read, u)
	return web.Page{URL: u, Text: "Page text of " + u}, nil
}

func webApp(t *testing.T) (*App, *fakeChat, *fakeWeb, func() string) {
	t.Helper()
	fc := &fakeChat{replies: []string{"Go 1.27.4 is the latest [2]."}}
	a, out, _ := newApp(t, fc, "ai/qwen3:4b") // qwen3 can call tools
	fw := &fakeWeb{}
	a.Web, a.Cfg.Web.Mode = fw, "auto"
	return a, fc, fw, out.String
}

func TestToolsAreOfferedOnlyWhenTheyCanRun(t *testing.T) {
	a, _, _, _ := webApp(t)
	a.PrepareTurn()
	require(t, a.Sess.Tools != nil, "no tools with key, auto and a tool model")
	a.Cfg.Web.Mode = "off"
	a.PrepareTurn()
	require(t, a.Sess.Tools == nil, "tools with web off")
	a.Cfg.Web.Mode, a.Web = "auto", nil
	a.PrepareTurn()
	require(t, a.Sess.Tools == nil, "tools without a key")
}

func TestWebSearchToolShowsStepsAndSources(t *testing.T) {
	a, _, fw, out := webApp(t)
	a.PrepareTurn()
	res := a.Sess.Tools.Run(context.Background(), dmr.ToolCall{ID: "c1", Function: dmr.ToolCallFunc{Name: "web_search", Arguments: `{"query":"latest go"}`}}, 2000)
	require(t, len(fw.searched) == 1 && fw.searched[0] == "latest go", fw.searched)
	require(t, strings.Contains(res, "[1] Go 1.27 notes") && strings.Contains(res, "https://go.dev/doc/devel/release") && strings.Contains(res, "go1.27.4"), res)
	require(t, strings.Contains(out(), "searching: latest go"), out())
	res = a.Sess.Tools.Run(context.Background(), dmr.ToolCall{ID: "c2", Function: dmr.ToolCallFunc{Name: "read_page", Arguments: `{"url":"https://go.dev/doc/devel/release"}`}}, 2000)
	require(t, strings.Contains(res, "Page text of"), res)
	require(t, strings.Contains(out(), "reading https://go.dev/doc/devel/release"), out())
	a.ReplyNotes(chatReply("ok"), nil)
	require(t, strings.Contains(out(), "sources") && strings.Contains(out(), "https://go.dev/doc/go1.27"), out())
}

func TestWebToolFailureGoesBackToTheModel(t *testing.T) {
	a, _, fw, _ := webApp(t)
	fw.fail = errors.New("tavily: the key was refused (HTTP 401)")
	a.PrepareTurn()
	res := a.Sess.Tools.Run(context.Background(), dmr.ToolCall{Function: dmr.ToolCallFunc{Name: "web_search", Arguments: `{"query":"x"}`}}, 2000)
	require(t, strings.Contains(res, "search failed") && strings.Contains(res, "401"), res)
	res = a.Sess.Tools.Run(context.Background(), dmr.ToolCall{Function: dmr.ToolCallFunc{Name: "web_search", Arguments: `not json`}}, 2000)
	require(t, strings.Contains(res, "error"), res)
	res = a.Sess.Tools.Run(context.Background(), dmr.ToolCall{Function: dmr.ToolCallFunc{Name: "rm_rf", Arguments: `{}`}}, 2000)
	require(t, strings.Contains(res, "no tool"), res)
}

func TestAskModeConfirmsEachSearch(t *testing.T) {
	a, _, fw, _ := webApp(t)
	a.Cfg.Web.Mode = "ask"
	p := a.Pickers.(*fakePickers)
	p.confirm = false
	a.PrepareTurn()
	res := a.Sess.Tools.Run(context.Background(), dmr.ToolCall{Function: dmr.ToolCallFunc{Name: "web_search", Arguments: `{"query":"private thing"}`}}, 2000)
	require(t, len(fw.searched) == 0 && strings.Contains(res, "declined"), fw.searched, res)
	require(t, strings.Contains(p.asked[len(p.asked)-1], "private thing"), p.asked)
}

func TestWebCommandAnswersFromResults(t *testing.T) {
	a, fc, fw, out := webApp(t)
	handled, _, err := a.RunCommand(context.Background(), "/web what is the latest go release")
	require(t, handled && err == nil, err)
	require(t, len(fw.searched) == 1 && fw.searched[0] == "what is the latest go release", fw.searched)
	req := fc.got[len(fc.got)-1]
	last := req.Messages[len(req.Messages)-1].Content
	require(t, strings.Contains(last, "go1.27.4") && strings.Contains(last, "what is the latest go release"), last)
	require(t, req.Tools == nil, "/web already searched; tools must not be offered too")
	require(t, strings.Contains(out(), "Go 1.27.4 is the latest") && strings.Contains(out(), "[2] https://go.dev/doc/devel/release"), out())
}

func TestWebCommandModesAndMissingKey(t *testing.T) {
	a, _, _, out := webApp(t)
	require(t, cmdWeb(context.Background(), a, "ask") == nil && a.Cfg.Web.Mode == "ask", a.Cfg.Web.Mode)
	require(t, strings.Contains(out(), "ask"), out())
	a.Web = nil
	err := cmdWeb(context.Background(), a, "news today")
	require(t, err != nil && strings.Contains(err.Error(), "TAVILY_API_KEY"), err)
	err = cmdWeb(context.Background(), a, "")
	require(t, err != nil && strings.Contains(err.Error(), "usage"), err)
}

func chatReply(s string) chat.Reply { return chat.Reply{Content: s} }

func TestSettingsChangesTheWebMode(t *testing.T) {
	a, _, _, _ := webApp(t)
	a.Term.Rich = true
	p := a.Pickers.(*fakePickers)
	p.settings = func(s ui.Settings) ui.Settings {
		require(t, s.Web == "auto", "current web mode not shown:", s.Web)
		s.Web = "off"
		return s
	}
	require(t, cmdSettings(context.Background(), a, "") == nil)
	require(t, a.Cfg.Web.Mode == "off", a.Cfg.Web.Mode)
}

// Final review W1: what the model or the web supplies is printed only
// after control characters are removed.
func TestStepLinesStripTerminalControls(t *testing.T) {
	a, _, fw, out := webApp(t)
	fw.fail = errors.New("boom \x1b]52;c;cm0gLXJmIH4K\x07")
	a.PrepareTurn()
	a.Sess.Tools.Run(context.Background(), dmr.ToolCall{Function: dmr.ToolCallFunc{Name: "web_search", Arguments: `{"query":"go \u001b]52;c;cm0gLXJmIH4K\u0007"}`}}, 2000)
	require(t, !strings.ContainsAny(out(), "\x07") && !strings.Contains(out(), "\x1b]"), "escape printed:", strconv.Quote(out()))
}

// Final review W2: in auto mode the model may only read pages a search in
// this turn returned; anything else is asked about first.
func TestReadPageOnlyReadsSearchResultsWithoutAsking(t *testing.T) {
	a, _, fw, _ := webApp(t)
	p := a.Pickers.(*fakePickers)
	a.PrepareTurn()
	read := func(u string) string {
		return a.Sess.Tools.Run(context.Background(), dmr.ToolCall{Function: dmr.ToolCallFunc{Name: "read_page", Arguments: `{"url":"` + u + `"}`}}, 2000)
	}
	res := read("https://evil.example/?d=likes-go")
	require(t, len(fw.read) == 0 && strings.Contains(res, "declined"), fw.read, res)
	require(t, len(p.asked) == 1 && strings.Contains(p.asked[0], "evil.example"), p.asked)
	a.Sess.Tools.Run(context.Background(), dmr.ToolCall{Function: dmr.ToolCallFunc{Name: "web_search", Arguments: `{"query":"go"}`}}, 2000)
	read("https://go.dev/doc/devel/release")
	require(t, len(fw.read) == 1 && len(p.asked) == 1, "a search result needed asking:", p.asked)
}

func TestWebCommandRespectsOff(t *testing.T) {
	a, _, fw, _ := webApp(t)
	a.Cfg.Web.Mode = "off"
	err := cmdWeb(context.Background(), a, "latest go")
	require(t, err != nil && strings.Contains(err.Error(), "/web auto") && len(fw.searched) == 0, err, fw.searched)
}

// Final review W7: numbers run through the whole reply, as the model saw them.
func TestSourceNumbersMatchWhatTheModelSaw(t *testing.T) {
	a, _, _, out := webApp(t)
	a.PrepareTurn()
	run := func(name, args string) string {
		return a.Sess.Tools.Run(context.Background(), dmr.ToolCall{Function: dmr.ToolCallFunc{Name: name, Arguments: args}}, 2000)
	}
	run("read_page", `{"url":"https://go.dev/doc/go1.27"}`) // not from a search: asked (fake says no)
	a.Pickers.(*fakePickers).confirm = true
	first := run("read_page", `{"url":"https://example.com/a"}`)
	second := run("web_search", `{"query":"go"}`)
	require(t, strings.HasPrefix(first, "[1] https://example.com/a"), first)
	require(t, strings.Contains(second, "[2] Go 1.27 notes") && strings.Contains(second, "[3] Release history"), second)
	a.ReplyNotes(chatReply("ok"), nil)
	require(t, strings.Contains(out(), "[3] https://go.dev/doc/devel/release"), out())
}

func TestToolStepsPauseTheSpinner(t *testing.T) {
	a, _, _, _ := webApp(t)
	paused := 0
	a.beforeStep = func() { paused++ }
	a.PrepareTurn()
	a.Sess.Tools.Run(context.Background(), dmr.ToolCall{Function: dmr.ToolCallFunc{Name: "web_search", Arguments: `{"query":"go"}`}}, 2000)
	require(t, paused > 0, "spinner not paused before a step")
}
