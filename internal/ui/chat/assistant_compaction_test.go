package chat

import (
	"path/filepath"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func checkpointItem(t *testing.T, sty *styles.Styles, info *compaction.Info, body string, finished bool) *AssistantMessageItem {
	t.Helper()

	parts := []message.ContentPart{message.TextContent{Text: body}}
	if info != nil {
		parts[0] = message.TextContent{Text: body + "\n\n" + info.Render()}
	}
	if finished {
		parts = append(parts, message.Finish{Reason: message.FinishReasonEndTurn, Time: 1})
	}
	msg := &message.Message{
		ID:               "checkpoint",
		Role:             message.Assistant,
		Parts:            parts,
		IsSummaryMessage: true,
	}
	item := NewAssistantMessageItem(sty, msg)
	return item.(*AssistantMessageItem)
}

// footedItem builds a finished summary message carrying an arbitrary footer, so
// the fallback can be exercised with text this build would never write.
func footedItem(t *testing.T, sty *styles.Styles, footer string) *AssistantMessageItem {
	t.Helper()

	body := "Summary\n\ncheckpoint prose."
	if footer != "" {
		body += "\n\n" + footer
	}
	msg := &message.Message{
		ID:   "checkpoint",
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.TextContent{Text: body},
			message.Finish{Reason: message.FinishReasonEndTurn, Time: 1},
		},
		IsSummaryMessage: true,
	}
	return NewAssistantMessageItem(sty, msg).(*AssistantMessageItem)
}

var sampleInfo = compaction.Info{
	ReplacedMessages: 332,
	ReplacedTokens:   756_906,
	KeptMessages:     231,
	KeptTokens:       573_814,
	TranscriptPath:   "/var/tmp/region.txt",
}

// TestCompactionCardSaysWhatItIs is the point of the box: a checkpoint in the
// middle of a conversation otherwise reads as another reply about the last
// message, when it is actually a stand-in for everything above it.
func TestCompactionCardSaysWhatItIs(t *testing.T) {
	sty := styles.CharmtonePantera()
	item := checkpointItem(t, &sty, &sampleInfo, "# Session Checkpoint\n\nShip the parser.", true)

	// Styling is dropped because the markdown renderer splits prose freely
	// across spans; the assertions are about what a person reads.
	out := ansi.Strip(item.RawRender(76))

	require.Contains(t, out, "Session Summary")
	require.Contains(t, out, "Replaced 332 earlier messages • ~756.9K tokens")
	require.Contains(t, out, "Kept the 231 most recent verbatim • ~573.8K tokens")
	require.Contains(t, out, "Full transcript: /var/tmp/region.txt")
	require.Contains(t, out, "Ship the parser", "the checkpoint itself still has to be readable")
	require.NotContains(t, out, "compaction_info",
		"the footer is machine-readable bookkeeping, not something to show a person")
}

// TestCompactionCardIsCutOff checks the checkpoint opens with git's scissors
// line rather than sitting in a box.
func TestCompactionCardIsCutOff(t *testing.T) {
	sty := styles.CharmtonePantera()
	item := checkpointItem(t, &sty, &sampleInfo, "checkpoint body", true)

	rendered := item.RawRender(76)
	out := ansi.Strip(rendered)

	require.Contains(t, strings.SplitN(out, "\n", 2)[0], "-- >8 --")
	require.NotContains(t, out, "╭")
	require.LessOrEqual(t, lipgloss.Width(rendered), cappedMessageWidth(76),
		"a checkpoint card must fit the message column")
	require.Equal(t, rendered, item.RawRender(76), "a cached render must be byte-stable")
}

// TestCompactionCardStreams: an unfinished summary is never presented as
// settled.
func TestCompactionCardStreams(t *testing.T) {
	sty := styles.CharmtonePantera()
	item := checkpointItem(t, &sty, nil, "writing the checkpoint", false)

	out := ansi.Strip(item.RawRender(76))

	require.Contains(t, out, "Summarizing")
	require.NotContains(t, out, "Replaced ", "nothing has been replaced until the footer lands")
}

