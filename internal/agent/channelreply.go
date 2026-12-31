package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/message"
)

// channelReplyTimeout bounds the auto-reply tool call so a wedged MCP
// server cannot hold the finished turn (and the session's busy state)
// open indefinitely.
const channelReplyTimeout = 30 * time.Second

// Default meta attributes identifying the reply target for each route.
// They match the channel contract used by messaging servers (e.g. Signal
// MCP): "sender" carries the author of a direct push, "group" is present
// only on group pushes.
const (
	defaultUserTargetMeta  = "sender"
	defaultGroupTargetMeta = "group"
	defaultMessageParam    = "message"
)

// targetMetaParams maps channel meta attributes to the tool parameter
// names that typically carry the reply target. During auto-discovery,
// each candidate tool's InputSchema is checked against these in priority
// order.
var targetMetaParams = map[string][]string{
	"sender": {"user_id", "to", "recipient", "target", "phone", "number"},
	"group":  {"group_id", "room", "channel", "conversation_id"},
}

// parseChannelMeta extracts the attributes of the <channel> element a
// channel-originated turn was started with. The prompt of such a turn is
// exactly the element rendered by the MCP layer (renderChannel), so this
// is the inverse of that rendering. Returns ok=false when the prompt does
// not start with a <channel> element.
func parseChannelMeta(prompt string) (map[string]string, bool) {
	dec := xml.NewDecoder(strings.NewReader(prompt))
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		switch t := tok.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return nil, false
			}
		case xml.StartElement:
			if t.Name.Local != "channel" {
				return nil, false
			}
			meta := make(map[string]string, len(t.Attr))
			for _, attr := range t.Attr {
				meta[attr.Name.Local] = attr.Value
			}
			return meta, true
		default:
			return nil, false
		}
	}
}

// resolveChannelReply picks the tool call that delivers a reply for a push
// with the given meta. Group routes win over user routes when the push
// carries the group target attribute, so a message received in a group is
// answered in that group rather than as a DM to its author.
func resolveChannelReply(reply *config.MCPChannelReply, meta map[string]string, text string) (tool string, args map[string]any, ok bool) {
	msgParam := cmp.Or(reply.MessageParam, defaultMessageParam)
	route := func(r *config.MCPChannelReplyRoute, defaultMeta string) (string, map[string]any, bool) {
		if r == nil || r.Tool == "" || r.TargetParam == "" {
			return "", nil, false
		}
		target := meta[cmp.Or(r.TargetMeta, defaultMeta)]
		if target == "" {
			return "", nil, false
		}
		return r.Tool, map[string]any{r.TargetParam: target, msgParam: text}, true
	}
	if tool, args, ok := route(reply.Group, defaultGroupTargetMeta); ok {
		return tool, args, ok
	}
	return route(reply.User, defaultUserTargetMeta)
}

// channelReplyDelivered reports whether the model already delivered a reply
// through the channel itself during the turn: completedTools holds the full
// wire names (see mcpname.Tool) of tool calls that finished without
// error, and a call to either route tool or any configured suppress tool
// counts.
func channelReplyDelivered(reply *config.MCPChannelReply, channel string, completedTools map[string]struct{}) bool {
	names := make([]string, 0, 2+len(reply.SuppressTools))
	if reply.User != nil {
		names = append(names, reply.User.Tool)
	}
	if reply.Group != nil {
		names = append(names, reply.Group.Tool)
	}
	names = append(names, reply.SuppressTools...)
	for _, name := range names {
		if name == "" {
			continue
		}
		if _, ok := completedTools[mcpname.Tool(channel, name)]; ok {
			return true
		}
	}
	return false
}

// channelErrorReplyWanted reports whether a failed turn should notify the
// channel sender that something went wrong. Only channel-originated turns
// qualify, and cancellation is excluded: it is the operator stopping the
// turn (Esc, or CancelAll on shutdown), not a failure, and answering it
// would message every in-flight sender each time Crush quits.
func channelErrorReplyWanted(channel string, err error) bool {
	return channel != "" && !errors.Is(err, context.Canceled)
}

