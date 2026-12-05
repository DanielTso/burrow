//go:build linux

package hw

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
)

// The author's machine: an AMD APU with a 3 GiB carve-out.
const authorMeminfo = `MemTotal:       29669584 kB
MemFree:         2000000 kB
MemAvailable:   17900000 kB
Buffers:          100000 kB
`

func file(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }

// card adds a DRM card to fsys; the empty strings are files it doesn't have.
func card(fsys fstest.MapFS, name, vendor, vramTotal, gttTotal, vramUsed, gttUsed string) {
	dir := "sys/class/drm/" + name + "/device/"
	for k, v := range map[string]string{
		"vendor": vendor, "mem_info_vram_total": vramTotal, "mem_info_gtt_total": gttTotal,
		"mem_info_vram_used": vramUsed, "mem_info_gtt_used": gttUsed,
	} {
		if v != "" {
			fsys[dir+k] = file(v + "\n")
		}
	}
}

// connectors adds the card1-DP-1 style directories every real card has.
func connectors(fsys fstest.MapFS, card string) {
	for _, c := range []string{"-DP-1", "-HDMI-A-1", "-eDP-1"} {
		fsys["sys/class/drm/"+card+c+"/status"] = file("connected\n")
	}
}

func machine(meminfo string) fstest.MapFS {
	fsys := fstest.MapFS{}
	if meminfo != "" {
		fsys["proc/meminfo"] = file(meminfo)
	}
	return fsys
}

func authorsMachine() fstest.MapFS {
	fsys := machine(authorMeminfo)
	card(fsys, "card1", "0x1002", "3221225472", "15190827008", "1073741824", "644245094")
	connectors(fsys, "card1")
	return fsys
}

// tryLinux is linux() as a yes/no, for the cases that don't look at the reason.
func tryLinux(fsys fstest.MapFS, nvidia smiProbe) (Memory, bool) {
	m, err := linux(fsys, nvidia)
	return m, err == nil
}

func noNvidia(t *testing.T) smiProbe {
	return func() (int64, smi) {
		t.Helper()
		t.Fatal("nvidia-smi should not run without an NVIDIA card")
		return 0, smiFailed
	}
}

func nvidiaWith(v int64, st smi) smiProbe {
	return func() (int64, smi) { return v, st }
}

func TestLinuxAuthorsAPU(t *testing.T) {
	m, ok := tryLinux(authorsMachine(), noNvidia(t))
	require(t, ok, "no memory")
	require(t, m.Budget == (3221225472+15190827008)*3/4, m.Budget)
	require(t, m.Desc == "AMD integrated GPU, 3.0 GB VRAM + 14.1 GB shared" && m.Vendor == AMD, m)
	require(t, GB(m.Budget) == "12.9 GB", GB(m.Budget))
}

func TestLinuxAMDDedicated(t *testing.T) {
	fsys := machine(authorMeminfo)
	card(fsys, "card1", "0x1002", fmt.Sprint(16*gib), "15190827008", "", "")
	m, ok := tryLinux(fsys, noNvidia(t))
	require(t, ok && m.Budget == 16*gib && m.Desc == "AMD GPU, 16.0 GB" && m.Vendor == AMD, m, ok)
}

func TestLinuxAMDDedicatedBeatsAPU(t *testing.T) {
	fsys := authorsMachine() // the APU
	card(fsys, "card2", "0x1002", fmt.Sprint(8*gib), "15190827008", "", "")
	card(fsys, "card0", "0x1002", fmt.Sprint(16*gib), "15190827008", "", "")
	m, ok := tryLinux(fsys, noNvidia(t))
	require(t, ok && m.Budget == 16*gib && m.Desc == "AMD GPU, 16.0 GB", m, ok)
}

func TestLinuxSixGiBIsDedicated(t *testing.T) {
	fsys := machine(authorMeminfo)
	card(fsys, "card0", "0x1002", fmt.Sprint(6*gib), "15190827008", "", "")
	m, ok := tryLinux(fsys, noNvidia(t))
	require(t, ok && m.Budget == 6*gib, m, ok)
	card(fsys, "card0", "0x1002", fmt.Sprint(6*gib-1), "15190827008", "", "")
	m, _ = tryLinux(fsys, noNvidia(t))
	require(t, m.Budget == (6*gib-1+15190827008)*3/4, m)
}

