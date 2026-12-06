package repl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"burrow/internal/catalog"
	"burrow/internal/chat"
	"burrow/internal/hw"
	"burrow/internal/ui"
)

// browseRunner runs `docker model search`; tests swap it.
var browseRunner catalog.Runner = catalog.Docker

// cmdBrowse lists the models on Docker Hub that burrow can chat with, each
// with what kind it is, its size and whether it fits, and downloads the
// one picked. The owner allowed this one exception to "talk only to the
// local Model Runner" (2026-12-05): the docker CLI does the asking, and only
// when the user runs /browse.
func cmdBrowse(ctx context.Context, a *App, args string) error {
	if a.Getenv("BURROW_DOCKER") == "1" {
		return errors.New("/browse needs the docker command, which burrow's Docker image doesn't have; run `docker model search` on the host")
	}
	backends, _ := a.DMR.Backends(ctx) // unknown: llama.cpp models only
	stop := ui.Spinner(a.Term, func() string { return "asking Docker Hub…" })
	entries, err := catalog.Search(ctx, args, backends, browseRunner)
	stop()
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		a.dimln("no models you can chat with match that — try /browse with fewer words")
		return nil
	}
	fits := make([]hw.Fit, len(entries))
	if a.HW != nil {
		for i, e := range entries {
			fits[i] = a.HW.Fit(hw.Need(e.Size, chat.ParamsFromName(e.Ref), a.browseWindow()))
		}
		// Ones that fit first; Docker's popularity order otherwise.
		idx := make([]int, len(entries))
		for i := range idx {
			idx[i] = i
		}
		slices.SortStableFunc(idx, func(x, y int) int { return cmp.Compare(fitRank(fits[x]), fitRank(fits[y])) })
		es, fs := make([]catalog.Entry, len(idx)), make([]hw.Fit, len(idx))
		for i, j := range idx {
			es[i], fs[i] = entries[j], fits[j]
		}
		entries, fits = es, fs
	}
	have := map[string]bool{}
	for _, m := range a.Models {
		have[chat.NormalizeRef(m.ID)] = true
	}
	rows := browseRows(entries, fits, have, max(a.Term.Width()-8, 40))
	if !a.Term.Rich {
		for _, r := range rows {
			a.printf("  %s\n", r)
		}
		a.dimln("download one with /pull <name>, e.g. /pull " + entries[0].Ref)
		return nil
	}
	i, err := a.Pickers.PickIndex("Docker Hub models you can chat with (/ filters)", rows)
	if err != nil {
		return err
	}
	e := entries[i]
	if have[chat.NormalizeRef(e.Ref)] {
		a.dimln(e.Ref + " is already downloaded — /model " + chat.ShortName(e.Ref) + " switches to it")
		return nil
	}
	q := fmt.Sprintf("Download %s (%s)?", e.Ref, hw.GB(e.Size))
	if fits[i] == hw.TooBig {
		q = fmt.Sprintf("%s is likely too big for this machine. Download it anyway (%s)?", e.Ref, hw.GB(e.Size))
	}
	ok, err := a.Pickers.Confirm(q)
	if err != nil || !ok {
		return err
	}
	if a.PullInBackground != nil {
		a.PullInBackground(e.Ref)
		return nil
	}
	return cmdPull(ctx, a, e.Ref)
}

// browseWindow is the context window a fit mark assumes.
func (a *App) browseWindow() int {
	if a.Cfg.Context > 0 {
		return a.Cfg.Context
	}
	return fallbackContext
}

func fitRank(f hw.Fit) int {
	switch f {
	case hw.Fits:
		return 0
	case hw.Tight:
		return 1
	case hw.Unknown:
		return 2
	}
	return 3
}

// browseRows lines the entries up: name, size, fit, then what kind of
// model it is and Docker Hub's description, cut to width.
func browseRows(entries []catalog.Entry, fits []hw.Fit, have map[string]bool, width int) []string {
	w := 0
	for _, e := range entries {
		w = max(w, len(chat.ShortName(e.Ref)))
	}
	w = min(w, 26)
	rows := make([]string, len(entries))
	for i, e := range entries {
		info := strings.Join(e.Tags, " · ")
		if e.Desc != "" {
			info = strings.TrimPrefix(info+" — "+e.Desc, " — ")
		}
		mark := fits[i].String()
		if have[chat.NormalizeRef(e.Ref)] {
			mark = "downloaded"
		}
		r := fmt.Sprintf("%-*s %8s  %-10s %s", w, chat.ShortName(e.Ref), hw.GB(e.Size), mark, info)
		if rs := []rune(r); len(rs) > width {
			r = string(rs[:width-1]) + "…"
		}
		rows[i] = strings.TrimRight(r, " ")
	}
	return rows
}
