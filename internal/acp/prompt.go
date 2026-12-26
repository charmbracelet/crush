package acp

import (
	"cmp"
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
)

// maxAttachmentSize caps a file attached to a prompt, as in the TUI.
const maxAttachmentSize = 5 << 20

// Prompt runs one prompt turn: it sends the prompt to the agent and answers
// once the agent's run of it is over, while the run's updates stream through
// the workspace's events. A prompt sent while the session is busy waits in
// Crush's queue, as one typed in the TUI does, and runs as its own turn.
//
// Only session/cancel stops a run. The SDK also ends a prompt's context
// when a newer prompt of the session arrives, which here only means the
// newer one queues. A prompt whose context ended before it was sent, by a
// cancel that overtook it, is answered as cancelled without running.
// ponytail: so is one a newer prompt overtook while it was being prepared,
// within milliseconds, as the SDK gives no cause to tell the two apart.
// Tracking the order prompts and cancels arrive in would.
func (a *agent) Prompt(ctx context.Context, p acp.PromptRequest) (_ acp.PromptResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.PromptResponse{}, err
	}
	s, err := a.session(p.SessionId)
	if err != nil {
		return acp.PromptResponse{}, err
	}
	// The user may have signed out since the session opened.
	if !s.w.p.Configured(ctx) {
		return acp.PromptResponse{}, acp.NewAuthRequired(map[string]string{"error": noProvider})
	}
	s.mu.Lock()
	cancels := s.cancels
	s.mu.Unlock()
	cancelledSince := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.cancels != cancels
	}

	// Files the user links to are read as the editor has them, unsaved
	// changes and all, when it reads files.
	var read func(path string) (string, error)
	if h := a.hostOf(s.id); h != nil && h.Can(tools.HostRead) {
		read = func(path string) (string, error) { return h.ReadTextFile(ctx, path) }
	}
	text, attachments, err := promptContent(s.w.p.Path(), p.Prompt, read)
	if err != nil {
		return acp.PromptResponse{}, err
	}
	if text, err = a.expandCommand(s, text); err != nil {
		return acp.PromptResponse{}, err
	}
	if ctx.Err() != nil || cancelledSince() {
		return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
	}

	runID := uuid.NewString()
	done := make(chan runResult, 1)
	a.mu.Lock()
	a.runs[runID] = done
	a.mu.Unlock()
	s.mu.Lock()
	s.turns++
	s.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.runs, runID)
		a.mu.Unlock()
		s.mu.Lock()
		s.turns--
		s.mu.Unlock()
	}()

	overflow := s.w.overflowed()
	err = s.w.p.SendMessage(a.ctx, proto.AgentMessage{
		SessionID:   s.id,
		RunID:       runID,
		Prompt:      text,
		Attachments: attachments,
	})
	if err != nil {
		return acp.PromptResponse{}, err
	}
	// A cancel that came while the prompt was on its way found nothing to
	// stop yet.
	if cancelledSince() {
		_ = s.w.p.CancelSession(a.ctx, s.id)
	}

	select {
	case res := <-done:
		if res.complete.Denied != nil && res.complete.Error != "" {
			// The reason reads like a reply. The stop reason for a refusal
			// would have the client take the prompt out of the thread.
			s.mu.Lock()
			s.sendLocked(acp.UpdateAgentMessageText(res.complete.Error))
			s.mu.Unlock()
		}
		return stopReason(res, cancelledSince())
	case <-overflow:
		_ = s.w.p.CancelSession(a.ctx, s.id)
		if cancelledSince() {
			// The client stopped the turn itself, and gets the cancelled
			// stop reason the spec asks for, whatever else went wrong.
			return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
		}
		return acp.PromptResponse{}, acp.NewInternalError(map[string]string{"error": "the client fell behind and updates of this turn were lost; the turn was cancelled"})
	case <-a.ctx.Done():
		return acp.PromptResponse{}, acp.NewInternalError(map[string]string{"error": "crush is shutting down"})
	}
}

