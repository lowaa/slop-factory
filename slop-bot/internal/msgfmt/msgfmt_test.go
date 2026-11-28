package msgfmt_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/msgfmt"
)

func TestQuotePrefixesEveryLine(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "> a\n>\n> **Discussion: x**", msgfmt.Quote("a\r\n\n**Discussion: x**"))
}
