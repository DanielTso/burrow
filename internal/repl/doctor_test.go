package repl

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"burrow/internal/dmr"
	"burrow/internal/hw"
	"burrow/internal/ui"
)

func bytesOf(gb float64) *int64 {
	n := int64(gb * float64(gib))
	return &n
}

var plain = ui.Term{Width: func() int { return 80 }, Height: func() int { return 24 }}

func fullInfo() doctorInfo {
	return doctorInfo{
		URL:     "http://localhost:12434",
		Version: "v1.2.11",
		Backend: "Running: llama.cpp unknown",
		Memory:  &hw.Memory{Budget: 13809039360, Desc: "AMD integrated GPU, 3.0 GB VRAM + 14.1 GB shared", Vendor: hw.AMD},
		Usage:   &hw.Usage{GPUUsed: *bytesOf(1.6), RAMFree: *bytesOf(17.1)},

		Loaded: []string{"ai/smollm2"}, LoadedOK: true,
		ModelsDisk: bytesOf(24.8), DiskFree: bytesOf(120.4),
	}
}

func TestDoctorReportRows(t *testing.T) {
	want := `Model Runner   v1.2.11 at http://localhost:12434 · llama.cpp running
Memory         ~12.9 GB for models (AMD integrated GPU, 3.0 GB VRAM + 14.1 GB shared)
In use now     GPU 1.6 GB · 17.1 GB RAM free
Loaded         ai/smollm2
Disk           models use 24.8 GB · 120.4 GB free
`
	got := doctorReport(plain, fullInfo())
	require(t, got == want, "\n"+got)
}

func TestDoctorReportVariants(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(*doctorInfo)
		row  string // a whole row that must appear
	}{
		"nothing loaded":      {func(i *doctorInfo) { i.Loaded = nil }, "Loaded         none"},
		"several loaded":      {func(i *doctorInfo) { i.Loaded = []string{"ai/a", "ai/b"} }, "Loaded         ai/a, ai/b"},
		"no GPU figure":       {func(i *doctorInfo) { i.Usage.GPUUsed = 0 }, "In use now     17.1 GB RAM free"},
		"only the GPU figure": {func(i *doctorInfo) { i.Usage.RAMFree = 0 }, "In use now     GPU 1.6 GB"},
		"llama.cpp not installed": {func(i *doctorInfo) { i.Backend = "Not Installed: binary not found" },
			"Model Runner   v1.2.11 at http://localhost:12434 · llama.cpp Not Installed: binary not found"},
		"unknown version": {func(i *doctorInfo) { i.Version = "" },
			"Model Runner   version unknown at http://localhost:12434 · llama.cpp running"},
		"unknown backend": {func(i *doctorInfo) { i.Backend = "" },
			"Model Runner   v1.2.11 at http://localhost:12434 · backend unknown"},
		"unreachable": {func(i *doctorInfo) { i.Down = true },
			"Model Runner   not reachable at http://localhost:12434 — try: docker model status"},
	} {
		in := fullInfo()
		c.edit(&in)
		got := doctorReport(plain, in)
		require(t, strings.Contains("\n"+got, "\n"+c.row+"\n"), name, "\n"+got)
	}
}

func TestDoctorReportShowsUnknownInsteadOfFailing(t *testing.T) {
	got := doctorReport(plain, doctorInfo{URL: "http://localhost:12434"})
	want := `Model Runner   version unknown at http://localhost:12434 · backend unknown
Memory         unknown
In use now     unknown
Loaded         unknown
Disk           models use unknown · free space unknown
`
	require(t, got == want, "\n"+got)
	in := doctorInfo{URL: "u", MemoryWhy: "inside WSL, burrow can only read NVIDIA GPUs"}
	require(t, strings.Contains(doctorReport(plain, in), "Memory         unknown: inside WSL, burrow can only read NVIDIA GPUs\n"), doctorReport(plain, in))
}

