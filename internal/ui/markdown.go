package ui

import (
	"regexp"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/charmbracelet/x/ansi"
)

// RenderDocument formats a whole Markdown document block by block with
// render (a GlamourRenderer), so tables and math get the same treatment as
// in a streamed answer. A block that fails to render shows as written.
func RenderDocument(render func(string) (string, error), doc string) string {
	done, rest, _ := SplitBlocks(doc+"\n\n", false)
	if strings.TrimSpace(rest) != "" {
		done = append(done, rest)
	}
	var parts []string
	for _, b := range done {
		if strings.TrimSpace(b) == "" {
			continue
		}
		out, err := render(b)
		if err != nil {
			out = b
		}
		parts = append(parts, strings.Trim(out, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

var tableSep = regexp.MustCompile(`^\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$`)

// parseTable reads a block that is exactly one Markdown table.
func parseTable(block string) (header []string, rows [][]string, ok bool) {
	lines := strings.Split(strings.Trim(block, "\n"), "\n")
	if len(lines) < 2 || !tableSep.MatchString(strings.TrimSpace(lines[1])) {
		return nil, nil, false
	}
	for i, l := range lines {
		if !strings.Contains(l, "|") {
			return nil, nil, false
		}
		if i == 1 {
			continue
		}
		cells := splitCells(l)
		for j := range cells {
			cells[j] = cellText(cells[j])
		}
		if i == 0 {
			header = cells
		} else {
			rows = append(rows, cells)
		}
	}
	return header, rows, len(header) > 0
}

// splitCells cuts a table row at its pipes, except a pipe escaped as \| or
// inside a `code span` (`ps aux | grep x`).
func splitCells(line string) []string {
	l := strings.TrimSpace(line)
	l = strings.TrimPrefix(l, "|")
	if strings.HasSuffix(l, "|") && !strings.HasSuffix(l, `\|`) {
		l = l[:len(l)-1]
	}
	var cells []string
	var cur strings.Builder
	inCode := false
	for i := 0; i < len(l); i++ {
		switch c := l[i]; {
		case c == '\\' && i+1 < len(l) && l[i+1] == '|':
			cur.WriteByte('|')
			i++
		case c == '`':
			inCode = !inCode
			cur.WriteByte(c)
		case c == '|' && !inCode:
			cells = append(cells, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	return append(cells, cur.String())
}

var emphasis = strings.NewReplacer("**", "", "__", "", "<br>", "\n", "<br/>", "\n", "<br />", "\n")

// cellText is a cell's text without Markdown marks, math made readable;
// code spans keep their text exactly (`__init__`). A <br> becomes a line
// break (models write lists in cells that way).
func cellText(c string) string {
	parts := strings.Split(strings.TrimSpace(c), "`")
	for i := 0; i < len(parts); i += 2 { // odd parts are code
		parts[i] = emphasis.Replace(ReadableMath(parts[i]))
	}
	lines := strings.Split(strings.Join(parts, ""), "\n")
	var keep []string
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// renderTable draws a table block as a table when every column fits whole
// in width, else as one record per row (first cell, then "Header: value"
// lines), so no word is ever broken. ok is false when block isn't a table.
func renderTable(block string, width int) (string, bool) {
	header, rows, ok := parseTable(block)
	if !ok {
		return "", false
	}
	avail := max(min(width, 120)-4, 20) // Glamour's margins
	t := table.New().
		Border(lipgloss.NormalBorder()).
		BorderTop(false).BorderBottom(false).BorderLeft(false).BorderRight(false).
		BorderHeader(true).BorderColumn(true).
		BorderStyle(dim).
		Headers(header...).
		Rows(rows...).
		StyleFunc(func(row, _ int) lipgloss.Style {
			s := lipgloss.NewStyle().Padding(0, 1)
			if row == table.HeaderRow {
				return s.Bold(true)
			}
			return s
		})
	drawn := t.String()
	if lipgloss.Width(drawn) <= avail {
		return indent(drawn, "  "), true
	}
	var b strings.Builder
	head := lipgloss.NewStyle().Bold(true)
	if len(rows) == 0 { // only a header: show it as a line
		return "  " + strings.ReplaceAll(ansi.Wordwrap(head.Render(strings.Join(header, " · ")), avail-2, ""), "\n", "\n  "), true
	}
	for r, row := range rows {
		if r > 0 {
			b.WriteString("\n")
		}
		first := ""
		if len(row) > 0 {
			first = row[0]
		}
		b.WriteString("  " + head.Render(first) + "\n")
		for c := 1; c < len(header); c++ {
			v := ""
			if c < len(row) {
				v = row[c]
			}
			if strings.Contains(v, "\n") { // a list: each item on its own line under the header
				b.WriteString("    " + dim.Render(header[c]+":") + "\n")
				for _, item := range strings.Split(v, "\n") {
					line := ansi.Wordwrap(item, avail-8, "")
					b.WriteString("      " + strings.ReplaceAll(line, "\n", "\n        ") + "\n")
				}
				continue
			}
			line := ansi.Wordwrap(dim.Render(header[c]+":")+" "+v, avail-6, "")
			b.WriteString("    " + strings.ReplaceAll(line, "\n", "\n      ") + "\n")
		}
	}
	return b.String(), true
}

func indent(s, pad string) string {
	return pad + strings.ReplaceAll(s, "\n", "\n"+pad)
}
