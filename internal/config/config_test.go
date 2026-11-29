package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

type envMap map[string]string

func (e envMap) get(k string) string { return e[k] }

func writeFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefaultsWhenFileMissing(t *testing.T) {
	c, warns, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	require(t, err == nil && len(warns) == 0, err, warns)
	require(t, c.Version == 1 && c.Effort == "med" && c.Context == 0 && c.Render == "rich", c)
	require(t, c.Memory.Enabled && c.Memory.Reflect && c.Memory.MaxTokens == 1500, c.Memory)
}

func TestFileOverridesDefaults(t *testing.T) {
	c, _, err := Load(writeFile(t, "version = 1\neffort = \"low\"\n[memory]\nreflect = false\n"))
	require(t, err == nil, err)
	require(t, c.Effort == "low" && !c.Memory.Reflect && c.Memory.Enabled && c.Context == 0, c)
}

func TestUnknownKeyWarns(t *testing.T) {
	_, warns, err := Load(writeFile(t, "version = 1\nfoo = 2\n"))
	require(t, err == nil, err)
	require(t, len(warns) == 1 && strings.Contains(warns[0], "foo"), warns)
}

func TestModelOverride(t *testing.T) {
	c, _, err := Load(writeFile(t, "version = 1\n[models.\"ai/qwen3\"]\ncontext = 16384\ntools = false\n"))
	require(t, err == nil, err)
	o := c.Models["ai/qwen3"]
	require(t, o.Context == 16384 && o.Tools != nil && !*o.Tools && o.Thinking == nil, o)
}

func TestBadTOMLErrors(t *testing.T) {
	_, _, err := Load(writeFile(t, "version = = 1"))
	require(t, err != nil)
}

func TestPathsBurrowHome(t *testing.T) {
	p := ResolvePaths(envMap{"BURROW_HOME": "/data"}.get, "/home/u")
	require(t, p.DB == "/data/burrow.db" && p.MemoryFile == "/data/memory/USER.md" &&
		p.ExportDir == "/data/exports" && p.ConfigFile == "/data/config.toml" &&
		p.HistoryFile == "/data/history", p)
}

func TestPathsXDGDefaults(t *testing.T) {
	p := ResolvePaths(envMap{}.get, "/home/u")
	require(t, p.ConfigFile == "/home/u/.config/burrow/config.toml" &&
		p.DB == "/home/u/.local/share/burrow/burrow.db" &&
		p.MemoryFile == "/home/u/.config/burrow/memory/USER.md" &&
		p.ExportDir == "/home/u/burrow/exports" &&
		p.HistoryFile == "/home/u/.local/share/burrow/history", p)
}

func TestPathsXDGEnv(t *testing.T) {
	p := ResolvePaths(envMap{"XDG_CONFIG_HOME": "/c", "XDG_DATA_HOME": "/d"}.get, "/home/u")
	require(t, p.ConfigFile == "/c/burrow/config.toml" && p.DB == "/d/burrow/burrow.db", p)
}

func TestConfigCodeCheck(t *testing.T) {
	c, warns, err := Load(writeFile(t, "version = 1\n[code]\ncheck = \"make test\"\n"))
	if err != nil || len(warns) != 0 || c.Code.Check != "make test" {
		t.Fatal(c.Code, warns, err)
	}
}
