// Package config loads burrow's single TOML config file and resolves
// where every file burrow touches lives on disk.
//
// Rule: once shipped, a key is never renamed. Deprecated keys keep working.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// Config is the whole config file. Every field has a default, so the file is optional.
type Config struct {
	Version int                      `toml:"version"`
	URL     string                   `toml:"url"`
	Model   string                   `toml:"model"`
	Effort  string                   `toml:"effort"`
	Context int                      `toml:"context"` // 0: use Model Runner's setting
	Render  string                   `toml:"render"`  // "rich" or "plain"
	Memory  MemoryConfig             `toml:"memory"`
	Export  ExportConfig             `toml:"export"`
	Code    CodeConfig               `toml:"code"`
	Web     WebConfig                `toml:"web"`
	Models  map[string]ModelOverride `toml:"models"`
}

type MemoryConfig struct {
	Enabled      bool   `toml:"enabled"`
	Reflect      bool   `toml:"reflect"`
	ReflectModel string `toml:"reflect_model"`
	MaxTokens    int    `toml:"max_tokens"`
}

// CodeConfig is /code's settings.
type CodeConfig struct {
	Check string `toml:"check"` // run after each edit; "" = go build ./... when go.mod exists
}

// WebConfig is web search's settings. The key may also come from
// TAVILY_API_KEY, which wins.
type WebConfig struct {
	TavilyKey string `toml:"tavily_key"`
	Mode      string `toml:"mode"` // auto (default), ask, off
}

type ExportConfig struct {
	Dir string `toml:"dir"`
}

// ModelOverride lets the user correct what burrow guesses about a model.
type ModelOverride struct {
	Context  int   `toml:"context"`
	Thinking *bool `toml:"thinking"`
	Tools    *bool `toml:"tools"`
}

// Default returns the config used when no file exists.
func Default() Config {
	return Config{
		Version: 1,
		Effort:  "med",
		Render:  "rich",
		Memory:  MemoryConfig{Enabled: true, Reflect: true, MaxTokens: 1500},
		Web:     WebConfig{Mode: "auto"},
		Models:  map[string]ModelOverride{},
	}
}

// Load reads path on top of the defaults. A missing file is not an error.
// Unknown keys are returned as warnings so typos don't fail silently.
func Load(path string) (Config, []string, error) {
	c := Default()
	md, err := toml.DecodeFile(path, &c)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil, nil
	}
	if err != nil {
		return Default(), nil, fmt.Errorf("config %s: %w", path, err)
	}
	var warns []string
	for _, k := range md.Undecoded() {
		warns = append(warns, fmt.Sprintf("config %s: unknown key %q (ignored)", path, k.String()))
	}
	switch c.Web.Mode {
	case "auto", "ask", "off":
	default:
		warns = append(warns, fmt.Sprintf("config %s: web mode %q isn't auto, ask or off (using auto)", path, c.Web.Mode))
		c.Web.Mode = "auto"
	}
	if c.Models == nil {
		c.Models = map[string]ModelOverride{}
	}
	return c, warns, nil
}

// Paths are the on-disk locations burrow uses.
type Paths struct {
	ConfigFile, DB, MemoryFile, ExportDir, HistoryFile string
}

// ResolvePaths applies BURROW_HOME (everything under one dir, used by the
// Docker image) or else the XDG base-directory defaults.
func ResolvePaths(env func(string) string, home string) Paths {
	if bh := env("BURROW_HOME"); bh != "" {
		return Paths{
			ConfigFile:  filepath.Join(bh, "config.toml"),
			DB:          filepath.Join(bh, "burrow.db"),
			MemoryFile:  filepath.Join(bh, "memory", "USER.md"),
			ExportDir:   filepath.Join(bh, "exports"),
			HistoryFile: filepath.Join(bh, "history"),
		}
	}
	cfg := env("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	data := env("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(home, ".local", "share")
	}
	return Paths{
		ConfigFile:  filepath.Join(cfg, "burrow", "config.toml"),
		DB:          filepath.Join(data, "burrow", "burrow.db"),
		MemoryFile:  filepath.Join(cfg, "burrow", "memory", "USER.md"),
		ExportDir:   filepath.Join(home, "burrow", "exports"),
		HistoryFile: filepath.Join(data, "burrow", "history"),
	}
}
