package repl

import (
	"fmt"
	"testing"

	"github.com/ergochat/readline"
)

func TestGhostText(t *testing.T) {
	cases := []struct {
		in   string
		room int
		want string
	}{
		{"/sea", 80, "rch  find words in past chats"},
		{"/se", 80, "ssions  list past chats"},  // older wins the tie
		{"/m", 80, "  model · models · memory"}, // ambiguous: the candidates
		{"/model", 80, "  switch model (picker if no name)"},
		{"/sea", 5, "rch"}, // help dropped
		{"/sea", 2, ""},    // nothing fits
		{"/m", 5, ""},      // candidates don't fit
		{"/search ", 80, ""}, {"hello", 80, ""}, {"/zzz", 80, ""}, {"/", 80, ""}, {"", 80, ""},
	}
	for _, c := range cases {
		r := []rune(c.in)
		got := ghostText(r, len(r), c.room)
		require(t, got == c.want, c.in, got)
	}
	require(t, ghostText([]rune("/sea"), 2, 80) == "", "cursor not at end")
}

// The hint is drawn after the line and the cursor moves back over it; every
// paint clears to the end of the line first, which is what wipes the hint
// when Enter takes readline's append-only path.
func TestGhostPainter(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{}, "ai/smollm2")
	a.Term.Rich = true
	got := string(a.ghostPainter([]rune("/sea"), 4))
	// The hint uses burrow's dim colour, not SGR 2 (faint), which some
	// consoles ignore (Final review M1).
	want := "\x1b[0K/sea" + a.Term.Dim("rch  find words in past chats") + "\x1b[29D"
	require(t, got == want, fmt.Sprintf("%q", got))
	require(t, string(a.ghostPainter([]rune("\n"), 1)) == "\x1b[0K\n", "Enter clears the hint")
}

func TestGhostListener(t *testing.T) {
	l := ghostListener()
	_, _, redraw := l([]rune("hello"), 5, 'o')
	require(t, !redraw, "plain text never forces a redraw")
	_, _, redraw = l([]rune("/se"), 3, 'e')
	require(t, redraw, "a hint is drawn with a full redraw")
	_, _, redraw = l([]rune("/se "), 4, ' ')
	require(t, redraw, "the hint that was shown is cleared")
	line, pos, ok := l([]rune("/sea"), 4, readline.CharForward)
	require(t, ok && string(line) == "/search" && pos == 7, "Right arrow accepts", string(line), pos)
	line, _, _ = l([]rune("/m"), 2, readline.CharForward)
	require(t, string(line) == "/m", "nothing to accept when ambiguous", string(line))
}
