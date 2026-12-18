package harness

import (
	"regexp"
	"strings"
	"time"

	"github.com/lowaa/go-server-kit/clock"
)

// Some drivers give only the local wall time in their rejection. Longer
// Codex holds include a date with an ordinal day, Claude may omit the year.
var resetTime = regexp.MustCompile(`(?i)\b(?:try again at|resets) (?:([a-z]{3} \d{1,2})(?:st|nd|rd|th)?,? (?:(\d{4}) )?)?(\d{1,2})(:\d{2})? ?(am|pm)\b`)

// FailedLimit is the full window for a rejected turn without a structured
// limit report. An unrecognised reset leaves the hold's duration to the owner.
func FailedLimit(text string, clk clock.Clock) *Limit {
	l := &Limit{Window: "turn", UsedPercent: 100}
	m := resetTime.FindStringSubmatch(text)
	if m == nil {
		return l
	}
	if clk == nil {
		clk = clock.Real{}
	}
	now := clk.Now().Local()
	if m[4] == "" {
		m[4] = ":00"
	}
	date := m[1]
	if date == "" {
		date = now.Format("Jan 2")
	}
	year := m[2]
	if year == "" {
		year = now.Format("2006")
	}
	at, err := time.ParseInLocation("Jan 2 2006 3:04PM", date+" "+year+" "+m[3]+m[4]+strings.ToUpper(m[5]), now.Location())
	if err != nil {
		return l
	}
	if at.Before(now.Truncate(time.Minute)) && m[2] == "" {
		if m[1] == "" {
			at = at.AddDate(0, 0, 1)
		} else {
			at = at.AddDate(1, 0, 0)
		}
	}
	l.ResetsAt = at.UTC()
	return l
}
