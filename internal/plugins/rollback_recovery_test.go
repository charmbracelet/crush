package plugins

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/fsext"
)

// Publishing uses a package-level rename hook, so these cases run serially.
func TestInstallRetryPreservesTheReleaseNamedByAFailedRollback(t *testing.T) {
	for _, failedRetry := range []bool{false, true} {
		name := "successful_retry"
		if failedRetry {
			name = "failed_retry"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			github := newFakeGitHub(t)
			github.publish(testRepo, DefaultRef, commitOne, map[string]string{"one.sh": oneScript})
			install(t, root, github, testRepo)
			github.publish(testRepo, DefaultRef, commitTwo, map[string]string{"one.sh": twoScript})
			src := mustSource(t, testRepo)
			dir := Dir(root, src)
			renameDir = func(from, to string) error {
				if to == dir {
					return errors.New("injected publish and rollback failure")
				}
				return os.Rename(from, to)
			}
			t.Cleanup(func() { renameDir = fsext.Rename })

			_, err := installErr(t, root, github, testRepo)
			require.ErrorContains(t, err, "previous release preserved at")
			backups, err := filepath.Glob(filepath.Join(root, "."+src.DirName()+".stage-*.old"))
			require.NoError(t, err)
			require.Len(t, backups, 1)
			backup := backups[0]
			require.Equal(t, commitOne, mustLoad(t, backup).Commit)
			renameDir = fsext.Rename
			if failedRetry {
				github.status["/repos/"+testRepo+"/commits/"+DefaultRef] = http.StatusNotFound
			}

			_, err = installErr(t, root, github, testRepo)
			if failedRetry {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, commitTwo, mustLoad(t, dir).Commit)
			}
			require.DirExists(t, backup, "retrying must not delete the advertised recovery location")
			require.Equal(t, commitOne, mustLoad(t, backup).Commit)
			data, err := os.ReadFile(filepath.Join(backup, "one.sh"))
			require.NoError(t, err)
			require.Equal(t, oneScript, string(data))
		})
	}
}
