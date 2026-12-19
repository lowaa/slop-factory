package config

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"strings"
	"text/template"
	"time"
)

//go:embed audit.md.tmpl
var auditBrief string

type Audit struct {
	MaxPaydownTickets *int `yaml:"max_paydown_tickets"`
}

func (a *Audit) Limit() int {
	if a.MaxPaydownTickets == nil {
		return 5
	}
	return *a.MaxPaydownTickets
}

type AuditData struct {
	DebtEnabled                 bool
	Repo, Base, Head            string
	LastAudit                   time.Time
	OpenDebt, MaxPaydownTickets int
}

type Trigger struct {
	Name   string          `yaml:"name"`
	When   ChangeThreshold `yaml:"when"`
	Ticket TicketTemplate  `yaml:"ticket"`
}

type ChangeThreshold struct {
	MergedPRs    int      `yaml:"merged_prs"`
	ChangedLines int      `yaml:"changed_lines"`
	MinGap       Duration `yaml:"min_gap"`
}

type TicketTemplate struct {
	Title      string `yaml:"title"`
	Template   string `yaml:"template"`
	BodyFile   string `yaml:"body_file"`
	Background bool   `yaml:"background"`
}

func (r *Repo) validateTriggers(v *validation, i int) {
	if r.Audit.Limit() < 0 {
		v.add("repos[%d].audit.max_paydown_tickets: must not be negative", i)
	}
	seen := map[string]bool{}
	for j, t := range r.Triggers {
		key := fmt.Sprintf("repos[%d].triggers[%d]", i, j)
		if err := CheckRepoName(t.Name); err != nil {
			v.add("%s.name: %v", key, err)
		}
		if seen[t.Name] {
			v.add("%s.name: %q is listed twice", key, t.Name)
		}
		seen[t.Name] = true
		w := t.When
		if w.MergedPRs < 0 || w.ChangedLines < 0 || (w.MergedPRs == 0 && w.ChangedLines == 0) {
			v.add("%s.when: set a positive merged_prs or changed_lines and no negative thresholds", key)
		}
		if w.MinGap < 0 {
			v.add("%s.when.min_gap: must not be negative", key)
		}
		t.Ticket.validate(v, key)
	}
}

func (t *TicketTemplate) validate(v *validation, key string) {
	if t.Template == "audit" {
		return
	}
	if t.Template != "" || t.BodyFile == "" {
		v.add("%s.ticket: choose template: audit or a body_file", key)
	}
	if strings.TrimSpace(t.Title) == "" {
		v.add("%s.ticket.title: required with body_file", key)
	}
}

func (t *TicketTemplate) Body(data *AuditData) (string, error) {
	source := auditBrief
	if t.BodyFile != "" {
		if err := readableFile(t.BodyFile); err != nil {
			return "", err
		}
		b, err := os.ReadFile(t.BodyFile) // #nosec G304 -- the user's configured ticket template
		if err != nil || t.Template != "audit" {
			return string(b), err
		}
		source = string(b)
	}
	tmpl, err := template.New("audit").Parse(source)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	if strings.TrimSpace(buf.String()) == "" {
		return "", fmt.Errorf("empty audit brief")
	}
	return buf.String(), nil
}
