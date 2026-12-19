package normalize

import (
	"strings"
)

func isIdentByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') ||
		(b >= 'a' && b <= 'z') ||
		(b >= '0' && b <= '9') ||
		b == '_' || b == '$' || b == '#'
}

// NormalizeSourceText normalizes line endings, trims trailing whitespace and outer blank lines,
// optionally collapses internal whitespace runs, and replaces mapped actual owner identifiers
// (where actual != logical) on identifier boundaries while skipping single-quoted SQL literals.
func NormalizeSourceText(raw string, ownerAliases map[string]string, replaceOwners bool, collapseWhitespace bool) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	start := 0
	for start < len(lines) && lines[start] == "" {
		start++
	}
	end := len(lines)
	for end > start && lines[end-1] == "" {
		end--
	}
	s = strings.Join(lines[start:end], "\n")

	if replaceOwners && len(ownerAliases) > 0 {
		s = replaceOwnerIdentifiers(s, ownerAliases)
	}

	if collapseWhitespace {
		fields := strings.Fields(s)
		s = strings.Join(fields, " ")
	}
	return s
}

func qQuoteClosingDelim(open byte) byte {
	switch open {
	case '[':
		return ']'
	case '{':
		return '}'
	case '(':
		return ')'
	case '<':
		return '>'
	default:
		return open
	}
}

func rewriteIdentsInSpan(b *strings.Builder, span string, upperMap map[string]string) {
	n := len(span)
	i := 0
	for i < n {
		if isIdentByte(span[i]) {
			start := i
			for i < n && isIdentByte(span[i]) {
				i++
			}
			tok := span[start:i]
			if repl, ok := upperMap[strings.ToUpper(tok)]; ok {
				b.WriteString(repl)
			} else {
				b.WriteString(tok)
			}
			continue
		}
		b.WriteByte(span[i])
		i++
	}
}

func replaceOwnerIdentifiers(s string, ownerAliases map[string]string) string {
	// Only map entries where actual != logical.
	upperMap := make(map[string]string)
	for actual, logical := range ownerAliases {
		ua := strings.ToUpper(strings.TrimSpace(actual))
		ul := strings.ToUpper(strings.TrimSpace(logical))
		if ua != "" && ul != "" && ua != ul {
			upperMap[ua] = "{{OWNER:" + ul + "}}"
		}
	}
	if len(upperMap) == 0 {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	i := 0
	for i < n {
		// 1. Line comment (--...\n): ignore apostrophes inside comments, still rewrite owner identifiers.
		if s[i] == '-' && i+1 < n && s[i+1] == '-' {
			start := i
			for i < n && s[i] != '\n' {
				i++
			}
			rewriteIdentsInSpan(&b, s[start:i], upperMap)
			continue
		}

		// 2. Block comment (/*...*/): ignore apostrophes inside comments, still rewrite owner identifiers.
		if s[i] == '/' && i+1 < n && s[i+1] == '*' {
			start := i
			i += 2
			for i+1 < n && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			rewriteIdentsInSpan(&b, s[start:i], upperMap)
			continue
		}

		// 3. Oracle alternative quoting literal: q'<delim>...<closing_delim>' (skip verbatim).
		if (s[i] == 'q' || s[i] == 'Q') && i+2 < n && s[i+1] == '\'' && (i == 0 || !isIdentByte(s[i-1])) {
			start := i
			closeDelim := qQuoteClosingDelim(s[i+2])
			i += 3
			for i+1 < n && !(s[i] == closeDelim && s[i+1] == '\'') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			b.WriteString(s[start:i])
			continue
		}

		// 4. Single-quoted SQL string literal ('...' with '' escapes): skip verbatim.
		if s[i] == '\'' {
			b.WriteByte(s[i])
			i++
			for i < n {
				b.WriteByte(s[i])
				if s[i] == '\'' {
					if i+1 < n && s[i+1] == '\'' {
						b.WriteByte(s[i+1])
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}

		// 5. Identifier token bounded by non-identifier bytes.
		if isIdentByte(s[i]) {
			start := i
			for i < n && isIdentByte(s[i]) {
				i++
			}
			tok := s[start:i]
			if repl, ok := upperMap[strings.ToUpper(tok)]; ok {
				b.WriteString(repl)
			} else {
				b.WriteString(tok)
			}
			continue
		}

		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
