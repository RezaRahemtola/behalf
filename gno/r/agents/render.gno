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
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "\r", " ")
}

func Render(path string) string {
	if path == "" {
		return renderList()
	}
	const suffix = "/registration.json"
	if strings.HasSuffix(path, suffix) {
		if a := get(strings.TrimSuffix(path, suffix)); a != nil {
			return registration(a)
		}
		return "agent not found"
	}
	if a := get(path); a != nil {
		return profile(a)
	}
	return "agent not found"
}

func renderList() string {
	var b strings.Builder
	b.WriteString("# Agents\n\n| id | name | actions | volume (ugnot) | refusals |\n|---|---|---|---|---|\n")
	agents.Iterate("", "", func(k string, v any) bool {
		a := v.(*agent)
		b.WriteString("| [" + cell(a.id) + "](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0:" + a.id + ") | " +
			cell(a.name) + " | " + strconv.Itoa(a.actions) + " | " +
			strconv.FormatInt(a.volume, 10) + " | " + strconv.Itoa(a.denied) + " |\n")
		return false
	})
	return b.String()
}

func profile(a *agent) string {
	var b strings.Builder
	name := a.name
	if name == "" {
		name = a.id
	}
	b.WriteString("# " + cell(name) + "\n\n")
	b.WriteString("- id: `" + a.id + "`\n")
	if a.registered {
		b.WriteString("- repoAtSha: `" + a.repo + "`\n- card: " + cell(a.card) + "\n")
		b.WriteString("- resets: " + strconv.Itoa(a.resets) + "\n")
	} else {
		b.WriteString("- unregistered\n")
	}
	b.WriteString("\n```json\n" + Stats(a.id) + "\n```\n")
	return b.String()
}

func registration(a *agent) string {
	var b strings.Builder
	b.WriteString(`{"type":"https://eips.ethereum.org/EIPS/eip-8004#registration-v1","name":` + quote(a.name))
	b.WriteString(`,"description":` + quote("Behalf agent "+a.id+" built from "+a.repo))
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
