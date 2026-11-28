package sqlitex_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
)

type widget struct {
	bun.BaseModel `bun:"table:widgets"`

	ID   int64  `bun:"id,pk"`
	Name string `bun:"name"`
}

func TestNotifierWakesEveryWaitTakenBeforeIt(t *testing.T) {
	t.Parallel()
	n := sqlitex.NewNotifier()
	a, b := n.Wait(), n.Wait()
	n.Notify()
	for _, ch := range []<-chan struct{}{a, b} {
		select {
		case <-ch:
		default:
			require.FailNow(t, "a wait taken before Notify wasn't woken")
		}
	}
	select {
	case <-n.Wait():
		require.FailNow(t, "a wait taken after Notify was woken by it")
	default:
	}
}

func TestUpsertInsertsThenUpdatesTheNamedColumns(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, migrations(t))
	ctx := context.Background()
	upsert := func(id int64, name string) {
		require.NoError(t, db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
			_, err := sqlitex.Upsert(tx, &widget{ID: id, Name: name}, "id", "name").Exec(ctx)
			return err
		}))
	}
	upsert(1, "a")
	upsert(1, "b")
	var rows []widget
	require.NoError(t, db.Reader().NewSelect().Model(&rows).Scan(ctx))
	require.Len(t, rows, 1)
	assert.Equal(t, "b", rows[0].Name)
}

func TestMapRowsNeverReturnsNil(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{}, sqlitex.MapRows([]widget(nil), func(w *widget) string { return w.Name }))
	assert.Equal(t, []string{"a", "b"}, sqlitex.MapRows([]widget{{Name: "a"}, {Name: "b"}}, func(w *widget) string { return w.Name }))
}

func TestScanOneSaysWhetherARowWasFound(t *testing.T) {
	t.Parallel()
	db := sqlitextest.Open(t, migrations(t))
	ctx := context.Background()
	require.NoError(t, sqlitextest.Exec(t, db, "INSERT INTO widgets (id, name) VALUES (1, 'a')"))

	var name string
	found, err := sqlitex.ScanOne(ctx, db.Reader().NewRaw("SELECT name FROM widgets WHERE id = 1"), &name)
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "a", name)

	found, err = sqlitex.ScanOne(ctx, db.Reader().NewRaw("SELECT name FROM widgets WHERE id = 2"), &name)
	require.NoError(t, err)
	assert.False(t, found)

	found, err = sqlitex.ScanOne(ctx, db.Reader().NewRaw("SELECT nope FROM widgets"), &name)
	require.Error(t, err)
	assert.False(t, found)
}

func TestTimeCodecs(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 28, 12, 0, 0, 123456789, time.FixedZone("x", 3600))
	assert.Equal(t, at.UnixMilli(), sqlitex.Millis.Encode(at))
	assert.Equal(t, at.UnixNano(), sqlitex.Nanos.Encode(at))
	assert.Equal(t, time.Date(2026, 11, 28, 11, 0, 0, 123000000, time.UTC), sqlitex.Millis.Round(at))
	assert.Equal(t, at.UTC(), sqlitex.Nanos.Round(at))
	assert.Equal(t, time.UTC, sqlitex.Millis.Decode(0).Location())

	assert.Nil(t, sqlitex.Millis.EncodePtr(nil))
	assert.Nil(t, sqlitex.Millis.DecodePtr(nil))
	n := sqlitex.Millis.EncodePtr(&at)
	require.NotNil(t, n)
	assert.Equal(t, at.UnixMilli(), *n)
	assert.Equal(t, sqlitex.Millis.Round(at), *sqlitex.Millis.DecodePtr(n))
}

func nameFor(i, n int) string { return fmt.Sprintf("w%d-%d", i, n) }
