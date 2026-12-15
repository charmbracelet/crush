package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"
)

// autoVacuumIncremental is the value SQLite reports for
// PRAGMA auto_vacuum when incremental vacuuming is enabled.
const autoVacuumIncremental = 2

// enableIncrementalVacuum switches the database to incremental auto-vacuum,
// which SQLite only applies by rewriting the whole file with VACUUM. It is a
// no-op when the database already uses it, so only a database created by an
// older version pays for the rewrite, once.
//
// The rewrite needs free disk space for a temporary copy of the database, and
// in WAL mode for a WAL of roughly the same size. The copy is kept in
// temporary files rather than memory, since temp_store is MEMORY otherwise
// and a large database would be loaded into RAM.
//
// The caller decides what a failure means; the database is left usable.
func enableIncrementalVacuum(ctx context.Context, db *sql.DB) error {
	// The pragmas and the VACUUM must run on one connection.
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquiring connection: %w", err)
	}
	defer conn.Close()

	mode, err := autoVacuumMode(ctx, conn)
	if err != nil {
		return err
	}
	if mode == autoVacuumIncremental {
		return nil
	}

	slog.Info("Compacting database")
	start := time.Now()

	if _, err := conn.ExecContext(ctx, "PRAGMA temp_store = FILE"); err != nil {
		return fmt.Errorf("setting temp_store: %w", err)
	}
	defer func() {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA temp_store = MEMORY"); err != nil {
			slog.Warn("Failed to restore temp_store", "error", err)
		}
	}()

	if _, err := conn.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
		return fmt.Errorf("enabling incremental auto_vacuum: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "VACUUM"); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}

	slog.Info("Compacted database", "duration", time.Since(start))
	return nil
}

// Reclaim returns the space freed by deleted rows to the file system.
// SQLite never shrinks a database on its own: deleted rows only put their
// pages on a free list, so deleting sessions would leave crush.db as large as
// before. It releases the free pages and truncates the WAL, which otherwise
// keeps the size it grew to.
//
// Releasing pages requires incremental auto-vacuum, which [Connect] enables;
// on a database without it only the WAL is truncated.
func Reclaim(ctx context.Context, db *sql.DB) error {
	// The pragmas must run on one connection.
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquiring connection: %w", err)
	}
	defer conn.Close()

	mode, err := autoVacuumMode(ctx, conn)
	if err != nil {
		return err
	}
	if mode == autoVacuumIncremental {
		if _, err := conn.ExecContext(ctx, "PRAGMA incremental_vacuum"); err != nil {
			return fmt.Errorf("incremental vacuum: %w", err)
		}
	}

	var busy, walFrames, checkpointed int
	if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &walFrames, &checkpointed); err != nil {
		return fmt.Errorf("truncating wal: %w", err)
	}
	if busy != 0 {
		slog.Warn("WAL could not be truncated because the database is busy")
	}
	return nil
}

func autoVacuumMode(ctx context.Context, conn *sql.Conn) (int, error) {
	var mode int
	if err := conn.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil {
		return 0, fmt.Errorf("reading auto_vacuum: %w", err)
	}
	return mode, nil
}