// Cancel stops the session's running prompt turn. Its pending permission
// requests resolve as cancelled, and the prompt answers with the cancelled
// stop reason once the run is over.
func (a *agent) Cancel(_ context.Context, p acp.CancelNotification) (err error) {
	defer recoverTo(&err)
	s := a.lookup(string(p.SessionId))
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.cancels++
	s.mu.Unlock()
	return s.w.p.CancelSession(a.ctx, s.id)
}

// stopReason maps how a run ended onto why its prompt turn stopped. An
// error the run ended with is the prompt's error, unless it was cancelled.
func stopReason(res runResult, cancelled bool) (acp.PromptResponse, error) {
	var reason message.FinishReason
	if res.finish != nil {
		reason = res.finish.Reason
	}
	stop := acp.StopReasonEndTurn
	switch {
	case cancelled || res.complete.Cancelled || reason == message.FinishReasonCanceled:
		stop = acp.StopReasonCancelled
	case reason == message.FinishReasonContentFilter:
		stop = acp.StopReasonRefusal
	case reason == message.FinishReasonMaxTokens:
		stop = acp.StopReasonMaxTokens
	case reason == message.FinishReasonToolUse:
		// The model still wanted to call tools when the run stopped: Crush
		// stops a run whose model repeats the same tool calls.
		stop = acp.StopReasonMaxTurnRequests
	case res.complete.Denied != nil:
		// A plugin held the prompt back, and the user knows why.
	case res.complete.Error != "" || reason == message.FinishReasonError:
		msg := res.complete.Error
		if f := res.finish; f != nil && f.Message != "" {
			msg = strings.TrimSpace(f.Message + ": " + f.Details)
			msg = strings.TrimSuffix(msg, ":")
		}
		return acp.PromptResponse{}, acp.NewInternalError(map[string]string{"error": cmp.Or(msg, "the agent failed")})
	}
	return acp.PromptResponse{StopReason: stop}, nil
}

// promptContent turns the client's content blocks into a prompt. Text stays
// text. A file the user mentioned is named in the text and attached, like
// an @file in the TUI, as are embedded resources and images.
func promptContent(cwd string, blocks []acp.ContentBlock, read func(path string) (string, error)) (string, []proto.Attachment, error) {
	var text strings.Builder
	var attachments []proto.Attachment
	for _, b := range blocks {
		switch {
		case b.Text != nil:
			text.WriteString(b.Text.Text)
		case b.ResourceLink != nil:
			path, ok := localPath(b.ResourceLink.Uri)
			if !ok {
				text.WriteString(b.ResourceLink.Uri)
				continue
			}
			text.WriteString("@")
			text.WriteString(displayPath(cwd, path))
			if att, ok := fileAttachment(path, read); ok {
				attachments = append(attachments, att)
			}
		case b.Resource != nil:
			res := b.Resource.Resource
			var uri, mimeType string
			var content []byte
			switch {
			case res.TextResourceContents != nil:
				r := res.TextResourceContents
				uri, content = r.Uri, []byte(r.Text)
				mimeType = cmp.Or(deref(r.MimeType), "text/plain")
			case res.BlobResourceContents != nil:
				r := res.BlobResourceContents
				data, err := base64.StdEncoding.DecodeString(r.Blob)
				if err != nil {
					return "", nil, acp.NewInvalidParams(map[string]string{"error": "invalid base64 in resource " + r.Uri})
				}
				uri, content = r.Uri, data
				mimeType = cmp.Or(deref(r.MimeType), http.DetectContentType(data))
			default:
				continue
			}
			name := uri
			path, ok := localPath(uri)
			if ok {
				name = displayPath(cwd, path)
			}
			text.WriteString("@")
			text.WriteString(name)
			if attachable(mimeType) {
				attachments = append(attachments, proto.Attachment{FilePath: path, FileName: filepath.Base(name), MimeType: mimeType, Content: content})
			}
		case b.Image != nil:
			data, err := base64.StdEncoding.DecodeString(b.Image.Data)
			if err != nil {
				return "", nil, acp.NewInvalidParams(map[string]string{"error": "invalid base64 image data"})
			}
			name := "image"
			if p, ok := localPath(deref(b.Image.Uri)); ok {
				name = filepath.Base(p)
			}
			attachments = append(attachments, proto.Attachment{FileName: name, MimeType: b.Image.MimeType, Content: data})
		case b.Audio != nil:
			data, err := base64.StdEncoding.DecodeString(b.Audio.Data)
			if err != nil {
				return "", nil, acp.NewInvalidParams(map[string]string{"error": "invalid base64 audio data"})
			}
			attachments = append(attachments, proto.Attachment{FileName: "audio", MimeType: b.Audio.MimeType, Content: data})
		}
	}
	return text.String(), attachments, nil
}