// TestCompactionCardWithoutFooter keeps a checkpoint written before the footer
// existed legible as one, rather than falling back to plain assistant text.
func TestCompactionCardWithoutFooter(t *testing.T) {
	sty := styles.CharmtonePantera()
	item := checkpointItem(t, &sty, nil, "an older checkpoint", true)

	out := ansi.Strip(item.RawRender(76))

	require.Contains(t, out, "Session Summary")
	require.Contains(t, out, ">8")
	require.NotContains(t, out, "Replaced ")
}

func TestFormatTokenCount(t *testing.T) {
	t.Parallel()

	require.Equal(t, "0", formatTokenCount(0))
	require.Equal(t, "999", formatTokenCount(999))
	require.Equal(t, "1K", formatTokenCount(1000))
	require.Equal(t, "8.2K", formatTokenCount(8192))
	require.Equal(t, "1M", formatTokenCount(1_000_000))
	require.Equal(t, "1.5M", formatTokenCount(1_500_000))
}

// TestCompactionCardStripsOnlyTheFooter keeps the machine footer out of the
// card while the checkpoint's own text survives: the card states the same
// numbers in its own words, and showing both would read as a doubled note.
func TestCompactionCardStripsOnlyTheFooter(t *testing.T) {
	sty := styles.CharmtonePantera()
	item := checkpointItem(t, &sty, &sampleInfo, "Summary\n\nThe deploy pin is harbor-lantern.", true)

	out := ansi.Strip(item.RawRender(76))

	require.Contains(t, out, "harbor-lantern")
	require.NotContains(t, out, "This checkpoint replaces",
		"the footer prose is superseded by the card's note")
	require.NotContains(t, out, "read that file instead of guessing",
		"the instruction to the model is not a message to the user")
}

// TestCompactionCardDoesNotInventCounts covers a footer that is present but
// unreadable - reworded by a future build, cut short, or imitated - where the
// prose fallback recovers nothing. Zeros would be a statement about the session.
func TestCompactionCardDoesNotInventCounts(t *testing.T) {
	sty := styles.CharmtonePantera()
	item := footedItem(t, &sty, "<compaction_info>\nsomething changed here\n</compaction_info>")

	out := ansi.Strip(item.RawRender(76))

	require.Contains(t, out, "Session Summary")
	require.NotContains(t, out, "Replaced 0")
	require.NotContains(t, out, "Kept the 0")
}

// TestCompactionCardShowsWhatSurvivesOfAPartialFooter: the counts are reported
// independently, so a footer that only got as far as the first sentence says
// that much and nothing more.
func TestCompactionCardShowsWhatSurvivesOfAPartialFooter(t *testing.T) {
	sty := styles.CharmtonePantera()
	item := footedItem(t, &sty, "<compaction_info>\n"+
		"This checkpoint replaces 12 earlier messages (~4000 tokens).\n"+
		"</compaction_info>")

	out := ansi.Strip(item.RawRender(76))

	require.Contains(t, out, "Replaced 12 earlier messages • ~4K tokens")
	require.NotContains(t, out, "Kept the")
}

// TestFailedSummarizationIsNotCarded covers the partial checkpoint a failed
// compaction leaves behind. Presenting it as a "Session Summary" would say the
// conversation above it had been replaced, when nothing was written and the
// session still holds all of it.
func TestFailedSummarizationIsNotCarded(t *testing.T) {
	sty := styles.CharmtonePantera()
	msg := &message.Message{
		ID:   "failed-checkpoint",
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.TextContent{Text: "a half-written summary tha"},
			message.Finish{Reason: message.FinishReasonError, Message: "provider exploded", Time: 1},
		},
		IsSummaryMessage: true,
	}
	item := NewAssistantMessageItem(&sty, msg).(*AssistantMessageItem)

	out := ansi.Strip(item.RawRender(76))

	require.NotContains(t, out, "Session Summary")
	require.NotContains(t, out, ">8", "a failure is not a checkpoint")
	require.Contains(t, out, "provider exploded", "the failure has to stay visible")
}

