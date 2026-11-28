package sqlitex_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
)

func TestIsUniqueViolation(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, migrations(t))
	require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO widgets (id, name) VALUES (1, 'a')"))

	err := sqlitextest.Exec(t, db, "INSERT INTO widgets (id, name) VALUES (2, 'a')")
	assert.True(t, sqlitex.IsUniqueViolation(err), "UNIQUE: %v", err)
	err = sqlitextest.Exec(t, db, "INSERT INTO widgets (id, name) VALUES (1, 'b')")
	assert.True(t, sqlitex.IsUniqueViolation(err), "PRIMARY KEY: %v", err)
	err = sqlitextest.Exec(t, db, "INSERT INTO parts (widget_id) VALUES (999)")
	assert.False(t, sqlitex.IsUniqueViolation(err), "FOREIGN KEY: %v", err)
	assert.False(t, sqlitex.IsUniqueViolation(nil))
}