func TestLinuxNVIDIA(t *testing.T) {
	fsys := machine(authorMeminfo)
	card(fsys, "card0", "0x10de", "", "", "", "")
	connectors(fsys, "card0")
	m, ok := tryLinux(fsys, nvidiaWith(12*gib, smiNumber))
	require(t, ok && m.Budget == 12*gib && m.Desc == "NVIDIA GPU, 12.0 GB" && m.Vendor == NVIDIA, m, ok)
}

func TestLinuxNVIDIABeatsIntegratedAMD(t *testing.T) {
	fsys := authorsMachine() // a hybrid laptop: APU plus NVIDIA
	card(fsys, "card0", "0x10de", "", "", "", "")
	m, ok := tryLinux(fsys, nvidiaWith(8*gib, smiNumber))
	require(t, ok && m.Budget == 8*gib && m.Desc == "NVIDIA GPU, 8.0 GB" && m.Vendor == NVIDIA, m, ok)
}

func TestLinuxNVIDIAUnreadableCantTell(t *testing.T) {
	fsys := machine(authorMeminfo)
	card(fsys, "card0", "0x10de", "", "", "", "")
	_, ok := tryLinux(fsys, nvidiaWith(0, smiFailed))
	require(t, !ok, "should not guess when nvidia-smi can't run")
	_, ok = tryLinux(fsys, nvidiaWith(0, smiNumber))
	require(t, !ok, "a 0 byte card is no answer")
}

// Jetson and DGX Spark: nvidia-smi runs but has no memory.total.
func TestLinuxNVIDIAUnifiedMemory(t *testing.T) {
	fsys := machine("MemTotal:       124780000 kB\nMemAvailable:   100000000 kB\n")
	card(fsys, "card0", "0x10de", "", "", "", "")
	m, ok := tryLinux(fsys, nvidiaWith(0, smiNone))
	require(t, ok && m.Budget == 124780000*1024*3/4 && m.Vendor == NVIDIA && m.Desc == "NVIDIA GPU sharing 119.0 GB RAM", m, ok)
}

// Raspberry Pi (v3d, vc4), Mali (panfrost) and Adreno (msm) GPUs are platform
// devices: their card has a device directory but no PCI vendor file.
func TestLinuxARMPlatformGPUsAreIgnored(t *testing.T) {
	fsys := machine(authorMeminfo)
	fsys["sys/class/drm/card0/device/uevent"] = file("DRIVER=v3d\n")
	fsys["sys/class/drm/card0/device/driver"] = file("")
	fsys["sys/class/drm/card1/device/uevent"] = file("DRIVER=vc4-drm\n")
	connectors(fsys, "card1")
	fsys["sys/class/drm/renderD128/device/uevent"] = file("DRIVER=v3d\n")
	m, ok := tryLinux(fsys, noNvidia(t))
	require(t, ok && m.Budget == 29669584*1024/2 && m.Desc == "28.3 GB RAM" && m.Vendor == "", m, ok)
	u, ok := linuxNow(fsys, noNvidia(t))
	require(t, ok && u.GPUUsed == 0 && u.RAMFree == 17900000*1024, u, ok)
}

func TestLinuxIntelAndNoGPUUseHalfTheRAM(t *testing.T) {
	intel := machine(authorMeminfo)
	card(intel, "card0", "0x8086", "", "", "", "")
	connectors(intel, "card0")
	for name, c := range map[string]struct {
		fsys   fstest.MapFS
		vendor string
	}{"intel": {intel, Intel}, "no gpu": {machine(authorMeminfo), ""}} {
		m, ok := tryLinux(c.fsys, noNvidia(t))
		require(t, ok && m.Budget == 29669584*1024/2 && m.Desc == "28.3 GB RAM" && m.Vendor == c.vendor, name, m, ok)
	}
}

func TestLinuxAMDWithoutTheFilesUsesHalfTheRAM(t *testing.T) {
	fsys := machine(authorMeminfo)
	card(fsys, "card0", "0x1002", "", "", "", "")
	m, ok := tryLinux(fsys, noNvidia(t))
	require(t, ok && m.Desc == "28.3 GB RAM", m, ok)
	// VRAM without a GTT figure can't be told from a discrete card's carve-out.
	card(fsys, "card0", "0x1002", "3221225472", "", "", "")
	m, ok = tryLinux(fsys, noNvidia(t))
	require(t, ok && m.Desc == "28.3 GB RAM", m, ok)
}