func TestDoctorReportSkipsMachineChecksWhenRemote(t *testing.T) {
	in := fullInfo()
	in.Skip, in.Memory, in.Usage, in.DiskFree = "Model Runner is on another machine", nil, nil, nil
	got := doctorReport(plain, in)
	const skip = "skipped: Model Runner is on another machine"
	for _, row := range []string{
		"Memory         " + skip,
		"In use now     " + skip,
		"Disk           models use 24.8 GB · free space " + skip, // the disk figure comes from Model Runner
	} {
		require(t, strings.Contains(got, row+"\n"), row, "\n"+got)
	}
	// Even a stale machine reading must not leak into a remote report.
	in.Memory = &hw.Memory{Budget: gib, Desc: "x", Vendor: hw.NVIDIA}
	require(t, !strings.Contains(doctorReport(plain, in), "NVIDIA GPU found"), "no hint for a remote runner")
}

func TestDoctorNVIDIAHint(t *testing.T) {
	hint := "NVIDIA GPU found; if replies are slow, Model Runner may be on the CPU. On Docker Engine: docker model reinstall-runner --gpu cuda\n"
	in := fullInfo()
	in.Memory.Vendor = hw.NVIDIA
	got := doctorReport(plain, in)
	require(t, strings.HasSuffix(got, "\n"+hint), "the hint closes the report:\n"+got)
	require(t, strings.Count(got, "NVIDIA GPU found") == 1, got)

	for name, v := range map[string]string{"amd": hw.AMD, "intel": hw.Intel, "apple": hw.Apple, "none": ""} {
		in.Memory.Vendor = v
		require(t, !strings.Contains(doctorReport(plain, in), "NVIDIA GPU found"), name)
	}
	in.Memory = nil // no HW
	require(t, !strings.Contains(doctorReport(plain, in), "NVIDIA GPU found"), "nil HW")
}

// --- /doctor against a fake Model Runner ---

func runnerWithStatus(extra map[string]string) *fakeRunner {
	get := map[string]string{
		"/version":        `{"version":"v1.2.11"}`,
		"/engines/status": `{"llama.cpp":"Running: llama.cpp unknown","mlx":"Not Installed: only supported on Apple Silicon","vllm":"Not Installed: binary not found"}`,
		"/engines/ps":     `[{"backend_name":"llama.cpp","model_name":"ai/smollm2","mode":"completion","last_used":"2026-12-05T15:54:41.959471108Z"}]`,
		"/engines/df":     `{"models_disk_usage":26628525984,"default_backend_disk_usage":101767481}`,
	}
	for k, v := range extra {
		get[k] = v
	}
	return &fakeRunner{get: get}
}

func TestDoctorCommand(t *testing.T) {
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", runnerWithStatus(nil), nil)
	a.HW = &hw.Memory{Budget: 4 * gib, Desc: "test machine", Vendor: hw.AMD}
	_, _, err := Dispatch(context.Background(), a, "/doctor")
	require(t, err == nil, err)
	s := out.String()
	for _, want := range []string{
		"Model Runner   v1.2.11 at " + a.DMR.BaseURL + " · llama.cpp running\n",
		"Memory         ~4.0 GB for models (test machine)\n",
		"Loaded         ai/smollm2\n",
		"Disk           models use 24.8 GB · ",
	} {
		require(t, strings.Contains(s, want), want, "\n"+s)
	}
	require(t, !strings.Contains(lineWith(s, "In use now"), "skipped"), lineWith(s, "In use now")) // this machine is read, whatever it is
	// The model list follows, with fit labels, and without a second memory header.
	require(t, strings.Contains(lineWith(s, "ai/mistral:latest"), "too big") && strings.Contains(lineWith(s, "* ai/smollm2"), "fits"), s)
	require(t, !strings.Contains(s, "memory for models:"), s)
	require(t, strings.Index(s, "Disk ") < strings.Index(s, "ai/mistral"), "list comes after the rows")
}

func TestDoctorPrefixAndHelp(t *testing.T) {
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", runnerWithStatus(nil), nil)
	_, _, err := Dispatch(context.Background(), a, "/doc")
	require(t, err == nil && strings.Contains(out.String(), "Model Runner"), err, out.String())
	out.Reset()
	Dispatch(context.Background(), a, "/help")
	require(t, strings.Contains(out.String(), "/doctor"), out.String())
}

