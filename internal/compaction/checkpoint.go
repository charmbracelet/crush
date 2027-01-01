package compaction

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	// infoStart and infoEnd delimit the deterministic footer appended to a
	// checkpoint. The footer is generated, never model-written, so the numbers
	// in it can be trusted and the model can be pointed at the displaced
	// transcript. infoStart is a prefix: the opening tag carries the same
	// counts as attributes for anything reading the session back.
	infoStart = "<compaction_info"
	infoEnd   = "</compaction_info>"
)

// Info is the machine-written footer that accompanies a checkpoint summary.
type Info struct {
	// ReplacedMessages and ReplacedTokens describe the region the checkpoint
	// stands in for.
	ReplacedMessages int
	ReplacedTokens   int64
	// KeptMessages and KeptTokens describe the transcript that still follows
	// the checkpoint verbatim.
	KeptMessages int
	KeptTokens   int64
	// TranscriptPath, when non-empty, holds the full text of the replaced
	// region outside the context window.
	TranscriptPath string
	// Observed counts the memory entries appended to this checkpoint verbatim,
	// alongside a summary a model wrote. Those entries persist across every
	// later compaction, which is how a session's rationale outlives generations
	// of summaries.
	Observed int
	// CutShort is set when the summary hit its output limit.
	CutShort bool
}

// Render returns the footer, without any surrounding model output.
//
// The counts appear twice on purpose: as attributes, which the interface reads,
// and as sentences, which the model reads. Neither should have to infer from
// the other.
func (i Info) Render() string {
	tag := fmt.Sprintf(
		`<compaction_info replaced_messages="%d" replaced_tokens="%d" kept_messages="%d" kept_tokens="%d"`,
		i.ReplacedMessages, i.ReplacedTokens, i.KeptMessages, i.KeptTokens,
	)
	if i.TranscriptPath != "" {
		tag += fmt.Sprintf(` transcript_path=%q`, i.TranscriptPath)
	}
	if i.Observed > 0 {
		tag += fmt.Sprintf(` observed="%d"`, i.Observed)
	}
	lines := []string{fmt.Sprintf(
		"This checkpoint replaces %d earlier messages (~%d tokens).",
		i.ReplacedMessages, i.ReplacedTokens,
	)}
	if i.CutShort {
		lines = append(lines, "It was cut off at its length limit, so its last points may be missing.")
	}
	if i.KeptMessages > 0 {
		lines = append(lines, fmt.Sprintf(
			"The %d most recent messages (~%d tokens) were not summarized and follow verbatim.",
			i.KeptMessages, i.KeptTokens,
		))
	}
	if i.Observed > 0 {
		lines = append(lines, fmt.Sprintf(
			"%d recorded session memories follow this summary verbatim and are preserved "+
				"by every later compaction.",
			i.Observed,
		))
	}
	if i.TranscriptPath != "" {
		lines = append(lines,
			fmt.Sprintf("Full text of the replaced region: %s", i.TranscriptPath),
			"When you need an exact quote, error message, or file body from before this checkpoint, read that file instead of guessing at it.",
		)
	}
	return tag + ">\n" + strings.Join(lines, "\n") + "\n" + infoEnd
}

// Preview is a checkpoint that has been written but not adopted.
//
// Previewing exists because a checkpoint is a lossy rewrite of the session, and
// discovering it dropped something important after the fact is worse than
// waiting a moment to read it. Staging keeps the row so accepting costs no
// second model call, and keeps every field the commit would have written, so
// accepting cannot disagree with the plan that produced the text.
type Preview struct {
	// CheckpointID is the staged row. CutID is the first message the retained
	// tail starts at, empty when the whole transcript was summarized.
	CheckpointID string
	CutID        string
	Text         string
	// Replaced and Kept count messages on each side of the cut.
	Replaced int
	Kept     int
	// PromptTokens is exactly what the session's prompt counter becomes on
	// acceptance, recomputed here rather than at commit so the two paths can
	// never drift. The completion counter is deliberately absent: a
	// checkpoint's own text already sits inside the prompt it produces.
	PromptTokens int64
	// DecayBudget is the memory render budget used when this preview carried a
	// memory appendix; zero means no decay should run on acceptance.
	DecayBudget RenderBudget
}

