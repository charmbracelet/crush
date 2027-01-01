package format

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// Spinner wraps the bubbles spinner for non-interactive mode
type Spinner struct {
	done chan struct{}
	prog *tea.Program
}

type model struct {
	cancel context.CancelFunc
	anim   *anim.Anim
}

type tickMsg struct{}

func tick() tea.Cmd {
	return tea.Tick(anim.FrameInterval(), func(time.Time) tea.Msg { return tickMsg{} })
}

func (m model) Init() tea.Cmd  { return tick() }
func (m model) View() tea.View { return tea.NewView(m.anim.Render()) }

// Update implements tea.Model.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c", "esc":
			m.cancel()
			return m, tea.Quit
		}
	case tickMsg:
		m.anim.Advance()
		return m, tick()
	}
	return m, nil
}

// NewSpinner creates the "Generating" spinner in the theme's working colors.
func NewSpinner(ctx context.Context, cancel context.CancelFunc, sty *styles.Styles) *Spinner {
	m := model{anim: generatingAnim(sty), cancel: cancel}

	p := tea.NewProgram(m, tea.WithOutput(os.Stderr), tea.WithContext(ctx))

	return &Spinner{
		prog: p,
		done: make(chan struct{}, 1),
	}
}

// Start begins the spinner animation
func (s *Spinner) Start() {
	go func() {
		defer close(s.done)
		_, err := s.prog.Run()
		// ensures line is cleared
		fmt.Fprint(os.Stderr, ansi.EraseEntireLine)
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, tea.ErrInterrupted) {
			fmt.Fprintf(os.Stderr, "Error running spinner: %v\n", stringext.PrintableError(err))
		}
	}()
}

// Stop ends the spinner animation
func (s *Spinner) Stop() {
	s.prog.Quit()
	<-s.done
}

func generatingAnim(sty *styles.Styles) *anim.Anim {
	return anim.New(anim.Settings{
		Size:        10,
		Label:       "Generating",
		LabelColor:  sty.WorkingLabelColor,
		GradColorA:  sty.WorkingGradFromColor,
		GradColorB:  sty.WorkingGradToColor,
		CycleColors: true,
	})
}
