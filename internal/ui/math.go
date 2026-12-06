package ui

import (
	"strings"
	"unicode"
)

// ReadableMath turns the LaTeX math models write (\(…\), \[…\], $$…$$ and
// $…$) into plain Unicode a terminal can show: \times → ×, \frac{a}{b} →
// a/b, x^2 → x², \alpha → α. Code blocks and `code spans` are left alone,
// and so are dollar amounts ("$5 and $10").
func ReadableMath(md string) string {
	var out, run []string
	fence := ""                        // the open fence ("```" or "~~~"), "" outside one
	indented, prevBlank := false, true // inside an indented code block
	flush := func() {
		if len(run) > 0 {
			out = append(out, strings.Split(mathText(strings.Join(run, "\n")), "\n")...)
			run = nil
		}
	}
	for _, l := range strings.Split(md, "\n") {
		blank := strings.TrimSpace(l) == ""
		switch {
		case fence != "":
			out = append(out, l)
			if m := fenceMark(l); m != "" && strings.HasPrefix(m, fence) && len(m) >= len(fence) {
				fence = ""
			}
		case fenceMark(l) != "":
			flush()
			out = append(out, l)
			fence = fenceMark(l)
		case !blank && (strings.HasPrefix(l, "    ") || strings.HasPrefix(l, "\t")) && (prevBlank || indented):
			flush()
			out = append(out, l) // indented code
			indented = true
		default:
			if !blank {
				indented = false
			}
			run = append(run, l)
		}
		prevBlank = blank
	}
	flush()
	return strings.Join(out, "\n")
}

// fenceMark is the run of ` or ~ that opens or closes a fence on l, or "".
func fenceMark(l string) string {
	if !isFence(l) {
		return ""
	}
	t := strings.TrimLeft(l, " ")
	n := 0
	for n < len(t) && t[n] == t[0] {
		n++
	}
	return t[:n]
}

// mathText converts the math in prose, skipping `code spans`.
func mathText(s string) string {
	parts := strings.Split(s, "`")
	for i := 0; i < len(parts); i += 2 { // odd parts are inside backticks
		parts[i] = mathSpans(parts[i])
	}
	return strings.Join(parts, "`")
}

