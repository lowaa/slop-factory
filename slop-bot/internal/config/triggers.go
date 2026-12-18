package config

import (
	"fmt"
	"os"
	"strings"
)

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
	if t.Template == "audit" && t.BodyFile == "" {
		return
	}
	if t.Template != "" || t.BodyFile == "" {
		v.add("%s.ticket: choose template: audit or a body_file", key)
	}
	if strings.TrimSpace(t.Title) == "" {
		v.add("%s.ticket.title: required with body_file", key)
	}
}

func (t *TicketTemplate) Body() (string, error) {
	if t.Template == "audit" {
		return "Review this repository’s health. The full audit brief is pending. Report observations only and leave the code unchanged.", nil
	}
	if err := readableFile(t.BodyFile); err != nil {
		return "", err
	}
	b, err := os.ReadFile(t.BodyFile) // #nosec G304 -- the user's configured ticket template
	return string(b), err
}
