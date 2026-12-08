package agent

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSummarizeBuffer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		contextWindow int64
		percent       int
		want          int64
	}{
		{"default large window keeps 20k free", 1_000_000, 0, 20_000},
		{"default small window keeps 20% free", 128_000, 0, 25_600},
		{"default at the large window boundary", 200_000, 0, 40_000},
		{"90 percent", 200_000, 90, 20_000},
		{"50 percent", 1_000_000, 50, 500_000},
		{"99 percent", 128_000, 99, 1_280},
	}
	for _, tt := range tests {
		require.Equal(t, tt.want, summarizeBuffer(tt.contextWindow, tt.percent), tt.name)
	}
}
