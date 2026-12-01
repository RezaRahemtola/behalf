package chain

import (
	"fmt"
	"strconv"
	"strings"
)

// Value is one realm return value as printed by the VM: `(<literal> <type>)`.
type Value struct {
	Literal string // raw literal; strings keep their Go quoting
	Type    string
}

// String returns the unquoted value for strings and the literal otherwise.
func (v Value) String() string {
	if v.Type == "string" {
		if s, err := strconv.Unquote(v.Literal); err == nil {
			return s
		}
	}
	return v.Literal
}

// ParseResults parses the VM's return-value output (tx Data or qeval), one
// `(<literal> <type>)` per line.
func ParseResults(out string) ([]Value, error) {
	var vals []Value
	rest := strings.TrimSpace(out)
	for rest != "" {
		if rest[0] != '(' {
			return nil, fmt.Errorf("parse results: unexpected %q", truncate(rest))
		}
		body := rest[1:]
		var lit string
		if strings.HasPrefix(body, `"`) {
			q, err := strconv.QuotedPrefix(body)
			if err != nil {
				return nil, fmt.Errorf("parse results: %w in %q", err, truncate(rest))
			}
			lit = q
			body = body[len(q):]
			if !strings.HasPrefix(body, " ") {
				return nil, fmt.Errorf("parse results: missing type in %q", truncate(rest))
			}
		} else {
			// Non-string literals hold no newline; the type is the last token.
			end := strings.IndexByte(body, '\n')
			if end < 0 {
				end = len(body)
			}
			line := strings.TrimRight(body[:end], " \r")
			if !strings.HasSuffix(line, ")") {
				return nil, fmt.Errorf("parse results: unterminated %q", truncate(rest))
			}
			line = line[:len(line)-1]
			sp := strings.LastIndexByte(line, ' ')
			if sp < 0 {
				return nil, fmt.Errorf("parse results: missing type in %q", truncate(rest))
			}
			vals = append(vals, Value{Literal: line[:sp], Type: line[sp+1:]})
			rest = strings.TrimSpace(body[end:])
			continue
		}
		end := strings.IndexByte(body, ')')
		if end < 0 {
			return nil, fmt.Errorf("parse results: unterminated %q", truncate(rest))
		}
		vals = append(vals, Value{Literal: lit, Type: strings.TrimSpace(body[:end])})
		rest = strings.TrimSpace(body[end+1:])
	}
	return vals, nil
}

// First returns the first parsed value's String(), or "" when there is none.
func First(out string) (string, error) {
	vals, err := ParseResults(out)
	if err != nil || len(vals) == 0 {
		return "", err
	}
	return vals[0].String(), nil
}

func truncate(s string) string {
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}
