package cmd

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/update"
	"github.com/stretchr/testify/require"
)

func TestUpdateProgress(t *testing.T) {
	t.Parallel()

	const name = "Downloading crush.tar.gz"
	for _, tc := range []struct {
		name  string
		tty   bool
		steps []update.Progress
		want  string
	}{
		{
			name:  "a download redraws its percentage, then the next step starts a line",
			tty:   true,
			steps: []update.Progress{{Status: name}, {Status: name, Fraction: 0.5}, {Status: name, Fraction: 1}, {Status: "Installing", Fraction: -1}},
			want:  "\r" + name + "   0%\r" + name + "  50%\r" + name + " 100%\nInstalling\n",
		},
		{
			name:  "a download of unknown size ends its line before the next step",
			tty:   true,
			steps: []update.Progress{{Status: name}, {Status: "Installing", Fraction: -1}},
			want:  "\r" + name + "   0%\nInstalling\n",
		},
		{
			name:  "a download that fails ends its line before the error",
			tty:   true,
			steps: []update.Progress{{Status: name}, {Status: name, Fraction: 0.4}},
			want:  "\r" + name + "   0%\r" + name + "  40%\n",
		},
		{
			name:  "without a terminal every step prints once",
			steps: []update.Progress{{Status: name}, {Status: name, Fraction: 0.5}, {Status: name, Fraction: 1}, {Status: "Installing", Fraction: -1}},
			want:  name + "\nInstalling\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var b strings.Builder
			progress, end := updateProgress(&b, tc.tty)
			for _, p := range tc.steps {
				progress(p)
			}
			end()
			require.Equal(t, tc.want, b.String())
		})
	}
}
