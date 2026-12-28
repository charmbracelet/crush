package agent

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"strings"

	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/api/generatecontent"
	"charm.land/fantasy/v2/api/messages"
	"charm.land/fantasy/v2/api/responses"
)

// mediaFilterModel replaces the files its API cannot encode with a note. A
// file stays in the history, such as audio from an attachment or an MCP tool,
// so without this every later request of the session would fail, compaction
// included. It works on the request as sent, which also covers the tool
// results of the turn in progress.
type mediaFilterModel struct{ next fantasy.Model }

func newMediaFilterModel(m fantasy.Model) fantasy.Model {
	if m == nil {
		return nil
	}
	return mediaFilterModel{next: m}
}

func (m mediaFilterModel) Unwrap() fantasy.Model { return m.next }

// Stream implements [fantasy.Model].
func (m mediaFilterModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	return m.next.Stream(ctx, withoutUnsupportedMedia(req, fantasy.Describe(m.next).API))
}

// withoutUnsupportedMedia returns req with the files api cannot encode
// replaced, in messages and in tool results. It never mutates req, and
// returns it as is when there is nothing to replace.
func withoutUnsupportedMedia(req *fantasy.Request, api string) *fantasy.Request {
	if req == nil {
		return nil
	}
	var msgs []fantasy.Message
	for i, msg := range req.Messages {
		parts, changed := encodableParts(msg.Parts, api)
		if !changed {
			continue
		}
		if msgs == nil {
			msgs = slices.Clone(req.Messages)
		}
		msgs[i].Parts = parts
	}
	if msgs == nil {
		return req
	}
	out := *req
	out.Messages = msgs
	return &out
}

// encodableParts returns parts with what api cannot encode replaced, copying
// them only when something is.
func encodableParts(parts []fantasy.Part, api string) ([]fantasy.Part, bool) {
	var out []fantasy.Part
	for i, part := range parts {
		switch {
		case part.Kind == fantasy.PartFile && part.File != nil && !canEncodeFile(api, part.File):
			note := fantasy.TextPart(fmt.Sprintf(
				"[A %s file is omitted here: the current model's API cannot read it.]", part.File.MediaType,
			))
			note.Cache = part.Cache
			part = note
		case part.Kind == fantasy.PartToolResult && part.ToolResult != nil:
			results, changed := encodableParts(part.ToolResult.Parts, api)
			if !changed {
				continue
			}
			result := *part.ToolResult
			result.Parts = results
			part.ToolResult = &result
		default:
			continue
		}
		if out == nil {
			out = slices.Clone(parts)
		}
		out[i] = part
	}
	if out == nil {
		return parts, false
	}
	return out, true
}

// canEncodeFile reports whether api's encoder takes f. It follows the file
// mapping of each fantasy api package; an API not listed is left alone.
func canEncodeFile(api string, f *fantasy.File) bool {
	mt := f.MediaType
	image := strings.HasPrefix(mt, "image/")
	text := strings.HasPrefix(mt, "text/")
	switch api {
	case messages.API:
		return image || mt == "application/pdf" || mt == "text/plain" && f.URL == ""
	case responses.API:
		return image || mt == "application/pdf" || text && f.URL == ""
	case chatcompletions.API:
		switch {
		case image, mt == "" && f.URL != "":
			return true
		case f.Data == nil:
			return false
		}
		switch mt {
		case "audio/wav", "audio/x-wav", "audio/mpeg", "audio/mp3", "application/pdf":
			return true
		}
		return text || f.Name != ""
	case generatecontent.API:
		return mt != ""
	}
	return true
}
