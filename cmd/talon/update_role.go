package main

import "strings"

// splitCommandLine is a small quote-aware splitter used only to find the
// role/port flags of a running Talon process. It follows Windows' basic double
// quote rules and is more than enough for command lines Talon writes itself.
func splitCommandLine(s string) []string {
	var out []string
	var b strings.Builder
	quoted := false
	flush := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			quoted = !quoted
		case c == '\\' && i+1 < len(s) && s[i+1] == '"':
			b.WriteByte('"')
			i++
		case c == ' ' && !quoted:
			flush()
		default:
			b.WriteByte(c)
		}
	}
	flush()
	return out
}

// detectTalonRole returns "hub" or "node" from a Talon command line, or "" for
// a talon-ui/unknown process.
func detectTalonRole(commandLine string) string {
	lower := strings.ToLower(commandLine)
	switch {
	case strings.Contains(lower, "run-hub.ps1"):
		return "hub"
	case strings.Contains(lower, "run-node.ps1"):
		return "node"
	}
	fields := splitCommandLine(commandLine)
	for i := 1; i < len(fields); i++ {
		field := strings.ToLower(strings.TrimSpace(fields[i]))
		switch field {
		case "hub", "node":
			return field
		case "--role", "--mode":
			if i+1 < len(fields) {
				role := strings.ToLower(strings.TrimSpace(fields[i+1]))
				if role == "hub" || role == "node" {
					return role
				}
			}
		}
		if strings.HasPrefix(field, "--role=") || strings.HasPrefix(field, "--mode=") {
			_, value, _ := strings.Cut(field, "=")
			if value == "hub" || value == "node" {
				return value
			}
		}
	}
	return ""
}

func hubPortFromCommandLine(commandLine string) string {
	fields := splitCommandLine(commandLine)
	for i := 0; i < len(fields); i++ {
		field := strings.TrimSpace(fields[i])
		if field == "--port" && i+1 < len(fields) {
			return strings.TrimSpace(fields[i+1])
		}
		if strings.HasPrefix(field, "--port=") {
			_, value, _ := strings.Cut(field, "=")
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func appendRole(roles []string, role string) []string {
	if role != "node" && role != "hub" {
		return roles
	}
	for _, existing := range roles {
		if existing == role {
			return roles
		}
	}
	return append(roles, role)
}