func TestDoctorWithoutHWSaysUnknown(t *testing.T) {
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", runnerWithStatus(nil), nil)
	_, _, err := Dispatch(context.Background(), a, "/doctor")
	require(t, err == nil, err)
	s := out.String()
	require(t, strings.HasPrefix(lineWith(s, "Memory"), "Memory         unknown"), s) // local, but HW isn't set
	require(t, !strings.Contains(s, "fits") && !strings.Contains(s, "too big"), s)
}

func TestDoctorSkipsMachineChecksOffThisMachine(t *testing.T) {
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", runnerWithStatus(nil), nil)
	a.Getenv = func(k string) string { // burrow's container: the host's memory isn't visible
		if k == "BURROW_DOCKER" {
			return "1"
		}
		return ""
	}
	_, _, err := Dispatch(context.Background(), a, "/doctor")
	require(t, err == nil, err)
	s := out.String()
	const skip = "skipped: burrow runs in its Docker image"
	require(t, strings.Contains(s, "Memory         "+skip+"\n") && strings.Contains(s, "In use now     "+skip+"\n") &&
		strings.Contains(s, "models use 24.8 GB · free space "+skip+"\n"), s)
}

func TestDoctorShowsUnknownForRowsThatFail(t *testing.T) {
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", &fakeRunner{}, nil) // every status path 404s
	_, _, err := Dispatch(context.Background(), a, "/doctor")
	require(t, err == nil, "a runner that answers is not 'down'", err)
	s := out.String()
	for _, want := range []string{
		"Model Runner   version unknown at " + a.DMR.BaseURL + " · backend unknown\n",
		"Loaded         unknown\n",
		"models use unknown",
		"ai/mistral:latest", // the rest of the report still came out
	} {
		require(t, strings.Contains(s, want), want, "\n"+s)
	}
}

func TestDoctorWhenModelRunnerIsDown(t *testing.T) {
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", runnerWithStatus(nil), nil)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := "http://" + l.Addr().String()
	l.Close()
	a.DMR = dmr.New(dead)
	err := Doctor(context.Background(), a)
	require(t, errors.Is(err, dmr.ErrNoRunner), err)
	s := out.String()
	require(t, strings.Contains(s, "Model Runner   not reachable at "+dead), s)
	require(t, !strings.Contains(s, "ai/mistral"), "no model list from a runner that isn't there", s)
}

func TestDoctorNVIDIAHintOnlyWhenNVIDIA(t *testing.T) {
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", runnerWithStatus(nil), nil)
	a.HW = &hw.Memory{Budget: 12 * gib, Desc: "NVIDIA GPU, 12.0 GB", Vendor: hw.NVIDIA}
	Doctor(context.Background(), a)
	require(t, strings.Contains(out.String(), "docker model reinstall-runner --gpu cuda"), out.String())
	out.Reset()
	a.HW = &hw.Memory{Budget: 12 * gib, Desc: "AMD GPU, 12.0 GB", Vendor: hw.AMD}
	Doctor(context.Background(), a)
	require(t, !strings.Contains(out.String(), "reinstall-runner"), out.String())
	out.Reset()
	a.HW = nil
	Doctor(context.Background(), a)
	require(t, !strings.Contains(out.String(), "reinstall-runner"), out.String())
}

func TestDetectHWSkipsWhenModelRunnerIsElsewhere(t *testing.T) {
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", &fakeRunner{}, nil)
	a.DMR = dmr.New("http://gpu-box.lan:12434")
	a.DetectHW()
	require(t, a.HW == nil, "a remote runner's memory is not this machine's")

	a.DMR = dmr.New("http://localhost:12434")
	a.Getenv = func(k string) string { return map[string]string{"BURROW_DOCKER": "1"}[k] }
	a.DetectHW()
	require(t, a.HW == nil, "inside burrow's container the host's memory isn't visible")
}

func TestDoctorTreatsSilenceAsDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // accepts the connection, never answers
	}))
	defer srv.Close()
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", runnerWithStatus(nil), nil)
	a.DMR = dmr.New(srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := Doctor(ctx, a)
	require(t, errors.Is(err, dmr.ErrNoRunner), err)
	require(t, strings.Contains(out.String(), "Model Runner   not reachable at "+srv.URL), out.String())
}