// Body returns summary with any footer removed, so a later compaction can
// merge the prose it wrote without re-summarizing bookkeeping about where the
// transcript went.
func Body(summary string) string {
	start := strings.Index(summary, infoStart)
	if start == -1 {
		return summary
	}
	end := strings.Index(summary[start:], infoEnd)
	if end == -1 {
		return summary
	}
	return strings.TrimSpace(summary[:start] + summary[start+end+len(infoEnd):])
}

// ParseInfo recovers the footer's counts from checkpoint text, reporting
// whether a footer was present at all.
//
// Sessions written before the tag carried attributes are read from the same
// sentences a model reads, because a checkpoint card that silently lost their
// counts would look like a bug in the card rather than in the file's vintage.
func ParseInfo(summary string) (Info, bool) {
	start := strings.Index(summary, infoStart)
	if start == -1 {
		return Info{}, false
	}
	rest := summary[start+len(infoStart):]
	lineEnd := strings.IndexByte(rest, '\n')
	if lineEnd == -1 {
		lineEnd = len(rest)
	}
	tag, body := rest[:lineEnd], rest[lineEnd:]
	if info, ok := parseAttrs(tag); ok {
		return info, true
	}
	return parseProse(body), true
}

func parseAttrs(tag string) (Info, bool) {
	var (
		info  Info
		found bool
	)
	for {
		equals := strings.IndexByte(tag, '=')
		if equals < 0 {
			break
		}
		key := strings.TrimSpace(tag[:equals])
		value := strings.TrimLeft(tag[equals+1:], " ")
		if !strings.HasPrefix(value, `"`) {
			break
		}
		// Render writes values Go-quoted, so a Windows path arrives with its
		// backslashes escaped and has to be unquoted rather than read as is.
		quoted, err := strconv.QuotedPrefix(value)
		if err != nil {
			break
		}
		tag = value[len(quoted):]
		if value, err = strconv.Unquote(quoted); err != nil {
			break
		}

		switch key {
		case "transcript_path":
			info.TranscriptPath, found = value, true
		case "replaced_messages":
			if n, err := strconv.Atoi(value); err == nil {
				info.ReplacedMessages, found = n, true
			}
		case "replaced_tokens":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				info.ReplacedTokens, found = n, true
			}
		case "kept_messages":
			if n, err := strconv.Atoi(value); err == nil {
				info.KeptMessages, found = n, true
			}
		case "kept_tokens":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				info.KeptTokens, found = n, true
			}
		case "observed":
			if n, err := strconv.Atoi(value); err == nil {
				info.Observed, found = n, true
			}
		}
	}
	return info, found
}

var (
	replacedRe = regexp.MustCompile(`replaces (\d+) earlier messages \(~(\d+) tokens\)`)
	keptRe     = regexp.MustCompile(`The (\d+) most recent messages \(~(\d+) tokens\)`)
	regionRe   = regexp.MustCompile(`Full text of the replaced region: (\S+)`)
)

func parseProse(body string) Info {
	var info Info
	if m := replacedRe.FindStringSubmatch(body); m != nil {
		info.ReplacedMessages = atoi(m[1])
		info.ReplacedTokens = atoi64(m[2])
	}
	if m := keptRe.FindStringSubmatch(body); m != nil {
		info.KeptMessages = atoi(m[1])
		info.KeptTokens = atoi64(m[2])
	}
	if m := regionRe.FindStringSubmatch(body); m != nil {
		info.TranscriptPath = m[1]
	}
	return info
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func atoi64(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}
