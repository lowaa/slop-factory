package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

func problems(t *testing.T, yaml string) []config.Problem {
	t.Helper()
	_, err := config.Parse([]byte(yaml), &config.Source{})
	var invalid *config.InvalidError
	require.ErrorAs(t, err, &invalid)
	var all []config.Problem
	for _, p := range invalid.Problems {
		all = append(all, *p)
	}
	return all
}

func TestProblemsSayWhereAndNeverWhat(t *testing.T) {
	t.Parallel()
	const key = "sk-SECRET"
	for yaml, want := range map[string][]config.Problem{
		"log_level: " + key + "\nlisten: " + key: {{Setting: "log_level"}, {Setting: "listen"}},
		"allowed_origins: [" + key + "]":         {{Setting: "allowed_origins"}},
		"selected: {summary: " + key + "}":       {{Setting: "selected.summary"}},
		"vocabulary: [ok, '']":                   {{Setting: "vocabulary[1]"}},
		"summary: {pi: {adapter: " + key + "}}":  {{Setting: "summary.pi.model"}, {Setting: "summary.pi.adapter"}},
		"summary: {" + key + ": {model: m}}":     {{Setting: "summary"}},
		"models: {" + key + ": {adapter: a}}":    {{Setting: "models"}},
		"models: {m: {kind: summary, adapter: a, files: [{name: f, url: 'https://h/f', size: 1}]}}": {{Setting: "models.m.files[0].sha256"}},
		"listen: 127.0.0.1:1\n" + key + ": 1\nvocabulary: " + key:                                   {{Line: 2}, {Line: 3}},
		"listen: x\na: b: " + key: {{Line: 2}},
		"listen: ''\n---\n{}":     {{}},
	} {
		got := problems(t, yaml)
		assert.Equal(t, want, got, yaml)
	}
}