func TestLinuxMissingOrBadMeminfo(t *testing.T) {
	for name, info := range map[string]string{
		"missing":      "",
		"no MemTotal":  "MemFree: 1 kB\n",
		"not a number": "MemTotal: lots kB\n",
		"no unit":      "MemTotal: 29669584\n",
		"zero":         "MemTotal: 0 kB\n",
	} {
		fsys := authorsMachine()
		delete(fsys, "proc/meminfo")
		if info != "" {
			fsys["proc/meminfo"] = file(info)
		}
		_, ok := tryLinux(fsys, noNvidia(t))
		require(t, !ok, name)
	}
}

func TestLinuxConnectorDirsAreNotCards(t *testing.T) {
	fsys := machine(authorMeminfo)
	// A connector directory that looks like an NVIDIA card must not count.
	card(fsys, "card0-DP-1", "0x10de", "", "", "", "")
	card(fsys, "renderD128", "0x10de", "", "", "", "")
	m, ok := tryLinux(fsys, noNvidia(t))
	require(t, ok && m.Desc == "28.3 GB RAM", m, ok)
}

func TestLinuxNowAuthorsAPU(t *testing.T) {
	u, ok := linuxNow(authorsMachine(), noNvidia(t))
	require(t, ok, "no usage")
	require(t, u.RAMFree == 17900000*1024, u.RAMFree)
	require(t, u.GPUUsed == 1073741824+644245094, u.GPUUsed)
}

func TestLinuxNowNVIDIA(t *testing.T) {
	fsys := machine(authorMeminfo)
	card(fsys, "card0", "0x10de", "", "", "", "")
	u, ok := linuxNow(fsys, nvidiaWith(2*gib, smiNumber))
	require(t, ok && u.GPUUsed == 2*gib && u.RAMFree == 17900000*1024, u, ok)
	for _, st := range []smi{smiFailed, smiNone} { // no GPU figure, but RAM still reads
		u, ok = linuxNow(fsys, nvidiaWith(0, st))
		require(t, ok && u.GPUUsed == 0 && u.RAMFree == 17900000*1024, st, u, ok)
	}
}

func TestLinuxNowNoGPU(t *testing.T) {
	u, ok := linuxNow(machine(authorMeminfo), noNvidia(t))
	require(t, ok && u.GPUUsed == 0 && u.RAMFree == 17900000*1024, u, ok)
}

func TestLinuxNowNeedsMemAvailable(t *testing.T) {
	_, ok := linuxNow(machine("MemTotal: 29669584 kB\n"), noNvidia(t))
	require(t, !ok, "no MemAvailable")
	_, ok = linuxNow(machine(""), noNvidia(t))
	require(t, !ok, "no meminfo")
}

func TestLinuxNowReadsTheCardDetectChose(t *testing.T) {
	fsys := authorsMachine() // card1 is the APU
	card(fsys, "card0", "0x1002", fmt.Sprint(16*gib), "100", "5", "7")
	u, _ := linuxNow(fsys, noNvidia(t))
	require(t, u.GPUUsed == 12, u) // card0, the dedicated one
}

func TestParseSMI(t *testing.T) {
	for _, c := range []struct {
		name, out string
		want      int64
		st        smi
	}{
		{"one card", "12288\n", 12288 * mib, smiNumber},
		{"largest of several", "8192\n24576\n", 24576 * mib, smiNumber},
		{"zero used is a figure", "0\n", 0, smiNumber},
		{"unified: N/A", "[N/A]\n", 0, smiNone},
		{"unified: not supported", "[Not Supported]\n", 0, smiNone},
		{"unified: plain text", "Not Supported\n", 0, smiNone},
		{"one card with a figure beats one without", "[N/A]\n8192\n", 8192 * mib, smiNumber},
		{"empty", "", 0, smiFailed},
		{"blank lines", "\n \n", 0, smiFailed},
	} {
		n, st := parseSMI(c.out)
		require(t, n == c.want && st == c.st, c.name, n, st)
	}
}

func wsl(fsys fstest.MapFS) fstest.MapFS {
	fsys["proc/sys/kernel/osrelease"] = file("5.15.153.1-microsoft-standard-WSL2\n")
	return fsys
}