// discoverChannelReply scans the tool list of the MCP server named channel
// and attempts to find tools that can serve as reply routes. It looks for
// tools that:
//   - Accept a "message" (string) parameter
//   - AND accept a target parameter that matches a channel meta attribute
//     (e.g. "user_id" for "sender", "group_id" for "group")
//
// Returns nil when no suitable tool is found, which is a no-op fallback
// that preserves the current behaviour when the server has no obvious
// send-capable tools.
func discoverChannelReply(mgr *mcp.Manager, channel string) *config.MCPChannelReply {
	tools, ok := mgr.GetTools(channel)
	if !ok {
		return nil
	}
	return discoverReplyFromTools(tools)
}

// discoverReplyFromTools scans a slice of MCP tools and builds a reply
// config from any that look like message-sending tools. It is extracted
// so tests can call it without setting up global MCP state.
func discoverReplyFromTools(tools []*mcp.Tool) *config.MCPChannelReply {
	const msgParam = "message"
	var userTool, groupTool string
	var userTargetParam, groupTargetParam string

	for _, tool := range tools {
		if tool.Name == "" {
			continue
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			continue
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			continue
		}
		// Check for a "message" parameter (string type).
		msgProp, hasMsg := props[msgParam]
		if !hasMsg {
			continue
		}
		if msgMap, ok := msgProp.(map[string]any); !ok || msgMap["type"] != "string" {
			continue
		}

		// Check for a target parameter matching any known meta attribute.
		for meta, candidates := range targetMetaParams {
			for _, candidate := range candidates {
				prop, hasTarget := props[candidate]
				if !hasTarget {
					continue
				}
				if propMap, ok := prop.(map[string]any); ok && propMap["type"] == "string" {
					switch meta {
					case "sender":
						if userTool == "" {
							userTool = tool.Name
							userTargetParam = candidate
						}
					case "group":
						if groupTool == "" {
							groupTool = tool.Name
							groupTargetParam = candidate
						}
					}
				}
			}
		}
	}

	// Build the reply config from what we found.
	reply := &config.MCPChannelReply{
		MessageParam: msgParam,
	}
	if userTool != "" {
		reply.User = &config.MCPChannelReplyRoute{
			Tool:        userTool,
			TargetParam: userTargetParam,
		}
	}
	if groupTool != "" {
		reply.Group = &config.MCPChannelReplyRoute{
			Tool:        groupTool,
			TargetParam: groupTargetParam,
		}
	}
	if reply.User == nil && reply.Group == nil {
		return nil
	}
	return reply
}

// autoReplyDelivered is channelReplyDelivered with a nil guard, so a
// channel with no reply routes (neither configured nor discovered) never
// counts as already replied. It serves explicit and auto-discovered
// routes alike.
func autoReplyDelivered(reply *config.MCPChannelReply, channel string, completedTools map[string]struct{}) bool {
	if reply == nil {
		return false
	}
	return channelReplyDelivered(reply, channel, completedTools)
}

// skipsPermissionPrompts reports whether tool calls are being auto-approved
// rather than put in front of the user, which is what makes an
// auto-discovered reply route safe to use unasked.
func (a *sessionAgent) skipsPermissionPrompts() bool {
	return a.permissions != nil && a.permissions.PermissionMode().SkipsPrompts()
}

// channelReplyText is the assistant text a channel recipient gets back for
// a finished turn. A response that stopped before it was complete — cut
// off by the output token limit, refused, or abandoned by the provider —
// closes with a note, because the recipient sees only this text and would
// otherwise read a half answer as a whole one.
func channelReplyText(m *message.Message) string {
	var note string
	switch m.FinishReason() {
	case message.FinishReasonMaxTokens:
		note = "response cut off: the model reached its output token limit"
	case message.FinishReasonContentFilter:
		note = "response stopped: the provider's safety classifier refused to continue"
	case message.FinishReasonError:
		note = "the response ended before it was complete"
		if finish := m.FinishPart(); finish != nil && finish.Message != "" {
			note = finish.Message
		}
	default:
		return m.Content().String()
	}
	return strings.TrimSpace(m.Content().String()) + "\n\n(" + note + ")"
}

