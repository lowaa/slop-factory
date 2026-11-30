package llmusage_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-haus/server/internal/contracts"
	"github.com/lowaa/slop-factory/slop-haus/server/internal/llmusage"
)

func TestMCPServerIsTheContractsConsoleTools(t *testing.T) {
	tools := contracts.LoadTools(t)
	srv := llmusage.MCPServer()
	assert.Equal(t, "mcp__"+srv.Name+"__", tools.Prefix)
	assert.ElementsMatch(t, tools.Roles.Console, srv.PiTools)
}
