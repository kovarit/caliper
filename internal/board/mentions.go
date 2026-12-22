package board

import "strings"

// ParseMentions extracts deduplicated @name mention targets in order of first
// appearance. It skips triple-backtick fenced blocks, inline backtick code
// spans, and email-like user@domain tokens. It recognizes lowercase/digit/'-'/'_'
// handles starting with a lowercase ASCII letter or digit, including "all".
func ParseMentions(text string) []string {
	stripped := stripCodeSpans(text)
	var out []string
	seen := make(map[string]struct{})

	for i := 0; i < len(stripped); i++ {
		if stripped[i] != '@' {
			continue
		}
		if i > 0 && isEmailPrevChar(stripped[i-1]) {
			continue
		}
		start := i + 1
		if start >= len(stripped) || !isHandleStart(stripped[start]) {
			continue
		}
		end := start + 1
		for end < len(stripped) && isHandleChar(stripped[end]) {
			end++
		}
		// Reject mixed-case identifiers like @fooBar so partial prefixes are never captured.
		if end < len(stripped) && stripped[end] >= 'A' && stripped[end] <= 'Z' {
			i = end - 1
			continue
		}
		name := stripped[start:end]
		if name == "all" || IsValidMemberName(name) {
			if _, ok := seen[name]; !ok {
				seen[name] = struct{}{}
				out = append(out, name)
			}
		}
		i = end - 1
	}
	return out
}

func isEmailPrevChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '.' || b == '_' || b == '%' || b == '+' || b == '-' || b == '@'
}

func isHandleStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func isHandleChar(b byte) bool {
	return isHandleStart(b) || b == '-' || b == '_'
}

// stripCodeSpans replaces fenced code blocks (>=3 backticks at start of line)
// and matched inline backtick spans with spaces while preserving boundaries.
func stripCodeSpans(text string) string {
	var b strings.Builder
	b.Grow(len(text))

	lines := strings.Split(text, "\n")
	inFence := false
	fenceLen := 0

	for idx, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		if inFence {
			if isClosingFence(line, fenceLen) {
				inFence = false
				fenceLen = 0
			}
			b.WriteByte('\n')
			continue
		}
		if n, ok := openingFenceLen(line); ok {
			inFence = true
			fenceLen = n
			b.WriteByte('\n')
			continue
		}
		writeWithoutInlineCode(&b, line)
		if idx < len(lines)-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func openingFenceLen(line string) (int, bool) {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	j := i
	for j < len(line) && line[j] == '`' {
		j++
	}
	n := j - i
	if n < 3 {
		return 0, false
	}
	// CommonMark rule: info strings on opening backtick fences cannot contain backticks,
	// so strings like ```@bob``` are treated as inline code spans instead.
	if strings.ContainsRune(line[j:], '`') {
		return 0, false
	}
	return n, true
}

func isClosingFence(line string, minLen int) bool {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	j := i
	for j < len(line) && line[j] == '`' {
		j++
	}
	if j-i < minLen {
		return false
	}
	return strings.Trim(line[j:], " \t") == ""
}

func writeWithoutInlineCode(b *strings.Builder, line string) {
	for i := 0; i < len(line); {
		if line[i] != '`' {
			b.WriteByte(line[i])
			i++
			continue
		}
		j := i
		for j < len(line) && line[j] == '`' {
			j++
		}
		tickLen := j - i
		closeStart := findClosingBackticks(line, j, tickLen)
		if closeStart < 0 {
			// Unmatched backticks are literal text per CommonMark.
			b.WriteString(line[i:j])
			i = j
			continue
		}
		// Emit a single space so tokens flanking a code span remain separated.
		b.WriteByte(' ')
		i = closeStart + tickLen
	}
}

func findClosingBackticks(line string, from, exactLen int) int {
	for i := from; i < len(line); {
		if line[i] != '`' {
			i++
			continue
		}
		j := i
		for j < len(line) && line[j] == '`' {
			j++
		}
		if j-i == exactLen {
			return i
		}
		i = j
	}
	return -1
}
