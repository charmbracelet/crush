package chat

import (
	"fmt"
	"strings"
	"testing"

	"charm.land/glamour/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// openGoFence builds prose followed by an unclosed Go code block of about
// size bytes.
func openGoFence(size int) string {
	var b strings.Builder
	b.WriteString("Here is the code:\n\n```go\n")
	for i := 0; b.Len() < size; i++ {
		fmt.Fprintf(&b, "// step%d adds one.\nfunc step%d(in int) (string, error) {\n\treturn fmt.Sprintf(\"value %%d\", in+%d), nil\n}\n\n", i, i, i)
	}
	return b.String()
}

// BenchmarkStreamingOpenFence measures one streaming flush into a long code
// block that has not closed yet.
func BenchmarkStreamingOpenFence(b *testing.B) {
	sty := styles.CharmtonePantera()
	renderer := common.MarkdownRenderer(&sty, 100)
	for _, size := range []int{5 << 10, 20 << 10, 80 << 10} {
		b.Run(fmt.Sprintf("%dKB", size>>10), func(b *testing.B) {
			content := openGoFence(size)
			var sm streamingMarkdown
			sm.Render(content, 100, renderer)
			for b.Loop() {
				content += "\tx := compute(1)\n"
				sm.Render(content, 100, renderer)
			}
		})
	}
}

// cells parses a render into styled cells, so renders that differ only in
// empty style runs compare equal.
func cells(rendered string) []uv.Line {
	return uv.NewStyledString(rendered).Lines(ansi.GraphemeWidth)
}

// TestStreamingOpenFenceMatchesFullRender streams code blocks with every
// markdown renderer and checks each flush against a render of the whole.
func TestStreamingOpenFenceMatchesFullRender(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	docs := map[string]string{
		"after a boundary":         openGoFence(6 << 10),
		"no boundary":              strings.TrimPrefix(openGoFence(6<<10), "Here is the code:\n\n"),
		"after a list":             "Steps:\n\n- one\n- two\n" + strings.TrimPrefix(openGoFence(6<<10), "Here is the code:\n\n"),
		"closed":                   openGoFence(6<<10) + "```\n\nThat is all.\n\nReally.",
		"json without blank lines": "```json\n{\n" + strings.Repeat("  \"key\": {\"n\": 1, \"ok\": true},\n", 200) + "\n",
		"code on one line":         "Run this:\n\n```npm install```\n\n" + strings.Repeat("Then read on, as there is more to say.\n\n", 90),
		"no blank lines":           "```\n" + strings.Repeat("plain text line\n", 400),
	}
	// Nowhere in these can a block be split without a wrong color.
	unsettled := map[string]bool{"json without blank lines": true, "code on one line": true}
	renderers := map[string]*glamour.TermRenderer{
		"chat":  common.MarkdownRenderer(&sty, 83),
		"quiet": common.QuietMarkdownRenderer(&sty, 83),
		"plan":  common.PlanMarkdownRenderer(&sty, 83),
	}
	for name, doc := range docs {
		for kind, renderer := range renderers {
			t.Run(name+"/"+kind, func(t *testing.T) {
				t.Parallel()
				var sm streamingMarkdown
				settled := false
				for _, content := range progressivePrefixes(doc, 15) {
					got := sm.Render(content, 83, renderer)
					var whole streamingMarkdown
					want := whole.Render(content, 83, renderer)
					require.Equal(t, cells(want), cells(got), "at %d bytes", len(content))
					require.Equal(t, whole.LastLines(), sm.LastLines(), "at %d bytes", len(content))
					settled = settled || sm.fence.text != ""
				}
				require.Equal(t, !unsettled[name], settled)
			})
		}
	}
}

// TestOpenFenceEndsExact verifies the finished render is exact even where a
// comment crossing a settled chunk was miscolored while streaming.
func TestOpenFenceEndsExact(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	open := "Look:\n\n```go\n/*\n" + strings.Repeat("words in a comment\n\n", 200)
	newItem := func(finished bool, text string) *AssistantMessageItem {
		msg := &message.Message{ID: "m1", Role: message.Assistant}
		msg.AppendContent(text)
		if finished {
			msg.AddFinish(message.FinishReasonEndTurn, "", "")
		}
		return NewAssistantMessageItem(&sty, msg).(*AssistantMessageItem)
	}

	for name, end := range map[string]string{"unclosed": "", "closed": "*/\n```\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			item := newItem(false, open)
			item.RawRender(100)
			item.SetMessage(newItem(false, open+"more\n").message)
			item.RawRender(100)
			require.NotEmpty(t, item.streamingContent.fence.text)

			item.SetMessage(newItem(true, open+"more\n"+end).message)
			require.Equal(t, newItem(true, open+"more\n"+end).RawRender(100), item.RawRender(100))
		})
	}
}
