package proto

import "github.com/charmbracelet/crush/internal/compaction"

// SummarizePreviewFromCompaction converts a staged checkpoint for the wire.
func SummarizePreviewFromCompaction(p compaction.Preview) SummarizePreview {
	return SummarizePreview{
		CheckpointID: p.CheckpointID,
		CutID:        p.CutID,
		Text:         p.Text,
		Replaced:     p.Replaced,
		Kept:         p.Kept,
		PromptTokens: p.PromptTokens,
		DecayBudget:  int64(p.DecayBudget),
	}
}

// Compaction converts a wire preview back to the agent's type.
func (p SummarizePreview) Compaction() compaction.Preview {
	return compaction.Preview{
		CheckpointID: p.CheckpointID,
		CutID:        p.CutID,
		Text:         p.Text,
		Replaced:     p.Replaced,
		Kept:         p.Kept,
		PromptTokens: p.PromptTokens,
		DecayBudget:  compaction.RenderBudget(p.DecayBudget),
	}
}
