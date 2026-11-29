package schema_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-haus/server/internal/db/dbtest"
	"github.com/lowaa/slop-factory/slop-haus/server/internal/schema"
	"github.com/lowaa/slop-factory/slop-haus/server/internal/schema/seeddata"
)

const reviewHarnessRename = 176

// The rename moves every stored reviewer usage row, under either old name
// (slop-review, and the self-review some may still carry), to review in every
// tenant, as the migrating role that RLS binds -- and nothing else. The seeded
// walk cannot show it: no seeder writes a reviewer's harness.
func TestReviewHarnessRenameMovesBothOldNames(t *testing.T) {
	ctx := context.Background()
	rig := dbtest.NewMigrationRig(t, schema.Migrations)
	require.NoError(t, rig.MigrateTo(ctx, reviewHarnessRename-1))
	slopReview, selfReview, untouched := uuid.New(), uuid.New(), uuid.New()
	sd := seeddata.NewSeeding(rig.App, seeddata.Seeders, []uuid.UUID{slopReview, selfReview, untouched})
	require.NoError(t, sd.Round(ctx, reviewHarnessRename-1, 0))

	admin := rig.Admin.Global()
	usageTables := []string{"llm_usage", "llm_tool_usage", "llm_usage_marks", "llm_guidance_usage"}
	// llm_tool_usage references llm_usage by a key that includes harness, so
	// both move at once with the reference switched off.
	for tenant, name := range map[uuid.UUID]string{slopReview: "slop-review", selfReview: "self-review"} {
		sql := `SET session_replication_role = replica;`
		for _, table := range usageTables {
			sql += ` UPDATE ` + table + ` SET harness = '` + name + `' WHERE tenant_id = '` + tenant.String() + `';`
		}
		_, err := admin.Exec(ctx, sql+` SET session_replication_role = origin;`)
		require.NoError(t, err)
	}
	harnesses := func(table string, tenant uuid.UUID) []string {
		var got []string
		require.NoError(t, admin.QueryRow(ctx, `SELECT array_agg(DISTINCT harness) FROM `+table+` WHERE tenant_id = $1`, tenant).Scan(&got))
		return got
	}
	before := map[string][]string{}
	for _, table := range usageTables {
		require.Equal(t, []string{"slop-review"}, harnesses(table, slopReview), "the test's own setup: %s", table)
		require.Equal(t, []string{"self-review"}, harnesses(table, selfReview), "the test's own setup: %s", table)
		before[table] = harnesses(table, untouched)
		require.NotEmpty(t, before[table], "the test's own setup: %s has seeded rows", table)
	}

	require.NoError(t, rig.MigrateTo(ctx, reviewHarnessRename))

	for _, table := range usageTables {
		assert.Equal(t, []string{"review"}, harnesses(table, slopReview), "%s: from slop-review", table)
		assert.Equal(t, []string{"review"}, harnesses(table, selfReview), "%s: from self-review", table)
		assert.Equal(t, before[table], harnesses(table, untouched), "%s: other harnesses are left alone", table)
	}

	var forced, referenced bool
	require.NoError(t, admin.QueryRow(ctx, `
		SELECT (SELECT bool_and(relforcerowsecurity) FROM pg_class
		         WHERE relname IN ('llm_usage', 'llm_tool_usage', 'llm_usage_marks', 'llm_guidance_usage')),
		       EXISTS (SELECT 1 FROM pg_constraint
		                WHERE conname = 'llm_tool_usage_tenant_id_agent_id_transcript_key_provider__fkey' AND contype = 'f'
		                  AND confrelid = 'llm_usage'::regclass AND confdeltype = 'c')`).Scan(&forced, &referenced))
	assert.True(t, forced, "row level security is forced again")
	assert.True(t, referenced, "the tool rows reference their usage row again, still cascading on delete")
}
