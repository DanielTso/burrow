# burrow: web search and reading (design)

Date: 2026-12-06. Status: approved by the owner and built (v1.7.0). The owner chose "both" (tools and `/web`) and Tavily with their own key, and left the rest to the builder; those calls are marked *(builder's call)*.

## Why

Small local models only know what they were trained on. The owner learned that gpt-oss (and other tool-capable models) can search the web and read pages if the app does the fetching, and wants burrow to do it.

## Goals

1. **Tools:** with a tool-capable model (gpt-oss, qwen3, granite, llama3.2, smollm3), burrow offers `web_search` and `read_page`. The model calls them when a question needs current information; burrow runs them and hands back the text; the model answers from it.
2. **`/web <question>`:** for any model, burrow searches, gathers the top results' text and has the current model answer from it, naming its sources.
3. **You see every step:** each search and page shows as a dim line (`🔎 searching: …`, `📄 reading …`), and answers list their sources.
4. Works the same in the default chat and `--tui`.

## Non-goals

- Other tools (files, Python, calculator). The tool loop is built so they can be added later.
- A search provider other than Tavily for now. Searching goes through a `Provider` interface, so DuckDuckGo or SearXNG can be added later without changing the rest.
- Searching inside saved chats (that's `/search`).

## Anti-goals

- **Leaking the key.** The key goes only to Tavily: never into chats, logs, exports, errors or the screen.
- **Surprise traffic.** Nothing goes to the internet unless a key is set and web isn't turned off. burrow itself contacts only `api.tavily.com`; Tavily fetches the pages, so burrow never connects to arbitrary sites.
- **Breaking small context windows.** Web text is cut to fit (see Budget), so an 8k model doesn't overflow.

## Constraints

- No new dependencies: Tavily is a JSON API over `net/http`.
- The CLAUDE.md rule "talk to nothing but the local Model Runner" gains a second exception: Tavily, only when the user has set a key.
- Tests use fakes, never Tavily or Model Runner.

## Approaches considered (for the provider)

- **Tavily, bring your own key (chosen).** The owner has a subscription. Tavily returns clean page text made for language models, so burrow needs no HTML scraping. Its extract endpoint reads pages too.
- **DuckDuckGo HTML, no key.** Zero setup, but it's scraping: fragile and rate-limited, and burrow would need its own HTML-to-text. Left for later.
- **SearXNG in Docker.** Private and keyless, but a container to run. Left for later.

## Design

### Key and settings *(builder's call)*

- The key comes from `TAVILY_API_KEY`, or `[web] tavily_key` in `config.toml` (the environment wins). The env var keeps it out of files.
- `[web] mode = "auto" | "ask" | "off"`, default `auto`: tools run without asking. With `ask`, burrow confirms each search or page read. `/settings` gains a Web row for the run.
- Without a key, tools aren't offered and `/web` explains how to add one.

### Engine (`internal/web`)

- `Provider` interface: `Search(ctx, query, n) ([]Result, error)` and `Read(ctx, url) (Page, error)`.
- `Tavily` implements it with `POST /search` (basic depth, up to 5 results, each with its content) and `POST /extract` (one URL's text), with a Bearer key and a 30 s timeout. Errors never include the key.

### Tool calling (`internal/dmr`, `internal/chat`)

- `dmr.ChatRequest` gains `Tools`, `dmr.Message` gains `ToolCalls`/`ToolCallID`, and `Stream` assembles streamed tool-call pieces. The probe on 2026-12-06 showed both gpt-oss and qwen3 calling a `web_search` tool through Model Runner and answering from the result.
- `chat.Session.Send` gains an optional `Tools` runner: when a reply ends in tool calls, the session runs them, adds the results and asks again, for at most 4 rounds per message.
- Tool messages stay in the chat's history for the rest of the session (whole turns are trimmed together, so a call never loses its result). Only the user's message and the final answer are saved to the store.
- The thinking and reasoning settings work as today.

### `/web <question>`

- Search (5 results), then a message to the current model: the results' titles, URLs and text, then the question, asking it to answer from them and cite sources by number. A numbered source list prints after the answer.
- It works without tool support, so even smollm2 can use it.

### Budget *(builder's call)*

- Each tool result and `/web`'s gathered text is cut to about 20% of the context window: about 1,600 tokens at 8k, at a sentence boundary, with a note that it was cut.

### Front ends

- **Default chat:** dim step lines; `ask` mode uses the existing Confirm picker.
- **TUI:** the same lines in the transcript, plus `web: tavily · auto` (or `off`, or `no key`) on the dashboard.

### Safety

- Web text is untrusted and may try to steer the model. burrow's only tools are search and read, so the worst case is a misleading answer, never an action. Sources are always shown so the user can check.

## Left to the builder

- Exact step-line wording, the system-prompt sentence that tells the model about the tools, the tool descriptions, and test layout.
- Verification: unit tests with a fake Tavily server and a fake chatter that makes tool calls, then a live check with the owner's key against gpt-oss and qwen3.
