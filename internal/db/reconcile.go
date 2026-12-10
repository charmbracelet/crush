package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
)

// The compaction migrations were re-dated during review so they sort after
// everything else on main. A database that already ran a build from before the
// rename has those columns and that table, but recorded under version numbers
// that no longer exist, so goose treats the renamed files as never applied and
// replays them. SQLite has no "ADD COLUMN IF NOT EXISTS", so startup dies with
// "duplicate column name" before the UI appears.
//
// Reconciling closes that gap without asking anyone to repair a database by
// hand: when a re-dated migration's work is already present its version is
// recorded so the replay is skipped, and when only part of it is present the
// rest is added. Everything here is additive; no column, row, or table is
// dropped.
const (
	summarizeColumnsMigration = int64(20261201000000)
	compactionLedgerMigration = int64(20261201000001)
)

// migrationState says how much of a migration is already on disk.
type migrationState int

const (
	// migrationAbsent means nothing has been applied, so goose can run the
	// migration normally.
	migrationAbsent migrationState = iota
	// migrationPartial means some, but not all, of the objects exist: the
	// migration ran under an older version number and can be finished here.
	migrationPartial
	// migrationComplete means everything the migration creates exists.
	migrationComplete
)

// redatedMigration is one such migration plus the means to inspect it and to
// finish whatever part is missing.
type redatedMigration struct {
	version int64
	inspect func(context.Context, *sql.DB) (migrationState, error)
	// finish adds what inspect reported missing. It is only called for a
	// partial state.
	finish func(context.Context, *sql.DB) error
}

var redatedMigrations = []redatedMigration{
	{version: summarizeColumnsMigration, inspect: summarizeState, finish: addMissingSummaryColumns},
	{version: compactionLedgerMigration, inspect: ledgerState},
}

// reconcileRedatedMigrations records the version of any re-dated migration
// whose changes are already present, adding the few nullable columns a partially
// applied one left out.
//
// It declines when the database still has older migrations pending: recording a
// newer version above an unapplied older one would leave the gap goose itself
// rejects, which is a worse failure than the one being prevented. In that case
// the returned error names the repair to run instead, because those leftover
// objects have to be cleared before migrations can proceed in order.
func reconcileRedatedMigrations(ctx context.Context, db *sql.DB) error {
	applied, err := appliedGooseVersions(ctx, db)
	if err != nil {
		// No goose table means a database that has never been migrated, so
		// there is nothing stale about it.
		return nil //nolint:nilerr // an unmigrated database is goose's business
	}

	versions, err := embeddedMigrationVersions()
	if err != nil {
		return err
	}

	for _, migration := range redatedMigrations {
		if applied[migration.version] {
			continue
		}
		state, err := migration.inspect(ctx, db)
		if err != nil {
			return fmt.Errorf("check migration %d: %w", migration.version, err)
		}
		if state == migrationAbsent {
			continue
		}
		if pending := pendingBelow(versions, applied, migration.version); len(pending) > 0 {
			return fmt.Errorf(
				"database has migration %d's objects from an earlier build but is still missing %v; "+
					"drop those leftovers (the summary columns on sessions and the "+
					"compaction_ledger table) so migrations can be applied in order",
				migration.version, pending,
			)
		}
		if state == migrationPartial {
			if err := migration.finish(ctx, db); err != nil {
				return fmt.Errorf("finish migration %d: %w", migration.version, err)
			}
			slog.Info("Added columns a re-dated migration left out", "version", migration.version)
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 0)`, migration.version); err != nil {
			return fmt.Errorf("record migration %d: %w", migration.version, err)
		}
		// Keep the local view current: the next re-dated migration sorts above
		// this one, so skipping this line would make its gap check treat work
		// that has just been recorded as still pending.
		applied[migration.version] = true
		slog.Info("Recorded a re-dated migration whose changes are already present",
			"version", migration.version)
	}
	return nil
}

// summaryColumns are added together by the summarize migration.
var summaryColumns = []string{
	"summary_cut_message_id",
	"prev_summary_message_id",
	"prev_summary_cut_message_id",
}

func summarizeState(ctx context.Context, db *sql.DB) (migrationState, error) {
	present, err := sessionColumns(ctx, db)
	if err != nil {
		return migrationAbsent, err
	}
	var found, missing int
	for _, column := range summaryColumns {
		if present[column] {
			found++
		} else {
			missing++
		}
	}
	switch {
	case found == 0:
		return migrationAbsent, nil
	case missing == 0:
		return migrationComplete, nil
	default:
		return migrationPartial, nil
	}
}

// addMissingSummaryColumns adds only the columns that are missing. They are
// nullable, so existing rows are untouched.
func addMissingSummaryColumns(ctx context.Context, db *sql.DB) error {
	present, err := sessionColumns(ctx, db)
	if err != nil {
		return err
	}
	for _, column := range summaryColumns {
		if present[column] {
			continue
		}
		if _, err := db.ExecContext(ctx, "ALTER TABLE sessions ADD COLUMN "+column+" TEXT"); err != nil {
			return fmt.Errorf("add %s: %w", column, err)
		}
	}
	return nil
}

func sessionColumns(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info('sessions')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	present := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		present[name] = true
	}
	return present, rows.Err()
}

// ledgerState treats the ledger as present only when the migration's whole set
// of objects exists. Its DDL is written with IF NOT EXISTS, so a partial set is
// goose's business rather than ours.
func ledgerState(ctx context.Context, db *sql.DB) (migrationState, error) {
	var objects int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type IN ('table','index')
		   AND name IN ('compaction_ledger','idx_compaction_ledger_session_seq')`,
	).Scan(&objects); err != nil {
		return migrationAbsent, err
	}
	switch objects {
	case 0:
		return migrationAbsent, nil
	case 2:
		return migrationComplete, nil
	default:
		// A table without its index is not the shape an older build left
		// behind, so leave it to goose's own idempotent DDL.
		return migrationAbsent, nil
	}
}

func appliedGooseVersions(ctx context.Context, db *sql.DB) (map[int64]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT version_id FROM goose_db_version WHERE version_id > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	applied := map[int64]bool{}
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			return nil, err
		}
		applied[version] = true
	}
	return applied, rows.Err()
}

// migrationFileVersion matches goose's "<timestamp>_<name>.sql" naming.
var migrationFileVersion = regexp.MustCompile(`^(\d{14})_.*\.sql$`)

func embeddedMigrationVersions() ([]int64, error) {
	entries, err := fs.ReadDir(FS, "migrations")
	if err != nil {
		return nil, err
	}
	versions := make([]int64, 0, len(entries))
	for _, entry := range entries {
		match := migrationFileVersion.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		version, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse migration version in %s: %w", entry.Name(), err)
		}
		versions = append(versions, version)
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i] < versions[j] })
	return versions, nil
}

// pendingBelow lists migrations older than version that have not been applied.
func pendingBelow(versions []int64, applied map[int64]bool, version int64) []int64 {
	var pending []int64
	for _, candidate := range versions {
		if candidate >= version {
			break
		}
		if !applied[candidate] {
			pending = append(pending, candidate)
		}
	}
	return pending
}
