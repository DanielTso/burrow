package code

import (
	"path"
	"strings"

	"burrow/internal/chat"
	"burrow/internal/dmr"
)

// SystemPrompt is the same bytes on every request, so llama.cpp can keep it
// cached. Never put dates, paths or names in it.
const SystemPrompt = `You fix code. The user gives you one or more files and a task. Make the smallest edit that does the task. Do not touch unrelated code, rename things, or reformat.

Reply with edit blocks in exactly this format:

path/of/the/file
<<<<<<< SEARCH
lines copied exactly from the file
=======
the new lines
>>>>>>> REPLACE

Rules:
- The path line is one of the paths you were given, exactly as written.
- SEARCH lines must be copied character for character from the file, including indentation. Include enough lines that they match only one place.
- Use one block per change. Keep each block short: the changed lines plus a line or two around them.
- An empty SEARCH replaces the whole file. Use it only to rewrite a very small file.
- Reply with the blocks and at most one short line of explanation. No other text.

Example:

pkg/example.go
<<<<<<< SEARCH
	if n > 0 {
=======
	if n >= 0 {
>>>>>>> REPLACE
`

// File is one file sent to the model.
type File struct{ Path, Content string }

func fence(content string) string {
	f := "```"
	for strings.Contains(content, f) {
		f += "`"
	}
	return f
}

// UserMessage puts the files first and the task last, with no line numbers.
func UserMessage(files []File, task string) string {
	var b strings.Builder
	for _, f := range files {
		fc := fence(f.Content)
		b.WriteString(f.Path + "\n" + fc + strings.TrimPrefix(path.Ext(f.Path), ".") + "\n")
		b.WriteString(f.Content)
		if !strings.HasSuffix(f.Content, "\n") {
			b.WriteString("\n")
		}
		b.WriteString(fc + "\n\n")
	}
	b.WriteString("Task: " + task)
	return b.String()
}

// MissMessage tells the model which blocks didn't match and what is there.
func MissMessage(misses []Miss) string {
	var b strings.Builder
	b.WriteString("These edits could not be applied:\n\n")
	for _, m := range misses {
		b.WriteString(m.Block.Path + ": " + m.Reason + "\nYour SEARCH was:\n```\n" + m.Block.Search)
		if !strings.HasSuffix(m.Block.Search, "\n") {
			b.WriteString("\n")
		}
		b.WriteString("```\n")
		if m.Closest != "" {
			b.WriteString("The closest lines in the file are:\n```\n" + m.Closest + "\n```\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("Reply with corrected blocks for these only.")
	return b.String()
}

const NoBlocksMessage = "Reply only with SEARCH/REPLACE blocks in the format shown.\n\n" +
	"path/of/the/file\n<<<<<<< SEARCH\nlines copied exactly from the file\n=======\nthe new lines\n>>>>>>> REPLACE"

// RepairMessage reports a failed check after an applied edit.
func RepairMessage(checkOutput string) string {
	fc := fence(checkOutput)
	return "Your edit was applied. The check failed:\n" + fc + "\n" + strings.TrimRight(checkOutput, "\n") + "\n" + fc +
		"\nFix it with SEARCH/REPLACE blocks against the files above."
}

// TrimCheckOutput keeps the end of the output: the last 60 lines, then the
// last 4,500 characters (~1,500 tokens).
func TrimCheckOutput(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > 60 {
		lines = lines[len(lines)-60:]
	}
	out := strings.Join(lines, "\n")
	if len(out) > 4500 {
		out = out[len(out)-4500:]
	}
	return out
}

// Request is every /code request: least thinking, low temperature, a short reply.
func Request(model string, msgs []dmr.Message) dmr.ChatRequest {
	t := 0.2
	return dmr.ChatRequest{
		Model:              model,
		Messages:           append([]dmr.Message{{Role: "system", Content: SystemPrompt}}, msgs...),
		MaxTokens:          replyTokens,
		Temperature:        &t,
		ChatTemplateKwargs: chat.LeastThinking(),
	}
}
