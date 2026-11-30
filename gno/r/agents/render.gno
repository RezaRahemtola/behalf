package agents

import (
	"strconv"
	"strings"
)

const hexDigits = "0123456789abcdef"

func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			b.WriteString(`\"`)
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '\t':
			b.WriteString(`\t`)
		case c < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0xf])
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func cell(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '|', '[', ']', '(', ')', '<', '>', '`', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '\n', '\r':
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

const pageSize = 20

func Render(path string) string {
	page := 1
	if i := strings.Index(path, "?"); i >= 0 {
		q := path[i+1:]
		path = path[:i]
		if strings.HasPrefix(q, "page=") {
			if n, err := strconv.Atoi(q[5:]); err == nil && n > 1 {
				page = n
			}
		}
	}
	if path == "" {
		return renderList(page)
	}
	const suffix = "/registration.json"
	if strings.HasSuffix(path, suffix) {
		if a := get(strings.TrimSuffix(path, suffix)); a != nil {
			return registration(strings.TrimSuffix(path, suffix), a)
		}
		return "agent not found"
	}
	if a := get(path); a != nil {
		return profile(path, a)
	}
	return "agent not found"
}

func renderList(page int) string {
	var b strings.Builder
	b.WriteString("# Agents\n\n| id | name | actions | volume (ugnot) | refusals |\n|---|---|---|---|---|\n")
	skip := (page - 1) * pageSize
	shown, more := 0, false
	agents.Iterate("", "", func(k string, v any) bool {
		if skip > 0 {
			skip--
			return false
		}
		if shown == pageSize {
			more = true
			return true
		}
		shown++
		a := v.(*agent)
		b.WriteString("| " + cell(k) + " | " + cell(a.name) + " | " + strconv.Itoa(a.actions) + " | " +
			strconv.FormatInt(a.volume, 10) + " | " + strconv.Itoa(a.denied) + " |\n")
		return false
	})
	if more {
		b.WriteString("\n[next page](?page=" + strconv.Itoa(page+1) + ")\n")
	}
	return b.String()
}

func profile(id string, a *agent) string {
	var b strings.Builder
	name := a.name
	if name == "" {
		name = id
	}
	b.WriteString("# " + cell(name) + "\n\n")
	b.WriteString("- id: `" + id + "`\n")
	if a.repo != "" {
		b.WriteString("- repoAtSha: `" + a.repo + "`\n- card: " + cell(a.card) + "\n")
		b.WriteString("- resets: " + strconv.Itoa(a.resets) + "\n")
	} else {
		b.WriteString("- unregistered\n")
	}
	b.WriteString("\n```json\n" + Stats(id) + "\n```\n")
	return b.String()
}

func registration(id string, a *agent) string {
	var b strings.Builder
	b.WriteString(`{"type":"https://eips.ethereum.org/EIPS/eip-8004#registration-v1","name":` + quote(a.name))
	b.WriteString(`,"description":` + quote("Behalf agent "+id+" built from "+a.repo))
	b.WriteString(`,"services":[`)
	for i, s := range parseServices(a.services) {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"name":` + quote(s.name) + `,"endpoint":` + quote(s.endpoint) + "}")
	}
	b.WriteString(`],"x402Support":true,"active":true,"registrations":[]}`)
	return b.String()
}
