# burrow guide

burrow is a small terminal chat for models served by **Docker Model Runner**. It's one static Go binary that talks only to your local Model Runner. It saves every chat, remembers the facts about you that you approve, fixes small bugs in your code with `/code`, and tells you which models your machine can run.

![burrow demo](../demo/demo.gif)

## Start here

```sh
burrow --doctor     # can this machine run local models?
burrow              # pick a model and chat
burrow --tui        # the same, full screen, with live panels
```

In a chat, type `/` and Enter to see every command. `/settings` changes the model, effort, temperature, memory and how thinking is shown in one place, and `/search` finds old chats by what was said in them. `burrow --tui` adds panels for your chats, the model's thinking, your models and your machine (see the [README](../../README.md#full-screen---tui)). With a Tavily key, models can search the web too ([web search](../../README.md#web-search)), and `/view notes.md` shows a file formatted.

New to local models? Read the pages in this order:

1. **[Installation](Installation.md)**: get Model Runner and burrow running on Linux, Mac, Windows or ARM.
2. **[Will it run](Will-it-run.md)**: how burrow decides whether a model fits your machine, and what to do when it doesn't.
3. **[Choosing a model](Choosing-a-model.md)**: which small models to try first, and for what.
4. **[Troubleshooting](Troubleshooting.md)**: Model Runner not reachable, slow replies, a frozen desktop, `/code` refusing to run.

For maintainers: **[Releasing](Releasing.md)**.

The [README](../../README.md) is the full reference for commands, config keys and file locations. This guide explains the decisions behind them and walks you through setup.

## What burrow doesn't do

- It doesn't run models. Docker Model Runner does, using llama.cpp on your GPU or CPU. burrow is the chat on top.
- It doesn't download or install software. You install Docker and Model Runner yourself. burrow only downloads the models you ask for (`/pull`).
- It talks to nothing but your Model Runner. There's no telemetry and no cloud.