// fileAttachment reads a mentioned file to attach it, if it is a text,
// image or audio file of a size the TUI would attach too. A text file is
// read with read, when given.
func fileAttachment(path string, read func(path string) (string, error)) (proto.Attachment, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxAttachmentSize {
		return proto.Attachment{}, false
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return proto.Attachment{}, false
	}
	mimeType := http.DetectContentType(content[:min(512, len(content))])
	if !attachable(mimeType) {
		return proto.Attachment{}, false
	}
	if read != nil && strings.HasPrefix(mimeType, "text/") {
		if buf, err := read(path); err == nil && len(buf) <= maxAttachmentSize {
			content = []byte(buf)
		}
	}
	return proto.Attachment{FilePath: path, FileName: filepath.Base(path), MimeType: mimeType, Content: content}, true
}

func attachable(mimeType string) bool {
	return strings.HasPrefix(mimeType, "text/") || strings.HasPrefix(mimeType, "image/") || strings.HasPrefix(mimeType, "audio/")
}

// localPath returns the path a file URI names on this machine. A URI
// naming another host names a network share, which only Windows reaches
// by path.
func localPath(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Path == "" {
		return "", false
	}
	p := u.Path
	switch remote := u.Host != "" && !strings.EqualFold(u.Host, "localhost"); {
	case remote && runtime.GOOS == "windows":
		p = "//" + u.Host + p
	case remote:
		return "", false
	case runtime.GOOS == "windows" && len(p) > 2 && p[0] == '/' && p[2] == ':':
		p = p[1:]
	}
	return filepath.FromSlash(p), true
}

// fileURI is the URI of path, resolved against cwd.
func fileURI(cwd, path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// expandCommand runs the slash command a prompt starts with as the TUI
// does: the command's text is sent in place of the prompt. Text after the
// command fills the command's arguments, or follows its text when it takes
// none. A prompt naming no known command is sent as it is.
func (a *agent) expandCommand(s *session, text string) (string, error) {
	rest, ok := strings.CutPrefix(text, "/")
	if !ok {
		return text, nil
	}
	name, args := rest, ""
	if i := strings.IndexFunc(rest, unicode.IsSpace); i >= 0 {
		name, args = rest[:i], strings.TrimSpace(rest[i:])
	}
	for _, c := range a.commandList(s) {
		if c.name != name {
			continue
		}
		ids := c.argumentIDs()
		values := commandArgs(args, ids)
		var expanded string
		switch {
		case c.prompt != nil:
			prompt, err := s.w.p.MCPPrompt(a.ctx, c.prompt.ClientID, c.prompt.PromptID, values)
			if err != nil {
				return "", err
			}
			expanded = prompt
		case c.custom.Skill != nil:
			expanded = c.custom.Skill.FormatInvocation()
		default:
			expanded = c.custom.Content
			for id, v := range values {
				expanded = strings.ReplaceAll(expanded, "$"+id, v)
			}
		}
		if len(ids) == 0 && args != "" {
			expanded += "\n\n" + args
		}
		return expanded, nil
	}
	return text, nil
}

// commandArgs splits the text after a command into its arguments: one word
// each, in order, with the last one taking the rest.
func commandArgs(text string, ids []string) map[string]string {
	values := make(map[string]string, len(ids))
	for i, id := range ids {
		text = strings.TrimSpace(text)
		if i == len(ids)-1 {
			values[id] = text
			break
		}
		word, rest := text, ""
		if j := strings.IndexFunc(text, unicode.IsSpace); j >= 0 {
			word, rest = text[:j], text[j:]
		}
		values[id], text = word, rest
	}
	return values
}
