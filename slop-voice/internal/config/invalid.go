package config

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// InvalidError is a configuration that can't be used. Its text is for the
// owner of the file, as it can quote what the file says. Problems is what may
// be shown to anyone else.
type InvalidError struct {
	Problems []*Problem
	err      error
}

func (e *InvalidError) Error() string { return "config: " + e.err.Error() }
func (e *InvalidError) Unwrap() error { return e.err }

// Problem is where a configuration is wrong. It says nothing of the value,
// which could be a key pasted into the wrong place.
type Problem struct {
	// Setting is what is wrong, such as synthesis.kokoro.voices. It is blank
	// if the file can't be read as settings at all.
	Setting string
	// Line is where that is, or 0.
	Line int
}

var (
	// Every problem that validation reports starts with its setting.
	settingAt = regexp.MustCompile(`^([a-z_]+)((?:[a-z0-9._-]|\[[0-9]+\])*)[:, ]`)
	lineAt    = regexp.MustCompile(`^(?:yaml: )?line ([0-9]+):`)
)

func invalid(problems []error) error {
	e := &InvalidError{err: errors.Join(problems...)}
	for _, p := range problems {
		e.Problems = append(e.Problems, &Problem{Setting: settingOf(p.Error())})
	}
	return e
}

// settingOf leaves out a name that isn't a valid one, as it could be anything.
func settingOf(problem string) string {
	if at := settingAt.FindStringSubmatch(problem); at != nil {
		return at[1] + at[2]
	}
	section, _, _ := strings.Cut(problem, ".")
	if !settingAt.MatchString(section + ":") {
		return ""
	}
	return section
}

func unreadable(err error) error {
	e := &InvalidError{err: err}
	said := []string{err.Error()}
	var several *yaml.TypeError
	if errors.As(err, &several) {
		said = several.Errors
	}
	for _, s := range said {
		p := &Problem{}
		if at := lineAt.FindStringSubmatch(s); at != nil {
			p.Line, _ = strconv.Atoi(at[1])
		}
		e.Problems = append(e.Problems, p)
	}
	return e
}
