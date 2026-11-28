// Package export writes chats to Markdown files with YAML front matter.
package export

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"burrow/internal/chat"
	"burrow/internal/store"
)

func shortName(model string) string { return chat.ShortName(model) }

func frontMatter(b *strings.Builder, s store.Session, msgs []store.StoredMessage) {
	model, effort := s.Model, ""
	var in, out int
	for _, m := range msgs {
		in += m.TokensIn
		out += m.TokensOut
		if m.Model != "" {
			model = m.Model
		}
		if m.Effort != "" {
			effort = m.Effort
		}
	}
	date := s.Created
	if date.IsZero() && len(msgs) > 0 {
		date = msgs[0].Created
	}
	fmt.Fprintf(b, "---\ntitle: %s\ndate: %s\nmodel: %s\neffort: %s\nsession_id: %s\ntokens_in: %d\ntokens_out: %d\ntool: burrow\n---\n\n",
		strconv.Quote(s.Title), date.UTC().Format(time.RFC3339), model, effort, s.ID, in, out)
	fmt.Fprintf(b, "# %s\n", s.Title)
}

func message(b *strings.Builder, m store.StoredMessage) {
	if m.Role == "user" {
		b.WriteString("\n## You\n\n")
	} else {
		fmt.Fprintf(b, "\n## %s\n\n", shortName(m.Model))
		if r := strings.TrimSpace(m.Reasoning); r != "" {
			fmt.Fprintf(b, "<details><summary>Thinking</summary>\n\n%s\n\n</details>\n\n", r)
		}
	}
	b.WriteString(strings.TrimRight(m.Content, "\n"))
	b.WriteString("\n")
	if m.Interrupted {
		b.WriteString("\n*(interrupted)*\n")
	}
}

// Render writes the whole session.
func Render(s store.Session, msgs []store.StoredMessage) []byte {
	var b strings.Builder
	frontMatter(&b, s, msgs)
	for _, m := range msgs {
		message(&b, m)
	}
	return []byte(b.String())
}

// RenderLast writes only the last assistant answer.
func RenderLast(s store.Session, msgs []store.StoredMessage) []byte {
	var b strings.Builder
	frontMatter(&b, s, msgs)
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" {
			message(&b, msgs[i])
			break
		}
	}
	return []byte(b.String())
}

// Slug makes a filename-safe, lowercase ASCII slug of at most 50 chars.
func Slug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	s := b.String()
	if len(s) > 50 {
		s = s[:50]
	}
	s = strings.Trim(s, "-")
	if s == "" {
		return "chat"
	}
	return s
}

// Write saves data as dir/YYYY-MM-DD-<slug>.md, adding -2, -3… instead of
// overwriting. explicitPath, when set, is used as-is.
func Write(dir string, data []byte, date time.Time, title, explicitPath string) (string, error) {
	if explicitPath == "~" || strings.HasPrefix(explicitPath, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		explicitPath = filepath.Join(home, strings.TrimPrefix(explicitPath, "~"))
	}
	if explicitPath != "" {
		if err := os.MkdirAll(filepath.Dir(explicitPath), 0o700); err != nil {
			return "", err
		}
		return explicitPath, os.WriteFile(explicitPath, data, 0o600)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	base := date.Format("2006-01-02") + "-" + Slug(title)
	for n := 1; ; n++ {
		name := base + ".md"
		if n > 1 {
			name = fmt.Sprintf("%s-%d.md", base, n)
		}
		p := filepath.Join(dir, name)
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, werr := f.Write(data)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		return p, werr
	}
}
