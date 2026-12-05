//go:build linux

package hw

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	drmDir    = "sys/class/drm"
	pciNVIDIA = "0x10de"
	pciAMD    = "0x1002"
	pciIntel  = "0x8086"
	// An AMD card with at least this much VRAM has its own memory; a smaller
	// one is an APU's carve-out and shares system RAM.
	dedicatedVRAM = 6 * gib
)

// Detect reads this machine's memory. The error says why it can't tell.
func Detect() (Memory, error) { return linux(os.DirFS("/"), nvidiaSMI("memory.total")) }

// Now reads what is in use right now.
func Now() (Usage, bool) { return linuxNow(os.DirFS("/"), nvidiaSMI("memory.used")) }

// smi is what asking nvidia-smi for a memory figure came to.
type smi int

const (
	smiFailed smi = iota // it couldn't run (not installed, no driver): nothing is known
	smiNumber            // it reported a figure
	smiNone              // it ran but has no figure: the GPU shares memory with the CPU
)

// smiProbe asks nvidia-smi for one memory figure: the largest across cards,
// in bytes.
type smiProbe func() (int64, smi)

type gpuKind int

const (
	noGPU gpuKind = iota
	nvidiaGPU
	amdDedicated
	amdShared
)

// gpu is the card whose memory models load into.
type gpu struct {
	kind      gpuKind
	intel     bool   // noGPU only: an Intel card is present
	dir       string // sysfs directory of an AMD card
	vram, gtt int64  // AMD only
}

var cardRe = regexp.MustCompile(`^card\d+$`)

// findGPU applies the priority: any NVIDIA card, else the largest dedicated
// AMD card, else the AMD APU with the most memory, else none.
func findGPU(fsys fs.FS) gpu {
	entries, _ := fs.ReadDir(fsys, drmDir)
	var nvidia, intel bool
	var dedicated, shared gpu
	for _, e := range entries {
		if !cardRe.MatchString(e.Name()) { // skips connectors like card1-DP-1
			continue
		}
		dir := path.Join(drmDir, e.Name())
		vendor, _ := fs.ReadFile(fsys, dir+"/device/vendor")
		switch strings.ToLower(strings.TrimSpace(string(vendor))) {
		case pciNVIDIA:
			nvidia = true
		case pciIntel:
			intel = true
		case pciAMD:
			vram, ok := readInt(fsys, dir+"/device/mem_info_vram_total")
			if !ok {
				continue
			}
			gtt, hasGTT := readInt(fsys, dir+"/device/mem_info_gtt_total")
			switch {
			case vram >= dedicatedVRAM:
				if vram > dedicated.vram {
					dedicated = gpu{kind: amdDedicated, dir: dir, vram: vram, gtt: gtt}
				}
			case hasGTT:
				if vram+gtt > shared.vram+shared.gtt {
					shared = gpu{kind: amdShared, dir: dir, vram: vram, gtt: gtt}
				}
			}
		}
	}
	switch {
	case nvidia:
		return gpu{kind: nvidiaGPU}
	case dedicated.kind != noGPU:
		return dedicated
	case shared.kind != noGPU:
		return shared
	}
	return gpu{intel: intel}
}

var (
	errNoMeminfo = errors.New("couldn't read /proc/meminfo")
	errNoSMI     = errors.New("NVIDIA GPU found but nvidia-smi didn't answer")
	errWSL       = errors.New("inside WSL, burrow can only read NVIDIA GPUs")
)

// inWSL reports whether this Linux is a WSL VM. There /proc/meminfo is the
// VM's memory, not the Windows host's, and the host's GPU has no sysfs files.
func inWSL(fsys fs.FS) bool {
	b, err := fs.ReadFile(fsys, "proc/sys/kernel/osrelease")
	return err == nil && strings.Contains(strings.ToLower(string(b)), "microsoft")
}

func dedicatedNVIDIA(vram int64) Memory {
	return Memory{Budget: vram, Desc: "NVIDIA GPU, " + GB(vram), Vendor: NVIDIA}
}

