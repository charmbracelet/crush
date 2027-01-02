---
title: Events and prompts
summary: Send prompts, follow the agent live, and answer its permission requests and questions.
description: Use Prompt and Send, stream workspace events, handle message, run complete, permission and question events, cancel runs, and tell the agent what the user has open.
tags: SDK, events, prompts, permissions, questions, host context
---

## Sending prompts

There are two ways to send a prompt.

`ws.Prompt` sends it and waits for the run to end, then returns the agent's
final reply:

```go
reply, err := ws.Prompt(ctx, sess.ID, "Add a test for the parser")
```

If `ctx` ends first, `Prompt` cancels the run. A run cancelled some other way,
for example from the TUI, returns `sdk.ErrRunCancelled`.

`ws.Send` sends it and returns at once with the run's ID. Use it when you follow
the run through events yourself:

```go
runID, err := ws.Send(ctx, sess.ID, "Add a test for the parser")
```

A prompt for a session that is already running waits in its queue. Both can
take attachments, such as images:

```go
reply, err := ws.Prompt(ctx, sess.ID, "What's in this screenshot?", sdk.Attachment{
	FileName: "screen.png",
	MimeType: "image/png",
	Content:  png,
})
```

The first prompt starts the workspace's agent. If no provider is set up, it
fails with `sdk.ErrAgentNotReady`. `ws.Agent` tells you whether the agent is
ready, busy, and which model it uses.

`ws.Cancel(ctx, sessionID)` stops a session's run and drops its queued
prompts.

## Events

`ws.Events` streams everything that happens in the workspace, for every
session, until its context ends:

```go
events, err := ws.Events(ctx)
if err != nil {
	return err
}
for ev := range events {
	switch e := ev.(type) {
	case sdk.MessageEvent:
		if e.Message.Role == sdk.RoleAssistant {
			fmt.Print(e.Message.Text())
		}
	case sdk.RunCompleteEvent:
		fmt.Println("done:", e.Text)
	}
}
```

Subscribe before you send a prompt, so you can't miss its events.

| Event               | What happened                                                                          |
| ------------------- | -------------------------------------------------------------------------------------- |
| `MessageEvent`      | A message was created, updated or deleted. A streaming reply arrives as many updates. |
| `SessionEvent`      | A session was created, updated (new title, more tokens) or deleted.                   |
| `RunCompleteEvent`  | A run ended. It carries the final reply, and `Error` or `Cancelled` if it failed.     |
| `AgentErrorEvent`   | The agent hit an error, such as a provider failing.                                    |
| `PermissionEvent`   | The agent wants to run a tool and is waiting for an answer.                           |
| `QuestionEvent`     | The agent asked the user questions and is waiting for answers.                        |
| `ToolProgressEvent` | Live output from a running tool, like a shell command.                                 |
| `PermissionResolvedEvent` | A permission request was answered, by any client, or withdrawn.                  |
| `QuestionResolvedEvent`   | A question request was answered or dismissed, by any client.                     |
| `ClientSessionEvent`      | A client of the workspace now views another session. `client.ID()` is yours.    |
| `HostThemeEvent`          | The host theme was set or cleared.                                               |
| `UnknownEvent`      | An event this SDK version doesn't know. You can ignore it.                            |

Each `MessageEvent` carries the whole message so far, not just what is new. A
`RunCompleteEvent` arrives exactly once per run, and its `RunID` matches the
one `Send` returned.

The channel closes when the context ends or the workspace closes. It also
closes if the connection to the server drops, or if you fall more than 1024
events behind, because events were lost then. Re-read what you show, such as the
session's messages, and call `Events` again. The workspace reconnects to the
server on its own.

## Permissions

Unless the workspace runs in yolo or sysadmin mode, the agent asks before it
does anything that isn't known to be safe, and the run waits for an answer:

```go
case sdk.PermissionEvent:
	r := e.Request
	fmt.Printf("%s wants to %s: %s\n", r.ToolName, r.Action, r.Description)
	err := ws.AnswerPermission(ctx, r, sdk.Allow)
```

The answers are `sdk.Allow`, `sdk.AllowForSession` (allow this and later
requests from the session for the same tool, action and path) and `sdk.Deny`. `r.Danger` explains why an
action is dangerous, when it is.

Other ways to skip the prompts:

- `ws.AutoApprove(ctx, sessionID)` allows everything one session asks for, as
  `crush run` does.
- `ws.SetPermissionMode(ctx, mode)` changes the mode for the whole workspace.

## Questions

In an `Interactive` workspace the agent can ask the user questions, and so it
can when a TUI shares the workspace. Answer them or dismiss them, or the run
waits. In a workspace that isn't `Interactive`, `Prompt` dismisses the questions
of its own session for you.

```go
case sdk.QuestionEvent:
	var answers []sdk.QuestionAnswer
	for _, q := range e.Request.Questions {
		switch q.Type {
		case "yes_no":
			yes := true
			answers = append(answers, sdk.QuestionAnswer{QuestionID: q.ID, Yes: &yes})
		case "single_choice", "multi_choice":
			answers = append(answers, sdk.QuestionAnswer{QuestionID: q.ID, SelectedIDs: []string{q.Choices[0].ID}})
		case "free_text":
			answers = append(answers, sdk.QuestionAnswer{QuestionID: q.ID, Text: "Use the default."})
		}
	}
	err := ws.AnswerQuestion(ctx, e.Request.ID, answers)
```

`ws.CancelQuestion(ctx, requestID)` dismisses the questions, which ends the
agent's turn.

## Which session you're viewing

When several clients share a workspace, the server sends permission requests and
questions only to the clients viewing the session they belong to. Tell it which
one you show:

```go
err := ws.ViewSession(ctx, sess.ID)
```

`Prompt` does this for you. Until you call it, you get requests from every
session. Pass `""` when you show no session.

A client views one session at a time in a workspace. To follow prompts in
several sessions at once, such as parallel `Prompt` calls, give each session its
own client.

## Telling the agent what the user sees

An editor can tell the agent which files are open and where the cursor is, so
"this function" means what the user is looking at:

```go
err := ws.SetHostContext(ctx, sdk.HostContext{
	OpenFiles:  []string{"main.go", "parser.go"},
	ActiveFile: "parser.go",
	Line:       42,
})
```

The agent gets it with each prompt. Set it again whenever it changes. It only
works once the agent is ready, so set it after the first prompt or once
`ws.Agent` reports `Ready`.

`ws.AddNote` tells the agent something for the session's next prompt without
starting a run, such as why the user turned down an edit:

```go
err := ws.AddNote(ctx, sess.ID, "The user turned down the edit to parser.go.")
```

## Matching the host's theme

`ws.SetTheme` makes every Crush client of the workspace use your application's
colors. Pass `nil` to go back to Crush's own theme:

```go
err := ws.SetTheme(ctx, &sdk.HostTheme{
	Name:    "Joy dark",
	Source:  "joy",
	Palette: map[string]string{"primary": "#6b50ff", "bg_base": "#201f26"},
	Syntax:  map[string]string{"keyword": "#ff6dc0"},
})
```

Colors are `#rgb`, `#rrggbb`, an ANSI index or a CharmTone name, and keys Crush
doesn't know are ignored. The theme lives only as long as the workspace.
