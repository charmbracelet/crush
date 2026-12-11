package plugins

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/charmbracelet/crush/internal/lock"
)

// lockPlugin serializes mutations of one source within one plugins root.
func lockPlugin(ctx context.Context, root string, source Source) (func(), error) {
	if !source.Valid() {
		return nil, fmt.Errorf("invalid repository %q", source)
	}
	path := filepath.Join(root, "."+source.DirName()+".lock")
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return nil, fmt.Errorf("failed to create the plugin lock directory: %w", err)
	}
	release, err := lock.File(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("failed to lock plugin %s: %w", source, err)
	}
	return release, nil
}
