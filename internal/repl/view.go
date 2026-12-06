package repl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"burrow/internal/dmr"
	"burrow/internal/ui"
)

// DocViewer is a Pickers that shows a document in its own pane (the TUI).
type DocViewer interface {
	ViewDocument(title, markdown string) error
}

// maxView is the largest file /view shows.
const maxView = 2 << 20

// cmdView shows a file formatted: Markdown as Markdown, anything else as a
// code block with its language's colours. It only reads the file.
func cmdView(_ context.Context, a *App, args string) error {
	if args == "" {
		return errors.New("usage: /view <file>, e.g. /view README.md")
	}
	path := args
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		path = filepath.Join(a.home(), rest)
	} else if !filepath.IsAbs(path) {
		dir, err := a.codeDir()
		if err != nil {
			return err
		}
		path = filepath.Join(dir, path)
	}
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("no such file: %s", args)
	case err != nil:
		return err
	case info.IsDir():
		return fmt.Errorf("%s is a folder; /view shows one file", args)
	case !info.Mode().IsRegular(): // a device or pipe could block or never end
		return fmt.Errorf("%s is not a regular file", args)
	case info.Size() > maxView:
		return fmt.Errorf("%s is %.1f MB, too big to view here; open it in an editor", args, float64(info.Size())/(1<<20))
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxView+1)) // it may have grown since Stat
	if err != nil {
		return err
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return fmt.Errorf("%s is not a text file", args)
	}
	doc := viewDocument(path, dmr.CleanText(string(b))) // no escape codes from the file reach the terminal
	if v, ok := a.Pickers.(DocViewer); ok {
		return v.ViewDocument(args, doc)
	}
	if !a.Term.Rich {
		a.printf("%s\n", strings.TrimRight(string(b), "\n"))
		return nil
	}
	a.dimln("── " + args + " ──")
	a.printf("%s\n", ui.RenderDocument(ui.GlamourRenderer(a.Term.Style, a.Term.Width), doc))
	return nil
}

// codeLangs are the fence languages for files that aren't Markdown.
var codeLangs = map[string]string{
	".go": "go", ".py": "python", ".js": "javascript", ".ts": "typescript", ".tsx": "tsx", ".jsx": "jsx",
	".sh": "bash", ".bash": "bash", ".zsh": "bash", ".json": "json", ".yaml": "yaml", ".yml": "yaml",
	".toml": "toml", ".rs": "rust", ".c": "c", ".h": "c", ".cpp": "cpp", ".hpp": "cpp", ".java": "java",
	".rb": "ruby", ".html": "html", ".css": "css", ".sql": "sql", ".lua": "lua", ".php": "php",
	".swift": "swift", ".kt": "kotlin", ".cs": "csharp", ".xml": "xml", ".dockerfile": "docker", ".mk": "make",
}

// viewDocument is text as Markdown: a Markdown file as is, anything else
// fenced so it keeps its lines (and gets colours when the language is known).
func viewDocument(path, text string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".md", ".markdown", ".mdx", ".mkd":
		return text
	}
	lang := codeLangs[ext]
	switch strings.ToLower(filepath.Base(path)) {
	case "dockerfile":
		lang = "docker"
	case "makefile":
		lang = "make"
	}
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + lang + "\n" + strings.TrimRight(text, "\n") + "\n" + fence + "\n"
}