// TestCardDroppedWhenASummaryFailsMidFlight pins the cache key. The summary's
// text does not change when the failure lands, only its finish part, so without
// a bit for the error state the cached card would keep vouching for a summary
// that never completed.
func TestCardDroppedWhenASummaryFailsMidFlight(t *testing.T) {
	sty := styles.CharmtonePantera()
	msg := &message.Message{
		ID:               "flipping-checkpoint",
		Role:             message.Assistant,
		Parts:            []message.ContentPart{message.TextContent{Text: "the summary text"}},
		IsSummaryMessage: true,
	}
	item := NewAssistantMessageItem(&sty, msg).(*AssistantMessageItem)

	require.Contains(t, ansi.Strip(item.RawRender(76)), "Summarizing")

	msg.AddFinish(message.FinishReasonError, "provider exploded", "")

	out := ansi.Strip(item.RawRender(76))
	require.NotContains(t, out, "Summarizing")
	require.NotContains(t, out, ">8")
}

// TestCompactionCardSaysWhatMemoryItKeeps: in the default mode the card must
// say the checkpoint carries recorded memory across compactions, which is the
// promise the appendix exists to make.
func TestCompactionCardSaysWhatMemoryItKeeps(t *testing.T) {
	sty := styles.CharmtonePantera()
	item := footedItem(t, &sty, `<compaction_info replaced_messages="40" replaced_tokens="90000" kept_messages="6" kept_tokens="8000" observed="9">`+"\n"+
		"This checkpoint replaces 40 earlier messages (~90000 tokens).\n"+
		"</compaction_info>")

	out := ansi.Strip(item.RawRender(76))

	require.Contains(t, out, "Keeps 9 recorded memories verbatim across compactions")
}

// TestCompactionCardShowsTheWholeTranscriptPath: the path is something to
// open, so it is shortened only by the home directory and wraps instead of
// being cut.
func TestCompactionCardShowsTheWholeTranscriptPath(t *testing.T) {
	sty := styles.CharmtonePantera()
	info := sampleInfo
	info.TranscriptPath = filepath.Join(home.Dir(), "worktrees", "crush-pr-4059", ".crush", "compaction",
		"a23bfc3b-ccf5-445e-bfd6-09d5a476b165", "1796759402-c8336f5a5f53.txt")
	item := checkpointItem(t, &sty, &info, "checkpoint body", true)

	out := ansi.Strip(item.RawRender(40))

	require.Contains(t, out, "Full transcript: ~"+string(filepath.Separator))
	require.NotContains(t, out, home.Dir())
	var joined strings.Builder
	for line := range strings.SplitSeq(out, "\n") {
		require.LessOrEqual(t, lipgloss.Width(line), 40)
		joined.WriteString(strings.TrimRight(line, " "))
	}
	require.Contains(t, joined.String(), info.TranscriptPath[len(home.Dir()):])
	require.Contains(t, joined.String(), "~756.9K tokens", "the note wraps rather than being cut")
}

// A checkpoint cut off at its limit still replaced the conversation, and there
// is no answer to retry, so it says so quietly.
func TestCutOffCheckpointHasNoBanner(t *testing.T) {
	sty := styles.CharmtonePantera()
	item := NewAssistantMessageItem(&sty, &message.Message{
		ID:   "cut-off",
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.TextContent{Text: "summary\n\n" + compaction.Info{ReplacedMessages: 40, ReplacedTokens: 90000, CutShort: true}.Render()},
			message.Finish{Reason: message.FinishReasonMaxTokens, Time: 1},
		},
		IsSummaryMessage: true,
	}).(*AssistantMessageItem)
	out := ansi.Strip(item.RawRender(76))
	require.Contains(t, out, "Session Summary")
	require.Contains(t, out, "Cut off at the length limit")
	require.Contains(t, out, "Replaced 40 earlier messages")
	require.NotContains(t, out, truncatedTagLabel)
}

// TestStagedCheckpointClaimsNothing verifies a checkpoint waiting for the
// user's decision does not say it already replaced messages, and that its card
// is drawn anew when it is marked after being rendered.
func TestStagedCheckpointClaimsNothing(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := checkpointItem(t, &sty, &sampleInfo, "checkpoint body", true)
	kept := ansi.Strip(item.RawRender(76))
	require.Contains(t, kept, "Session Summary")

	item.SetStaged(true)
	out := ansi.Strip(item.RawRender(76))
	require.Contains(t, out, "Summary Preview")
	require.Contains(t, out, "Would replace 332 earlier messages")
	require.Contains(t, out, "Would keep the 231 most recent verbatim")
	require.NotContains(t, out, "Replaced ")

	item.SetStaged(false)
	require.Equal(t, kept, ansi.Strip(item.RawRender(76)))
}
