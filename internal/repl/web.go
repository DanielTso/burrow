package repl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"burrow/internal/dmr"
	"burrow/internal/web"
)

// webTurn is what /web hands to the turn it starts: the sources it already
// found, and no tools (it has searched).
type webTurn struct{ sources []string }

// PrepareTurn sets up what the next message may use: the web tools when
// there's a key, web isn't off and the model can call tools. Both front
// ends call it before Session.Send; ReplyNotes shows the sources after.
func (a *App) PrepareTurn() {
	a.turnSources, a.turnURLs = nil, nil
	a.Sess.Tools = nil
	if t := a.webTurn; t != nil {
		a.webTurn, a.turnSources = nil, t.sources
		return
	}
	if a.Web != nil && a.Cfg.Web.Mode != "off" {
		a.Sess.Tools = webTools{a}
	}
}

// webBudget is the most tokens web text may take in one tool result or
// /web message: a fifth of the context window.
func (a *App) webBudget() int { return max(a.Sess.Caps.Context*20/100, 400) }

// webTools are the tools the model gets: search and read.
type webTools struct{ a *App }

var stringArg = func(name, desc string) map[string]any {
	return map[string]any{"type": "object", "required": []string{name},
		"properties": map[string]any{name: map[string]any{"type": "string", "description": desc}}}
}

func (webTools) Specs() []dmr.Tool {
	return []dmr.Tool{
		{Type: "function", Function: dmr.ToolFunc{Name: "web_search",
			Description: "Search the web. Returns the top results with their titles, URLs and text.",
			Parameters:  stringArg("query", "what to search for")}},
		{Type: "function", Function: dmr.ToolFunc{Name: "read_page",
			Description: "Read one web page (an http or https URL, usually from web_search) and return its text.",
			Parameters:  stringArg("url", "the page's URL")}},
	}
}

func (webTools) Note() string {
	return "You can search the web with web_search and read a page with read_page: use them for anything recent or that you aren't sure of, then answer from what you found and say which pages you used."
}

func (t webTools) Run(ctx context.Context, c dmr.ToolCall, budget int) string {
	a := t.a
	if a.beforeStep != nil {
		a.beforeStep() // the inline chat stops its spinner before a step or question
	}
	budget = min(budget, a.webBudget())
	var args struct{ Query, URL string }
	if err := json.Unmarshal([]byte(c.Function.Arguments), &args); err != nil {
		return "error: the arguments weren't valid JSON: " + err.Error()
	}
	switch c.Function.Name {
	case "web_search":
		if strings.TrimSpace(args.Query) == "" {
			return "error: web_search needs a query"
		}
		if !t.allowed(fmt.Sprintf("search the web for “%s”?", args.Query)) {
			return "The user declined this search. Answer without it, or ask them."
		}
		a.stepln("🔎 searching: " + args.Query)
		rs, err := a.Web.Search(ctx, args.Query, 5)
		if err != nil {
			a.stepln("   " + err.Error())
			return "error: search failed: " + err.Error()
		}
		return a.formatResults(rs, budget)
	case "read_page":
		q := fmt.Sprintf("read %s?", args.URL)
		known := a.turnURLs[args.URL]
		if !known {
			q = fmt.Sprintf("read %s? It didn't come from a search, so the model may be passing something on", args.URL)
		}
		if (!known || a.Cfg.Web.Mode == "ask") && !t.ask(q) {
			return "The user declined reading this page."
		}
		a.stepln("📄 reading " + args.URL)
		p, err := a.Web.Read(ctx, args.URL)
		if err != nil {
			a.stepln("   " + err.Error())
			return "error: " + err.Error()
		}
		n := a.addSource(args.URL)
		return fmt.Sprintf("[%d] %s\n%s", n, args.URL, web.Cut(p.Text, budget))
	}
	return fmt.Sprintf("error: there is no tool called %q", c.Function.Name)
}

// allowed asks first in ask mode.
func (t webTools) allowed(q string) bool {
	return t.a.Cfg.Web.Mode != "ask" || t.ask(q)
}

func (t webTools) ask(q string) bool {
	ok, err := t.a.Pickers.Confirm(dmr.CleanText(q))
	return err == nil && ok
}

// formatResults numbers search results for the model, each cut so all of
// them fit budget tokens, and remembers them as sources. The numbers run
// through the whole reply, so [n] means the same page in every round.
func (a *App) formatResults(rs []web.Result, budget int) string {
	if len(rs) == 0 {
		return "No results."
	}
	var b strings.Builder
	for _, r := range rs {
		fmt.Fprintf(&b, "[%d] %s\n%s\n%s\n\n", a.addSource(r.URL), r.Title, r.URL, web.Cut(r.Content, budget/len(rs)))
	}
	return strings.TrimSpace(b.String())
}

// addSource adds u to the reply's sources and returns its number.
func (a *App) addSource(u string) int {
	if a.turnURLs == nil {
		a.turnURLs = map[string]bool{}
	}
	a.turnURLs[u] = true
	for i, s := range a.turnSources {
		if s == u {
			return i + 1
		}
	}
	a.turnSources = append(a.turnSources, u)
	return len(a.turnSources)
}

// stepln shows a tool step, cleaned of anything that could drive the
// terminal (it may come from the model or the web).
func (a *App) stepln(s string) { a.dimln(dmr.CleanText(s)) }

// printSources lists the pages a reply drew on, numbered as the model saw them.
func (a *App) printSources() {
	if len(a.turnSources) == 0 {
		return
	}
	a.dimln("sources:")
	for i, s := range a.turnSources {
		a.dimln(fmt.Sprintf("  [%d] %s", i+1, dmr.CleanText(s)))
	}
	a.turnSources = nil
}

// cmdWeb answers a question from a fresh web search with whichever model
// is in use (no tool support needed), or sets the web mode.
func cmdWeb(ctx context.Context, a *App, args string) error {
	switch args {
	case "":
		return errors.New("usage: /web <question>, or /web auto|ask|off")
	case "auto", "ask", "off":
		a.Cfg.Web.Mode = args
		a.okln(map[string]string{
			"auto": "web on: models that can use tools search when they need to",
			"ask":  "web on: burrow asks before each search or page",
			"off":  "web off: nothing goes to the internet",
		}[args])
		return nil
	}
	if a.Web == nil {
		return errors.New("web search needs a Tavily key: set TAVILY_API_KEY (or [web] tavily_key in config.toml) and restart burrow")
	}
	if a.Cfg.Web.Mode == "off" {
		return errors.New("web is off — /web auto turns it back on")
	}
	a.stepln("🔎 searching: " + args)
	a.turnSources = nil
	rs, err := a.Web.Search(ctx, args, 5)
	if err != nil {
		return err
	}
	if len(rs) == 0 {
		a.dimln("no results")
		return nil
	}
	results := a.formatResults(rs, a.webBudget())
	a.webTurn = &webTurn{sources: a.turnSources}
	a.Sess.SaveQuestion = args // the saved chat keeps the question, not the results
	msg := "Here are web search results for my question. Answer from them, and cite the ones you use as [1], [2] and so on. If they don't answer it, say so.\n\n" +
		results + "\n\nQuestion: " + args
	if a.TurnHook != nil {
		a.TurnHook(ctx, msg)
	} else {
		a.turn(ctx, msg)
	}
	return nil
}
