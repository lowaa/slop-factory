package reads

import (
	"net/url"
	"regexp"
	"strings"
)

// Drop the whole line rather than guessing the end of a quoted value.
// The long URL-safe pattern includes unlabelled agent tokens.
var sensitive = regexp.MustCompile(`(?im)` + strings.Join([]string{
	`^\s*(?:export\s+)?[A-Z_][A-Z0-9_]*=`,
	`["']?(?:env|environ|environment|argv|launch|command|cwd)["']?\s*[:=]`,
	`SLOP_BOT_|authorization|set-cookie|cookie:|bearer\s`,
	`(?:token|secret|password|passwd|api[_-]?key|access[_-]?key|credential|private[_-]?key)["'\s]*[:=\s]`,
	`(?:gh[pousr]_|github_pat_|sk-|xox[baprs]-|AKIA)[\w-]{8,}`,
	`[a-z][a-z0-9+.\-]*://[^/\s]+@`, `[a-z0-9_\-]{43,}`, `/(home|users)/[^/\s]+/`,
}, "|"))

const hidden = "[redacted]"

func display(s string) string { return Display(s) }

func Display(s string) string {
	if strings.Contains(s, "# Working under slop-bot") || strings.Contains(s, "PRIVATE KEY-----") {
		return hidden
	}
	if !sensitive.MatchString(s) {
		return strings.ToValidUTF8(s, "�")
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if sensitive.MatchString(line) {
			lines[i] = hidden
		}
	}
	return strings.ToValidUTF8(strings.Join(lines, "\n"), "�")
}

func labels(values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = display(v)
	}
	return out
}

func reviewURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || sensitive.MatchString(u.Path) {
		return ""
	}
	u.RawQuery, u.Fragment, u.ForceQuery = "", "", false
	return u.String()
}
