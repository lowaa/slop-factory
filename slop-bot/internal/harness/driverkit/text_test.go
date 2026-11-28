package driverkit

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLastLineIsTheLastThatSaysSomething(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"":                           "",
		"one":                        "one",
		"first\nError: no such id\n": "Error: no such id",
		"a\n  b  \n   \n\n":          "b",
		"prompt\n> \n  ":             ">",
	} {
		assert.Equal(t, want, LastLine(in), "%q", in)
	}
}
