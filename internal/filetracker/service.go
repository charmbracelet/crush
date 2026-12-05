// Package filetracker provides functionality to track file reads in sessions.
package filetracker

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/charmbracelet/crush/internal/db"
)

// Service defines the interface for tracking file reads in sessions.
type Service interface {
	// RecordRead records when a file was read.
	RecordRead(ctx context.Context, sessionID, path string)
	RecordReadVersion(ctx context.Context, sessionID, path string, info os.FileInfo)

	// ReadStatus returns the last read time and whether the observed version still matches.
	ReadStatus(ctx context.Context, sessionID, path string, current os.FileInfo) (time.Time, bool)

	// LastReadTime returns when a file was last read.
	// Returns zero time if never read.
	LastReadTime(ctx context.Context, sessionID, path string) time.Time

	// ListReadFiles returns the paths of all files read in a session.
	ListReadFiles(ctx context.Context, sessionID string) ([]string, error)
}

type service struct {
	q          *db.Queries
	workingDir string
}

// NewService creates a new file tracker service. Paths are stored relative
// to workingDir, the workspace directory, and not to the process working
// directory, which for a server is wherever that server was started from.
func NewService(q *db.Queries, workingDir string) Service {
	if abs, err := filepath.Abs(workingDir); err == nil {
		workingDir = abs
	}
	return &service{q: q, workingDir: workingDir}
}

// RecordRead records when a file was read.
func (s *service) RecordRead(ctx context.Context, sessionID, path string) {
	name := path
	if !filepath.IsAbs(name) {
		name = filepath.Join(s.workingDir, name)
	}
	info, _ := os.Stat(name)
	s.RecordReadVersion(ctx, sessionID, path, info)
}

func (s *service) RecordReadVersion(ctx context.Context, sessionID, path string, info os.FileInfo) {
	var mtime, size sql.NullInt64
	if info != nil {
		mtime = sql.NullInt64{Int64: info.ModTime().UnixNano(), Valid: true}
		size = sql.NullInt64{Int64: info.Size(), Valid: true}
	}
	if err := s.q.RecordFileRead(ctx, db.RecordFileReadParams{
		SessionID: sessionID,
		Path:      s.relpath(path),
		MtimeNs:   mtime,
		SizeBytes: size,
	}); err != nil {
		slog.Error("Error recording file read", "error", err, "file", path)
	}
}

// LastReadTime returns when a file was last read.
// Returns zero time if never read.
func (s *service) LastReadTime(ctx context.Context, sessionID, path string) time.Time {
	at, _ := s.ReadStatus(ctx, sessionID, path, nil)
	return at
}

func (s *service) ReadStatus(ctx context.Context, sessionID, path string, current os.FileInfo) (time.Time, bool) {
	readFile, err := s.q.GetFileRead(ctx, db.GetFileReadParams{
		SessionID: sessionID,
		Path:      s.relpath(path),
	})
	if err != nil {
		return time.Time{}, false
	}
	at := time.Unix(readFile.ReadAt, 0)
	if current == nil {
		return at, false
	}
	if !readFile.MtimeNs.Valid || !readFile.SizeBytes.Valid {
		// Keep the previous check for reads recorded before the migration.
		return at, !current.ModTime().Truncate(time.Second).After(at)
	}
	return at, current.ModTime().UnixNano() == readFile.MtimeNs.Int64 && current.Size() == readFile.SizeBytes.Int64
}

func (s *service) relpath(path string) string {
	path = filepath.Clean(path)
	relpath, err := filepath.Rel(s.workingDir, path)
	if err != nil {
		slog.Warn("Error getting relpath", "error", err)
		return path
	}
	return relpath
}

// ListReadFiles returns the paths of all files read in a session.
func (s *service) ListReadFiles(ctx context.Context, sessionID string) ([]string, error) {
	readFiles, err := s.q.ListSessionReadFiles(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("listing read files: %w", err)
	}

	paths := make([]string, 0, len(readFiles))
	for _, rf := range readFiles {
		paths = append(paths, filepath.Join(s.workingDir, rf.Path))
	}
	return paths, nil
}