// linux works out the memory models load into. nvidia reads the largest
// NVIDIA card's VRAM. Cards of other makers than NVIDIA, AMD and Intel (a
// virtual GPU in a VM, an ARM board's platform GPU) are ignored, so the
// machine falls to the RAM rule, which is right for them: Model Runner then
// runs on the CPU.
func linux(fsys fs.FS, nvidia smiProbe) (Memory, error) {
	if inWSL(fsys) {
		// Docker Desktop's Model Runner runs on the Windows host. Only
		// nvidia-smi, which WSL ships, tells about the host's GPU.
		if v, st := nvidia(); st == smiNumber && v > 0 {
			return dedicatedNVIDIA(v), nil
		}
		return Memory{}, errWSL
	}
	ram, ok := meminfo(fsys, "MemTotal")
	if !ok {
		return Memory{}, errNoMeminfo
	}
	g := findGPU(fsys)
	switch g.kind {
	case nvidiaGPU:
		switch v, st := nvidia(); {
		case st == smiNumber && v > 0:
			return dedicatedNVIDIA(v), nil
		case st == smiNone:
			// Jetson and DGX Spark have no VRAM: the GPU uses system RAM, less
			// headroom for the OS.
			return Memory{Budget: ram * 3 / 4, Desc: "NVIDIA GPU sharing " + GB(ram) + " RAM", Vendor: NVIDIA}, nil
		}
		return Memory{}, errNoSMI
	case amdDedicated:
		return Memory{Budget: g.vram, Desc: "AMD GPU, " + GB(g.vram), Vendor: AMD}, nil
	case amdShared:
		// The APU's carve-out plus the shared pool, minus headroom for the desktop.
		return Memory{
			Budget: (g.vram + g.gtt) * 3 / 4,
			Desc:   fmt.Sprintf("AMD integrated GPU, %s VRAM + %s shared", GB(g.vram), GB(g.gtt)),
			Vendor: AMD,
		}, nil
	}
	m := Memory{Budget: ram / 2, Desc: GB(ram) + " RAM"}
	if g.intel {
		m.Vendor = Intel
	}
	return m, nil
}

// linuxNow reads free RAM and the memory in use on the card linux() chose.
// nvidiaUsed reads the busiest NVIDIA card's used memory.
func linuxNow(fsys fs.FS, nvidiaUsed smiProbe) (Usage, bool) {
	if inWSL(fsys) { // free RAM here is the VM's, so only the host GPU's use is known
		if v, st := nvidiaUsed(); st == smiNumber {
			return Usage{GPUUsed: v}, true
		}
		return Usage{}, false
	}
	free, ok := meminfo(fsys, "MemAvailable")
	if !ok {
		return Usage{}, false
	}
	u := Usage{RAMFree: free}
	switch g := findGPU(fsys); g.kind {
	case nvidiaGPU:
		if v, st := nvidiaUsed(); st == smiNumber {
			u.GPUUsed = v
		}
	case amdDedicated, amdShared:
		vram, _ := readInt(fsys, g.dir+"/device/mem_info_vram_used")
		gtt, _ := readInt(fsys, g.dir+"/device/mem_info_gtt_used")
		u.GPUUsed = vram + gtt
	}
	return u, true
}

// meminfo reads one /proc/meminfo field ("MemTotal") in bytes.
func meminfo(fsys fs.FS, key string) (int64, bool) {
	b, err := fs.ReadFile(fsys, "proc/meminfo")
	if err != nil {
		return 0, false
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		rest, ok := strings.CutPrefix(sc.Text(), key+":")
		if !ok {
			continue
		}
		f := strings.Fields(rest) // "29669584 kB"
		if len(f) != 2 || f[1] != "kB" {
			return 0, false
		}
		kb, err := strconv.ParseInt(f[0], 10, 64)
		return kb * kib, err == nil && kb > 0
	}
	return 0, false
}

func readInt(fsys fs.FS, name string) (int64, bool) {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return v, err == nil && v >= 0
}

// nvidiaSMI returns a probe of one nvidia-smi memory field.
func nvidiaSMI(field string) smiProbe {
	return func() (int64, smi) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu="+field, "--format=csv,noheader,nounits").Output()
		if err != nil {
			return 0, smiFailed
		}
		return parseSMI(string(out))
	}
}

// parseSMI reads nvidia-smi's one-figure-per-card output (MiB, no units). A
// card that has no figure prints "[N/A]" or "[Not Supported]"; if no card has
// one, the GPU shares memory with the CPU. Empty output tells nothing.
func parseSMI(out string) (int64, smi) {
	best, lines := int64(-1), 0
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lines++
		if n, err := strconv.ParseInt(line, 10, 64); err == nil && n >= 0 {
			best = max(best, n*mib)
		}
	}
	switch {
	case best >= 0:
		return best, smiNumber
	case lines > 0:
		return 0, smiNone
	}
	return 0, smiFailed
}
