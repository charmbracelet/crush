package plugins

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExtractTarGzValidatesTheGzipTrailer(t *testing.T) {
	t.Parallel()
	archive := tarGz(t, "repo-abc", map[string]string{"one.sh": oneScript})
	corrupt := bytes.Clone(archive)
	corrupt[len(corrupt)-8] ^= 0xff
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{"checksum", corrupt, gzip.ErrChecksum},
		{"truncated_one_byte", archive[:len(archive)-1], io.ErrUnexpectedEOF},
		{"truncated_four_bytes", archive[:len(archive)-4], io.ErrUnexpectedEOF},
		{"missing_trailer", archive[:len(archive)-8], io.ErrUnexpectedEOF},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := ExtractTarGz(bytes.NewReader(test.data), t.TempDir())
			require.ErrorIs(t, err, test.want)
		})
	}
}

func TestInstallRejectsCorruptedArchiveAndKeepsPreviousRelease(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	github := newFakeGitHub(t)
	github.publish(testRepo, DefaultRef, commitOne, map[string]string{"one.sh": oneScript})
	install(t, root, github, testRepo)
	github.publish(testRepo, DefaultRef, commitTwo, map[string]string{"one.sh": twoScript})
	github.rawArchive = tarGz(t, "repo-new", map[string]string{"one.sh": twoScript})
	github.rawArchive[len(github.rawArchive)-8] ^= 0xff

	_, err := installErr(t, root, github, testRepo)
	require.ErrorIs(t, err, gzip.ErrChecksum)
	dir := Dir(root, mustSource(t, testRepo))
	require.Equal(t, commitOne, mustLoad(t, dir).Commit)
	data, err := os.ReadFile(filepath.Join(dir, "one.sh"))
	require.NoError(t, err)
	require.Equal(t, oneScript, string(data))
}

type zeroArchiveReader struct{}

func (zeroArchiveReader) Read(data []byte) (int, error) {
	clear(data)
	return len(data), nil
}

func TestExtractTarGzBoundsTheDataAfterTheTarEnd(t *testing.T) {
	t.Parallel()
	var archive bytes.Buffer
	gzipWriter := gzip.NewWriter(&archive)
	tarWriter := tar.NewWriter(gzipWriter)
	require.NoError(t, tarWriter.Close())
	_, err := io.CopyN(gzipWriter, zeroArchiveReader{}, maxTotalSize+1)
	require.NoError(t, err)
	require.NoError(t, gzipWriter.Close())

	_, err = ExtractTarGz(bytes.NewReader(archive.Bytes()), t.TempDir())
	require.ErrorContains(t, err, "over the")
}

func TestExtractTarGzAcceptsOrdinaryTarPadding(t *testing.T) {
	t.Parallel()
	var archive bytes.Buffer
	gzipWriter := gzip.NewWriter(&archive)
	tarWriter := tar.NewWriter(gzipWriter)
	require.NoError(t, tarWriter.Close())
	_, err := gzipWriter.Write(make([]byte, 512))
	require.NoError(t, err)
	require.NoError(t, gzipWriter.Close())

	written, err := ExtractTarGz(bytes.NewReader(archive.Bytes()), t.TempDir())
	require.NoError(t, err)
	require.Zero(t, written)
}
