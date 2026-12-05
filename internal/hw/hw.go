// Package hw tells whether a local model fits this machine: how much memory
// a model can load into, what is in use right now, and how much disk is free.
// It uses only the standard library, plus golang.org/x/sys/unix on macOS.
package hw

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	kib = int64(1) << 10
	mib = kib << 10
	gib = mib << 10
)

// Memory is the memory a local model can load into on this machine.
type Memory struct {
	Budget int64  // bytes burrow lets one model (weights + cache) use
	Desc   string // for people, e.g. "AMD integrated GPU, 3.0 GB VRAM + 14.1 GB shared"
	Vendor string // the GPU's maker: NVIDIA, AMD, Intel, Apple, or "" when there is no GPU or it is unknown
}

// GPU makers, as Memory.Vendor spells them.
const (
	NVIDIA = "nvidia"
	AMD    = "amd"
	Intel  = "intel"
	Apple  = "apple"
)

// Usage is what is in use right now.
type Usage struct {
	GPUUsed int64 // 0 when there is no GPU figure
	RAMFree int64 // 0 when it can't be read (inside WSL it would be the VM's)
}

// Fit says how a model sits in a Memory budget.
type Fit int

const (
	Unknown Fit = iota
	Fits
	Tight
	TooBig
)

func (f Fit) String() string {
	switch f {
	case Fits:
		return "fits"
	case Tight:
		return "tight"
	case TooBig:
		return "too big"
	}
	return ""
}

// GB writes bytes the way every burrow memory figure is written: "12.8 GB".
// The math is binary (GiB), as Model Runner's own sizes are.
func GB(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/float64(gib)) }

// Need estimates the bytes a model needs: weights, a KV cache for window
// tokens and 512 MiB of overhead. Without a size the weights are guessed from
// the parameter count at 4-bit quantization (0.6 GiB per billion). It returns
// 0 when neither is known.
func Need(sizeBytes int64, paramsB float64, window int) int64 {
	weights := sizeBytes
	if weights <= 0 {
		if paramsB <= 0 {
			return 0
		}
		weights = int64(paramsB * 0.6 * float64(gib))
	}
	cachePer8k := gib // 1 GiB per 8192 tokens
	if paramsB > 0 && paramsB < 1 {
		cachePer8k = 384 * mib
	}
	cache := int64(max(window, 0)) * cachePer8k / 8192
	return weights + cache + 512*mib
}

// Fit rates need against the budget: up to 80% fits, up to all of it is
// tight, more is too big. A need of 0 is unknown.
func (m Memory) Fit(need int64) Fit {
	switch {
	case need <= 0:
		return Unknown
	case need*5 <= m.Budget*4:
		return Fits
	case need <= m.Budget:
		return Tight
	}
	return TooBig
}

var sizeRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*([a-z]+)$`)

var sizeUnits = map[string]int64{
	"b":  1,
	"kb": 1000, "mb": 1000 * 1000, "gb": 1000 * 1000 * 1000, "tb": 1000 * 1000 * 1000 * 1000,
	"kib": kib, "mib": mib, "gib": gib, "tib": gib << 10,
}

// ParseSize reads a size as Model Runner writes it ("4.07 GiB", "900 MB").
// KB, MB and GB are decimal, KiB, MiB and GiB binary. It returns 0 when s is
// not a size.
func ParseSize(s string) int64 {
	m := sizeRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return 0
	}
	unit, ok := sizeUnits[m[2]]
	if !ok {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	return int64(v * float64(unit))
}

// Local reports whether a Model Runner URL points at this machine, as seen
// from burrow: loopback, the docker0 bridge, or Docker's host names.
func Local(rawURL string) bool {
	if !strings.Contains(rawURL, "://") {
		rawURL = "http://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	switch host {
	case "localhost", "172.17.0.1", "model-runner.docker.internal", "host.docker.internal":
		return true
	}
	return false
}

// unified is a Mac's memory: the GPU shares it, and Metal lets one process
// use two thirds of it (three quarters above 36 GiB).
func unified(ram int64) Memory {
	budget := ram * 2 / 3
	if ram > 36*gib {
		budget = ram * 3 / 4
	}
	return Memory{Budget: budget, Desc: GB(ram) + " unified memory", Vendor: Apple}
}
