package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// migratedDB opens a database brought fully up to date, which is the starting
// point for every case here.
func migratedDB(t *testing.T) *sql.DB {
	t.Helper()

	require.NoError(t, initGoose())
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "crush.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	require.NoError(t, goose.Up(db, "migrations"))
	return db
}

func forget(t *testing.T, db *sql.DB, versions ...int64) {
	t.Helper()
	for _, version := range versions {
		_, err := db.ExecContext(t.Context(), `DELETE FROM goose_db_version WHERE version_id = ?`, version)
		require.NoError(t, err)
	}
}

func dropColumn(t *testing.T, db *sql.DB, column string) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `ALTER TABLE sessions DROP COLUMN `+column)
	require.NoError(t, err)
}

func columnsOf(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()
	present, err := sessionColumns(context.Background(), db)
	require.NoError(t, err)
	return present
}

// The shape a real upgrade presents: an older build applied the summarize
// migration under its previous version number and then it was re-dated, so one
// column is there, two are not, and goose has no record of any of it.
func TestReconcileRedatedMigrationsFinishesPartialMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	db := migratedDB(t)
	dropColumn(t, db, "prev_summary_message_id")
	dropColumn(t, db, "prev_summary_cut_message_id")
	forget(t, db, summarizeColumnsMigration, compactionLedgerMigration)

	require.NoError(t, reconcileRedatedMigrations(ctx, db))

	present := columnsOf(t, db)
	for _, column := range summaryColumns {
		require.True(t, present[column], "%s should have been added", column)
	}
	applied, err := appliedGooseVersions(ctx, db)
	require.NoError(t, err)
	require.True(t, applied[summarizeColumnsMigration])
	require.True(t, applied[compactionLedgerMigration])

	// The replay that used to abort startup is now skipped.
	require.NoError(t, goose.Up(db, "migrations"))
}

// The ledger and all three columns already exist, so nothing is changed and the
// versions are simply recorded.
func TestReconcileRedatedMigrationsRecordsCompleteMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	db := migratedDB(t)
	before := columnsOf(t, db)
	forget(t, db, summarizeColumnsMigration, compactionLedgerMigration)

	require.NoError(t, reconcileRedatedMigrations(ctx, db))

	require.Equal(t, before, columnsOf(t, db), "a complete migration must not be touched")
	applied, err := appliedGooseVersions(ctx, db)
	require.NoError(t, err)
	require.True(t, applied[summarizeColumnsMigration])
	require.True(t, applied[compactionLedgerMigration])
	require.NoError(t, goose.Up(db, "migrations"))
}

// Recording newer versions while older migrations are still pending would leave
// the gap goose itself refuses to migrate across, so the database is left
// exactly as found and the operator is told what to run.
func TestReconcileRedatedMigrationsDeclinesWhenOlderWorkIsPending(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	db := migratedDB(t)
	dropColumn(t, db, "prev_summary_message_id")
	dropColumn(t, db, "prev_summary_cut_message_id")
	forget(t, db, summarizeColumnsMigration, compactionLedgerMigration, 20261130000000)

	err := reconcileRedatedMigrations(ctx, db)
	require.Error(t, err)
	require.Contains(t, err.Error(), "drop those leftovers")

	present := columnsOf(t, db)
	require.False(t, present["prev_summary_message_id"], "nothing is added on the refused path")
	applied, err := appliedGooseVersions(ctx, db)
	require.NoError(t, err)
	require.False(t, applied[summarizeColumnsMigration], "nothing is recorded on the refused path")
}

// A database with no goose history at all has nothing stale about it: goose
// migrates it normally.
func TestReconcileRedatedMigrationsLeavesUnmigratedDatabaseAlone(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "crush.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	require.NoError(t, reconcileRedatedMigrations(context.Background(), db))
	require.NoError(t, goose.Up(db, "migrations"))
}

func TestEmbeddedMigrationVersionsAreOrdered(t *testing.T) {
	t.Parallel()

	versions, err := embeddedMigrationVersions()
	require.NoError(t, err)
	require.Greater(t, len(versions), 10)
	require.Contains(t, versions, summarizeColumnsMigration)
	require.Contains(t, versions, compactionLedgerMigration)
	for i := 1; i < len(versions); i++ {
		require.Greater(t, versions[i], versions[i-1], "versions must sort ascending")
	}
}
