package hw

import "testing"

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

// units is f of unit, for sizes that aren't whole numbers of it.
func units(f float64, unit int64) int64 { return int64(f * float64(unit)) }

func TestParseSize(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int64
	}{
		{"4.07 GiB", units(4.07, gib)},
		{"256.35 MiB", units(256.35, mib)},
		{"1.2 GB", 1_200_000_000},
		{"900 MB", 900_000_000},
		{"2 gib", 2 * gib},
		{"  3 KiB ", 3 * kib},
		{"512 B", 512},
		{"1.5GiB", gib + gib/2},
		{"", 0},
		{"4.07", 0},
		{"GiB", 0},
		{"4.07 parsecs", 0},
		{"-1 GiB", 0},
		{"1e3 MB", 0},
	} {
		require(t, ParseSize(c.in) == c.want, c.in, ParseSize(c.in), c.want)
	}
}

func TestNeed(t *testing.T) {
	for _, c := range []struct {
		name   string
		size   int64
		params float64
		window int
		want   int64
	}{
		{"nothing known", 0, 0, 8192, 0},
		{"size only counts as a 1B+ model", 2 * gib, 0, 8192, 2*gib + gib + 512*mib},
		{"size and params", 4 * gib, 7, 8192, 4*gib + gib + 512*mib},
		{"cache grows with the window", gib, 7, 16384, gib + 2*gib + 512*mib},
		{"cache shrinks with the window", gib, 7, 4096, gib + gib/2 + 512*mib},
		{"under 1B has a smaller cache", 256 * mib, 0.36, 8192, 256*mib + 384*mib + 512*mib},
		{"exactly 1B has the full cache", 256 * mib, 1, 8192, 256*mib + gib + 512*mib},
		{"no window, no cache", gib, 7, 0, gib + 512*mib},
	} {
		require(t, Need(c.size, c.params, c.window) == c.want, c.name, Need(c.size, c.params, c.window), c.want)
	}
	// No size: weights are 0.6 GiB per billion parameters.
	got := Need(0, 4, 8192)
	want := units(3.9, gib)
	require(t, got > want-mib && got < want+mib, got, want)
	got = Need(0, 0.5, 8192) // 0.3 GiB + 384 MiB + 512 MiB
	want = units(0.3, gib) + 896*mib
	require(t, got > want-mib && got < want+mib, got, want)
}

func TestFitThresholds(t *testing.T) {
	m := Memory{Budget: 10 * gib}
	for _, c := range []struct {
		need int64
		want Fit
	}{
		{0, Unknown},
		{-1, Unknown},
		{1, Fits},
		{8 * gib, Fits}, // exactly 80%
		{8*gib + 1, Tight},
		{10 * gib, Tight}, // exactly the budget
		{10*gib + 1, TooBig},
		{100 * gib, TooBig},
	} {
		require(t, m.Fit(c.need) == c.want, c.need, m.Fit(c.need), c.want)
	}
	require(t, Memory{}.Fit(1) == TooBig, "an empty budget fits nothing")
}

func TestFitString(t *testing.T) {
	for f, want := range map[Fit]string{Unknown: "", Fits: "fits", Tight: "tight", TooBig: "too big"} {
		require(t, f.String() == want, f, want)
	}
}

func TestGB(t *testing.T) {
	require(t, GB(0) == "0.0 GB" && GB(gib) == "1.0 GB" && GB(12*gib+gib*8/10) == "12.8 GB", GB(0), GB(gib))
	require(t, GB(30381654016) == "28.3 GB", GB(30381654016)) // the author's MemTotal
}

func TestLocal(t *testing.T) {
	for url, want := range map[string]bool{
		"http://localhost:12434":                    true,
		"http://LOCALHOST:12434/":                   true,
		"http://127.0.0.1:12434":                    true,
		"http://127.0.1.1:12434":                    true,
		"http://[::1]:12434":                        true,
		"http://172.17.0.1:12434":                   true,
		"http://model-runner.docker.internal:12434": true,
		"http://host.docker.internal:12434":         true,
		"localhost:12434":                           true,
		"http://192.168.1.20:12434":                 false,
		"http://gpu-box.lan:12434":                  false,
		"https://models.example.com":                false,
		"http://localhost.example.com:12434":        false,
		"http://10.0.0.5:12434":                     false,
		"":                                          false,
		"http://":                                   false,
		"://bad":                                    false,
	} {
		require(t, Local(url) == want, url, want)
	}
}

func TestUnified(t *testing.T) {
	m := unified(32 * gib)
	require(t, m.Budget == 32*gib*2/3 && m.Desc == "32.0 GB unified memory" && m.Vendor == Apple, m)
	m = unified(36 * gib) // the boundary stays on two thirds
	require(t, m.Budget == 36*gib*2/3, m)
	m = unified(64 * gib)
	require(t, m.Budget == 48*gib && m.Desc == "64.0 GB unified memory", m)
}