// Inside WSL, /proc/meminfo is the VM's memory and Docker Desktop's Model
// Runner runs on the Windows host: only nvidia-smi can speak for the host.
func TestLinuxWSLWithNVIDIA(t *testing.T) {
	fsys := wsl(machine(authorMeminfo)) // no sysfs GPU files, as in WSL
	m, err := linux(fsys, nvidiaWith(16*gib, smiNumber))
	require(t, err == nil && m.Budget == 16*gib && m.Desc == "NVIDIA GPU, 16.0 GB" && m.Vendor == NVIDIA, m, err)
}

func TestLinuxWSLWithoutNVIDIAExplainsItself(t *testing.T) {
	for name, probe := range map[string]smiProbe{
		"no nvidia-smi": nvidiaWith(0, smiFailed),
		"no figure":     nvidiaWith(0, smiNone),
		"a 0 byte card": nvidiaWith(0, smiNumber),
	} {
		_, err := linux(wsl(machine(authorMeminfo)), probe)
		require(t, err != nil && strings.Contains(err.Error(), "WSL") && strings.Contains(err.Error(), "NVIDIA"), name, err)
	}
	// An AMD or Intel card in sysfs doesn't change that: it isn't the host's.
	fsys := wsl(authorsMachine())
	_, err := linux(fsys, nvidiaWith(0, smiFailed))
	require(t, err != nil && strings.Contains(err.Error(), "WSL"), err)
}

func TestLinuxWSLDetectionIgnoresCase(t *testing.T) {
	fsys := machine(authorMeminfo)
	fsys["proc/sys/kernel/osrelease"] = file("5.15.90.1-Microsoft-standard\n")
	_, err := linux(fsys, nvidiaWith(0, smiFailed))
	require(t, err != nil && strings.Contains(err.Error(), "WSL"), err)
	fsys["proc/sys/kernel/osrelease"] = file("6.8.0-45-generic\n") // a plain Linux
	m, err := linux(fsys, noNvidia(t))
	require(t, err == nil && m.Desc == "28.3 GB RAM", m, err)
}

func TestLinuxNowInWSLKnowsOnlyTheHostGPU(t *testing.T) {
	fsys := wsl(machine(authorMeminfo))
	u, ok := linuxNow(fsys, nvidiaWith(2*gib, smiNumber))
	require(t, ok && u.GPUUsed == 2*gib && u.RAMFree == 0, u, ok) // the VM's free RAM would mislead
	_, ok = linuxNow(fsys, nvidiaWith(0, smiFailed))
	require(t, !ok, "nothing to report")
}

// Virtual GPUs (virtio-gpu, VMware, VirtualBox, QXL) are ignored: Model
// Runner in the VM runs on the CPU with the VM's RAM.
func TestLinuxVirtualGPUsFallToTheRAMRule(t *testing.T) {
	for vendor, name := range map[string]string{"0x1af4": "virtio-gpu", "0x15ad": "VMware", "0x80ee": "VirtualBox", "0x1b36": "QXL"} {
		fsys := machine(authorMeminfo)
		card(fsys, "card0", vendor, "", "", "", "")
		connectors(fsys, "card0")
		m, err := linux(fsys, noNvidia(t))
		require(t, err == nil && m.Budget == 29669584*1024/2 && m.Desc == "28.3 GB RAM" && m.Vendor == "", name, m, err)
	}
}

func TestLinuxCantTellSaysWhy(t *testing.T) {
	_, err := linux(machine(""), noNvidia(t))
	require(t, err != nil && strings.Contains(err.Error(), "meminfo"), err)
	fsys := machine(authorMeminfo)
	card(fsys, "card0", "0x10de", "", "", "", "")
	_, err = linux(fsys, nvidiaWith(0, smiFailed))
	require(t, err != nil && strings.Contains(err.Error(), "nvidia-smi"), err)
}

func TestRealMachineDoesNotPanic(t *testing.T) {
	// Whatever this machine is, Detect and Now answer without crashing, and a
	// positive answer has a budget and a description.
	if m, err := Detect(); err == nil {
		require(t, m.Budget > 0 && m.Desc != "", m)
	} else {
		require(t, err.Error() != "", "an error with no reason")
	}
	if u, ok := Now(); ok {
		require(t, u.RAMFree > 0, u)
	}
}