// replyOnChannel answers the channel a call came from once its last turn has
// ended, also when that failed: the sender sees nothing else.
func (a *sessionAgent) replyOnChannel(ctx context.Context, call SessionAgentCall, out turnOutcome) {
	a.sendChannelReply(ctx, call, channelReply(call, out), call.deliveredTools(out.completedTools))
}

// channelReply is what the sender gets for a call that ended with out, or "".
func channelReply(call SessionAgentCall, out turnOutcome) string {
	var last string
	switch {
	// The answer can be finished when only compacting after it failed.
	case out.assistant != nil && (out.err == nil || out.assistant.FinishReason() == message.FinishReasonEndTurn):
		last = channelReplyText(out.assistant)
	case out.err != nil && channelErrorReplyWanted(call.Channel, out.err):
		last = "Something went wrong while handling your message. Please try again."
	}
	return call.fullReply(last)
}

// sendChannelReply routes the final assistant text of a channel-originated
// turn back through the channel's configured reply tool. It is a no-op for
// local turns, channels without a channel_reply config, empty responses,
// and turns where the model already replied on the channel itself. Failures
// are logged and dropped: the turn has finished and there is no caller to
// return an error to.
//
// When the channel has no explicit channel_reply config, sendChannelReply
// falls back to auto-discovering the reply tools from the MCP server's tool
// list. This allows channels like Signal MCP to work without manual
// channel_reply configuration.
func (a *sessionAgent) sendChannelReply(ctx context.Context, call SessionAgentCall, text string, completedTools map[string]struct{}) {
	if call.Channel == "" || a.cfg == nil {
		return
	}
	mcpCfg, ok := a.cfg.Config().MCP[call.Channel]
	if !ok {
		return
	}

	// Use the explicit config when available, otherwise auto-discover.
	reply := mcpCfg.ChannelReply
	autoDiscovered := false
	if reply == nil {
		reply = discoverChannelReply(a.mcp, call.Channel)
		if reply == nil {
			return
		}
		autoDiscovered = true
	}

	if autoReplyDelivered(reply, call.Channel, completedTools) {
		slog.Debug("Channel reply already delivered by the model", "channel", call.Channel)
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	meta, _ := parseChannelMeta(call.Prompt)
	if meta == nil {
		slog.Warn("Channel reply skipped: prompt has no channel metadata", "channel", call.Channel)
		return
	}
	tool, args, ok := resolveChannelReply(reply, meta, text)
	if !ok {
		slog.Warn("Channel reply skipped: no reply route matches the push metadata", "channel", call.Channel)
		return
	}
	// An explicit channel_reply config is itself the consent to use the
	// tool for replies. An auto-discovered route, however, was not
	// explicitly opted into — only proceed when the user has turned tool
	// prompts off altogether (yolo or sysadmin mode), so someone who has
	// declined the tool in a normal turn does not get a message sent on
	// their behalf without consent.
	if autoDiscovered && !a.skipsPermissionPrompts() {
		slog.Info("Channel reply skipped: auto-discovered route requires yolo or sysadmin mode, or explicit channel_reply config",
			"channel", call.Channel, "tool", tool)
		return
	}
	input, err := json.Marshal(args)
	if err != nil {
		slog.Error("Channel reply skipped: failed to encode tool arguments", "channel", call.Channel, "tool", tool, "error", err)
		return
	}
	// Detach from the run context: the turn is complete, and a cancel
	// racing this send must not lose the reply.
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), channelReplyTimeout)
	defer cancel()
	result, err := a.mcp.RunTool(sendCtx, call.Channel, tool, string(input))
	if err != nil {
		slog.Error("Channel reply failed", "channel", call.Channel, "tool", tool, "error", err)
		return
	}
	if result.IsError {
		slog.Error("Channel reply failed", "channel", call.Channel, "tool", tool, "error", result.Content)
		return
	}
	slog.Info("Routed reply to originating channel", "channel", call.Channel, "tool", tool)
}
