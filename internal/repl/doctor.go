package repl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"burrow/internal/dmr"
	"burrow/internal/hw"
	"burrow/internal/ui"
)

// doctorInfo is everything the report shows. A value that couldn't be read is
// left at its zero value and the report says "unknown" for it.
type doctorInfo struct {
	URL     string
	Down    bool   // Model Runner didn't answer at all
	Version string // "" when unknown
	Backend string // llama.cpp's status text, "" when unknown

	// Remote: Model Runner is on another machine, so this machine's memory,
	// usage and free disk say nothing about it and are skipped.
	Remote    bool
	Memory    *hw.Memory
	MemoryWhy string // why Memory is nil, when it is
	Usage     *hw.Usage

	Loaded   []string
	LoadedOK bool // Loaded is empty because nothing is loaded, not because the question failed

	ModelsDisk *int64 // bytes the downloaded models use
	DiskFree   *int64 // bytes free where they are stored
}

const (
	skipped = "skipped: Model Runner is on another machine"
	unknown = "unknown"

	// Model Runner reports nothing about the GPU it uses, so an NVIDIA card is
	// reason enough to say how to give it one.
	nvidiaHint = "NVIDIA GPU found; if replies are slow, Model Runner may be on the CPU. On Docker Engine: docker model reinstall-runner --gpu cuda"
)

// doctorReport lays the checks out as aligned rows. It reads nothing itself.
func doctorReport(t ui.Term, in doctorInfo) string {
	var b strings.Builder
	row := func(label, text string) {
		fmt.Fprintf(&b, "%s%s\n", t.Dim(fmt.Sprintf("%-15s", label)), text)
	}

	row("Model Runner", runnerRow(in))

	switch {
	case in.Remote:
		row("Memory", skipped)
		row("In use now", skipped)
	default:
		if in.Memory == nil {
			row("Memory", unknownBecause(in.MemoryWhy))
		} else {
			row("Memory", fmt.Sprintf("~%s for models (%s)", hw.GB(in.Memory.Budget), in.Memory.Desc))
		}
		row("In use now", usageRow(in.Usage))
	}

	switch {
	case !in.LoadedOK:
		row("Loaded", unknown)
	case len(in.Loaded) == 0:
		row("Loaded", "none")
	default:
		row("Loaded", strings.Join(in.Loaded, ", "))
	}

	row("Disk", diskRow(in))

	if !in.Remote && in.Memory != nil && in.Memory.Vendor == hw.NVIDIA {
		fmt.Fprintln(&b, t.Dim(nvidiaHint))
	}
	return b.String()
}

func runnerRow(in doctorInfo) string {
	if in.Down {
		return "not reachable at " + in.URL + " — try: docker model status"
	}
	version, backend := in.Version, "backend "+unknown
	if version == "" {
		version = "version " + unknown
	}
	if in.Backend != "" {
		backend = "llama.cpp " + in.Backend
		if strings.HasPrefix(in.Backend, "Running") {
			backend = "llama.cpp running"
		}
	}
	return version + " at " + in.URL + " · " + backend
}

func unknownBecause(why string) string {
	if why == "" {
		return unknown
	}
	return unknown + ": " + why
}

func usageRow(u *hw.Usage) string {
	var parts []string
	if u != nil && u.GPUUsed > 0 {
		parts = append(parts, "GPU "+hw.GB(u.GPUUsed))
	}
	if u != nil && u.RAMFree > 0 {
		parts = append(parts, hw.GB(u.RAMFree)+" RAM free")
	}
	if len(parts) == 0 {
		return unknown
	}
	return strings.Join(parts, " · ")
}

func diskRow(in doctorInfo) string {
	use, free := "models use "+unknown, "free space "+unknown
	if in.ModelsDisk != nil {
		use = "models use " + hw.GB(*in.ModelsDisk)
	}
	switch {
	case in.Remote:
		free = "free space " + skipped
	case in.DiskFree != nil:
		free = hw.GB(*in.DiskFree) + " free"
	}
	return use + " · " + free
}

// modelStoreFree is the free space where Docker keeps models: Docker
// Desktop's folder when there is one, else Docker Engine's.
func modelStoreFree() (int64, bool) {
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".docker", "models"))
	}
	dirs = append(dirs, "/var/lib/docker")
	for _, d := range dirs {
		if _, err := os.Stat(d); err == nil {
			return hw.FreeDisk(d)
		}
	}
	return 0, false
}

// gatherDoctor asks Model Runner and, when it runs here, this machine. Each
// source that fails just leaves its field unknown.
func (a *App) gatherDoctor(ctx context.Context) doctorInfo {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	in := doctorInfo{URL: a.DMR.BaseURL, Remote: !a.onThisMachine(), Memory: a.HW}

	v, err := a.DMR.Version(ctx)
	in.Version, in.Down = v, errors.Is(err, dmr.ErrNoRunner)
	if b, err := a.DMR.Backends(ctx); err == nil {
		in.Backend = b["llama.cpp"]
	}
	if running, err := a.DMR.Loaded(ctx); err == nil {
		in.LoadedOK = true
		for _, r := range running {
			in.Loaded = append(in.Loaded, r.Model)
		}
	}
	if n, err := a.DMR.DiskUsage(ctx); err == nil {
		in.ModelsDisk = &n
	}
	if !in.Remote {
		if a.HW == nil { // say why, now that someone asks
			if _, err := hw.Detect(); err != nil {
				in.MemoryWhy = err.Error()
			}
		}
		if u, ok := hw.Now(); ok {
			in.Usage = &u
		}
		if n, ok := modelStoreFree(); ok {
			in.DiskFree = &n
		}
	}
	return in
}

// Doctor prints what decides whether local models will run well here, then
// the models with their fit. It returns dmr.ErrNoRunner when Model Runner
// didn't answer.
func Doctor(ctx context.Context, a *App) error {
	in := a.gatherDoctor(ctx)
	a.printf("%s", doctorReport(a.Term, in))
	if in.Down {
		return dmr.ErrNoRunner
	}
	a.printf("\n")
	return listModels(ctx, a, false)
}

func cmdDoctor(ctx context.Context, a *App, _ string) error { return Doctor(ctx, a) }
