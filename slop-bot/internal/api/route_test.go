package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestARoutePathFillsItsWildcardsInOrder(t *testing.T) {
	t.Parallel()
	r := Route[None, OK]{Method: "GET", Pattern: "/tickets/{id}/blockers/{blocker}"}
	assert.Equal(t, "/tickets/t1/blockers/t2", r.Path("t1", "t2"))
	assert.Equal(t, "/health", Route[None, OK]{Pattern: "/health"}.Path())
}

func TestARoutePathEscapesEachValue(t *testing.T) {
	t.Parallel()
	r := Route[None, OK]{Pattern: "/repos/{name}/x/{other}"}
	// An unescaped slash would add a path segment and reach another route.
	assert.Equal(t, "/repos/a%2Fb/x/c%20d", r.Path("a/b", "c d"))
}

func TestARoutePathPanicsOnTheWrongNumberOfParameters(t *testing.T) {
	t.Parallel()
	r := Route[None, OK]{Pattern: "/tickets/{id}"}
	assert.Panics(t, func() { r.Path() }, "too few")
	assert.Panics(t, func() { r.Path("a", "b") }, "too many")
	assert.Panics(t, func() { Route[None, OK]{Pattern: "/health"}.Path("a") }, "none wanted")
	assert.Panics(t, func() { Route[None, OK]{Pattern: "/tickets/{id"}.Path("a") }, "a wildcard never closed")
}
