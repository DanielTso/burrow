package ui

import "strings"

// isFence reports whether line opens or closes a fenced code block:
// ``` or ~~~ after at most 3 spaces of indentation.
func isFence(line string) bool {
	l := strings.TrimRight(line, "\n")
	trimmed := strings.TrimLeft(l, " ")
	if len(l)-len(trimmed) > 3 {
		return false
	}
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

// SplitBlocks cuts complete Markdown blocks off the front of buf.
// A block ends at a blank line outside a code fence, or at the line that
// closes a fence. Only complete lines are considered; the unfinished block
// (plus any partial last line) comes back as rest.
//
// inFence is the fence state at the start of buf. Because blocks only ever
// end outside a fence, rest always starts outside one, so the returned
// state is the one to pass back in with rest on the next call.
func SplitBlocks(buf string, inFence bool) (done []string, rest string, outFence bool) {
	var cur strings.Builder
	start := 0
	for {
		i := strings.IndexByte(buf[start:], '\n')
		if i < 0 {
			break
		}
		line := buf[start : start+i+1]
		start += i + 1
		cur.WriteString(line)
		switch {
		case isFence(line):
			if inFence {
				inFence = false
				done = append(done, cur.String())
				cur.Reset()
			} else {
				inFence = true
			}
		case inFence:
		case strings.TrimSpace(line) == "":
			if strings.TrimSpace(cur.String()) != "" {
				done = append(done, cur.String())
				cur.Reset()
			}
		}
	}
	// rest begins at the start of an unfinished block, which is outside a fence.
	return done, cur.String() + buf[start:], false
}
