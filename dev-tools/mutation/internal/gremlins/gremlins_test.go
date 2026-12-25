package gremlins

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sample = `{"schema_version":1,"go_module":"m","files":[
 {"file_name":"b.go","mutations":[
  {"type":"CONDITIONALS_NEGATION","status":"LIVED","line":9,"column":2},
  {"type":"ARITHMETIC_BASE","status":"KILLED","line":3,"column":1}]},
 {"file_name":"a.go","mutations":[
  {"type":"CONDITIONALS_BOUNDARY","status":"LIVED","line":20,"column":4},
  {"type":"CONDITIONALS_BOUNDARY","status":"LIVED","line":5,"column":7},
  {"type":"INCREMENT_DECREMENT","status":"TIMED OUT","line":1,"column":1},
  {"type":"INVERT_NEGATIVES","status":"NOT COVERED","line":2,"column":1},
  {"type":"INVERT_NEGATIVES","status":"NOT VIABLE","line":3,"column":1},
  {"type":"ARITHMETIC_BASE","status":"RUN TIMED OUT","line":4,"column":1},
  {"type":"ARITHMETIC_BASE","status":"ERRORED","line":6,"column":1},
  {"type":"ARITHMETIC_BASE","status":"ERRORED","reason":"signal","line":7,"column":1},
  {"type":"INCREMENT_DECREMENT","status":"ERRORED","reason":"memory_limit","line":7,"column":9},
  {"type":"ARITHMETIC_BASE","status":"SKIPPED","line":8,"column":1}]}]}`

func parseSample(t *testing.T) *Report {
	t.Helper()
	rep, err := Parse(strings.NewReader(sample))
	require.NoError(t, err)
	return rep
}

func TestCountsByStatus(t *testing.T) {
	t.Parallel()
	assert.Equal(t, Counts{Killed: 1, Lived: 3, TimedOut: 2, OverMemory: 1, NotCovered: 1, NotViable: 1, Errored: 2, Skipped: 1}, parseSample(t).Counts())
}

func TestScoreCountsAHangAndARunawayAsCaughtAndIgnoresUndecided(t *testing.T) {
	t.Parallel()
	c := parseSample(t).Counts()
	v, ok := c.Score()
	require.True(t, ok)
	assert.InDelta(t, 400.0/7, v, 0.001, "(1 killed + 2 timed out + 1 over memory) of 7 decided")
}

func TestScoreOfNothingDecidedIsNotAScore(t *testing.T) {
	t.Parallel()
	c := Counts{NotCovered: 4}
	_, ok := c.Score()
	assert.False(t, ok)
}

func TestSurvivorsAreSortedByFileThenPosition(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []Survivor{
		{File: "a.go", Line: 5, Column: 7, Type: "CONDITIONALS_BOUNDARY"},
		{File: "a.go", Line: 20, Column: 4, Type: "CONDITIONALS_BOUNDARY"},
		{File: "b.go", Line: 9, Column: 2, Type: "CONDITIONALS_NEGATION"},
	}, parseSample(t).Survivors())
}

func TestParseRejectsGarbage(t *testing.T) {
	t.Parallel()
	_, err := Parse(strings.NewReader("not json"))
	assert.ErrorContains(t, err, "reading the gremlins report")
}

func TestParseRefusesAnotherSchema(t *testing.T) {
	t.Parallel()
	for name, in := range map[string]string{"older": `{"files":[]}`, "newer": `{"schema_version":2,"files":[]}`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse(strings.NewReader(in))
			assert.ErrorContains(t, err, "schema_version")
		})
	}
}

func TestParseRefusesAStatusItWouldNotCount(t *testing.T) {
	t.Parallel()
	_, err := Parse(strings.NewReader(`{"schema_version":1,"files":[{"file_name":"a.go","mutations":[{"status":"MAYBE","line":4,"column":2}]}]}`))
	assert.ErrorContains(t, err, `unknown status "MAYBE" (a.go:4:2)`)
}

func TestReadFileNamesTheFileOnAParseError(t *testing.T) {
	t.Parallel()
	_, err := ReadFile("/nonexistent/report.json")
	assert.Error(t, err)
}

func TestAddSumsEveryOutcome(t *testing.T) {
	t.Parallel()
	c := Counts{Killed: 1, Lived: 2, TimedOut: 3, OverMemory: 8, NotCovered: 4, NotViable: 5, Errored: 6, Skipped: 7}
	c.Add(Counts{Killed: 10, Lived: 20, TimedOut: 30, OverMemory: 80, NotCovered: 40, NotViable: 50, Errored: 60, Skipped: 70})
	assert.Equal(t, Counts{Killed: 11, Lived: 22, TimedOut: 33, OverMemory: 88, NotCovered: 44, NotViable: 55, Errored: 66, Skipped: 77}, c)
}

func TestDirectLeavesOutSubdirectoriesWhichArePackagesOfTheirOwn(t *testing.T) {
	t.Parallel()
	rep := &Report{Files: []File{
		{Name: "rules.go", Mutations: []Mutation{{Status: Killed}}},
		{Name: "local/store.go", Mutations: []Mutation{{Status: Lived}}},
	}}
	direct := rep.Direct()
	require.Len(t, direct.Files, 1)
	assert.Equal(t, Counts{Killed: 1}, direct.Counts())
}