// mathSpans finds the delimited math in s and converts each piece.
func mathSpans(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		rest := s[i:]
		open, close := "", ""
		switch {
		case strings.HasPrefix(rest, "$$"):
			open, close = "$$", "$$"
		case strings.HasPrefix(rest, `\[`):
			open, close = `\[`, `\]`
		case strings.HasPrefix(rest, `\(`):
			open, close = `\(`, `\)`
		case rest[0] == '$':
			if inner, n, ok := dollarMath(rest); ok {
				b.WriteString(squash(latex(inner)))
				i += n
				continue
			}
		}
		if open != "" {
			if end := strings.Index(rest[len(open):], close); end >= 0 {
				inner := rest[len(open) : len(open)+end]
				if open != "$$" && !strings.ContainsAny(inner, `\^_{`) {
					// \[1\] is a Markdown-escaped citation, not math: keep the brackets
					b.WriteString(open[1:] + inner + close[1:])
					i += len(open) + end + len(close)
					continue
				}
				b.WriteString(squash(latex(inner)))
				i += len(open) + end + len(close)
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// squash collapses runs of spaces: models write "A \;=\; b", spacing
// commands and real spaces both.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// dollarMath reads $…$ at the start of s when it looks like math, not
// money: no space just inside the dollars, on one line, and either a LaTeX
// mark (\ ^ _ {) or a single letter.
func dollarMath(s string) (inner string, n int, ok bool) {
	end := strings.IndexByte(s[1:], '$')
	if end <= 0 {
		return "", 0, false
	}
	inner = s[1 : 1+end]
	after := s[2+end:]
	switch {
	case strings.ContainsRune(inner, '\n'),
		unicode.IsSpace(rune(inner[0])), unicode.IsSpace(rune(inner[len(inner)-1])),
		len(after) > 0 && after[0] >= '0' && after[0] <= '9':
		return "", 0, false
	}
	single := len(inner) == 1 && unicode.IsLetter(rune(inner[0]))
	if !single && !strings.ContainsAny(inner, `\^_{`) {
		return "", 0, false
	}
	return inner, 2 + end, true
}

// latex converts one piece of LaTeX math to plain text.
func latex(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\':
			j := i + 1
			for j < len(s) && isASCIILetter(s[j]) {
				j++
			}
			if j == i+1 { // an escaped symbol: \, \% \{ \\
				if j < len(s) {
					b.WriteString(escaped(s[j]))
					j++
				}
				i = j
				continue
			}
			name := s[i+1 : j]
			i = j
			switch name {
			case "frac", "dfrac", "tfrac":
				num, k := group(s, i)
				den, k2 := group(s, k)
				i = k2
				b.WriteString(paren(latex(num)) + "/" + paren(latex(den)))
			case "sqrt":
				index := ""
				if i < len(s) && s[i] == '[' {
					if end := strings.IndexByte(s[i:], ']'); end > 0 {
						index, i = latex(s[i+1:i+end]), i+end+1
					}
				}
				arg, k := group(s, i)
				i = k
				if sup, ok := script(index, superscripts); ok {
					b.WriteString(sup)
				}
				b.WriteString("√" + paren(latex(arg)))
			case "text", "textrm", "textbf", "textit", "mathrm", "mathbf", "mathit", "mathsf", "mathtt",
				"mathbb", "mathcal", "operatorname", "boxed", "hat", "bar", "overline", "underline", "vec", "tilde", "dot":
				arg, k := group(s, i)
				i = k
				b.WriteString(latex(arg))
			case "begin", "end":
				_, k := group(s, i)
				i = k
			case "left", "right", "displaystyle", "textstyle", "limits", "nolimits", "big", "Big", "bigg", "Bigg":
			default:
				if sym, ok := symbols[name]; ok {
					b.WriteString(sym)
				} else {
					b.WriteString(name)
					if i < len(s) && s[i] == '{' {
						b.WriteByte(' ')
					}
				}
			}
		case c == '^' || c == '_':
			arg, k := group(s, i+1)
			i = k
			if c == '^' && (arg == `\circ` || arg == `{\circ}`) {
				b.WriteString("°")
				continue
			}
			table := subscripts
			if c == '^' {
				table = superscripts
			}
			conv := latex(arg)
			if conv == "" {
				b.WriteByte(c)
				continue
			}
			if r, ok := script(conv, table); ok {
				b.WriteString(r)
			} else if len([]rune(conv)) == 1 {
				b.WriteString(string(c) + conv)
			} else {
				b.WriteString(string(c) + "(" + conv + ")")
			}
		case c == '{' || c == '}' || c == '&':
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// group reads one argument at s[i:]: a {…} group (nested braces allowed),
// a \command, or one character. It returns the argument and where it ends.
func group(s string, i int) (string, int) {
	for i < len(s) && s[i] == ' ' {
		i++
	}
	if i >= len(s) {
		return "", i
	}
	switch s[i] {
	case '{':
		depth := 0
		for j := i; j < len(s); j++ {
			switch s[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return s[i+1 : j], j + 1
				}
			}
		}
		return s[i+1:], len(s)
	case '\\':
		j := i + 1
		for j < len(s) && isASCIILetter(s[j]) {
			j++
		}
		if j == i+1 && j < len(s) {
			j++
		}
		return s[i:j], j
	}
	_, size := firstRune(s[i:])
	return s[i : i+size], i + size
}

func firstRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}

// paren wraps x in brackets when it has more than one term.
func paren(x string) string {
	if len([]rune(x)) > 1 && strings.ContainsAny(x, " +-*/·×÷") {
		return "(" + x + ")"
	}
	return x
}

// script writes s with the characters of table, if all of them have one.
func script(s string, table map[rune]rune) (string, bool) {
	if s == "" {
		return "", false
	}
	var b strings.Builder
	for _, r := range s {
		t, ok := table[r]
		if !ok {
			return "", false
		}
		b.WriteRune(t)
	}
	return b.String(), true
}

func escaped(c byte) string {
	switch c {
	case ',', ';', ':', ' ', '\\':
		return " "
	case '!':
		return ""
	}
	return string(c)
}

var superscripts = map[rune]rune{
	'0': '⁰', '1': '¹', '2': '²', '3': '³', '4': '⁴', '5': '⁵', '6': '⁶', '7': '⁷', '8': '⁸', '9': '⁹',
	'+': '⁺', '-': '⁻', '=': '⁼', '(': '⁽', ')': '⁾', 'n': 'ⁿ', 'i': 'ⁱ', 'x': 'ˣ', 'T': 'ᵀ',
}

var subscripts = map[rune]rune{
	'0': '₀', '1': '₁', '2': '₂', '3': '₃', '4': '₄', '5': '₅', '6': '₆', '7': '₇', '8': '₈', '9': '₉',
	'+': '₊', '-': '₋', '=': '₌', '(': '₍', ')': '₎', 'i': 'ᵢ', 'a': 'ₐ', 'e': 'ₑ', 'o': 'ₒ', 'x': 'ₓ', 'n': 'ₙ', 'k': 'ₖ',
}

var symbols = map[string]string{
	"times": "×", "div": "÷", "cdot": "·", "cdotp": "·", "pm": "±", "mp": "∓", "ast": "*",
	"le": "≤", "leq": "≤", "ge": "≥", "geq": "≥", "neq": "≠", "ne": "≠", "approx": "≈", "sim": "∼", "simeq": "≃",
	"equiv": "≡", "propto": "∝", "ll": "≪", "gg": "≫",
	"infty": "∞", "to": "→", "rightarrow": "→", "leftarrow": "←", "Rightarrow": "⇒", "Leftarrow": "⇐",
	"leftrightarrow": "↔", "Leftrightarrow": "⇔", "iff": "⇔", "implies": "⇒", "mapsto": "↦",
	"in": "∈", "notin": "∉", "ni": "∋", "subset": "⊂", "subseteq": "⊆", "supset": "⊃", "supseteq": "⊇",
	"cup": "∪", "cap": "∩", "emptyset": "∅", "varnothing": "∅", "forall": "∀", "exists": "∃",
	"neg": "¬", "lnot": "¬", "land": "∧", "wedge": "∧", "lor": "∨", "vee": "∨", "oplus": "⊕", "otimes": "⊗",
	"sum": "∑", "prod": "∏", "int": "∫", "oint": "∮", "partial": "∂", "nabla": "∇",
	"circ": "∘", "degree": "°", "angle": "∠", "perp": "⊥", "parallel": "∥",
	"ldots": "…", "cdots": "⋯", "dots": "…", "vdots": "⋮",
	"lfloor": "⌊", "rfloor": "⌋", "lceil": "⌈", "rceil": "⌉", "langle": "⟨", "rangle": "⟩",
	"mid": "|", "vert": "|", "Vert": "‖", "quad": "  ", "qquad": "    ",
	"log": "log", "ln": "ln", "exp": "exp", "sin": "sin", "cos": "cos", "tan": "tan", "max": "max", "min": "min", "lim": "lim",
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ε", "varepsilon": "ε", "zeta": "ζ",
	"eta": "η", "theta": "θ", "vartheta": "ϑ", "iota": "ι", "kappa": "κ", "lambda": "λ", "mu": "μ", "nu": "ν",
	"xi": "ξ", "pi": "π", "rho": "ρ", "sigma": "σ", "tau": "τ", "upsilon": "υ", "phi": "φ", "varphi": "φ",
	"chi": "χ", "psi": "ψ", "omega": "ω",
	"Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ", "Xi": "Ξ", "Pi": "Π", "Sigma": "Σ",
	"Phi": "Φ", "Psi": "Ψ", "Omega": "Ω",
}
