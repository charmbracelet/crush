// Package sdk drives Crush, Charm's AI coding agent, from Go programs over
// the Crush client/server protocol.
//
// There are two ways in. [Connect] talks to a Crush server that is already
// running, such as the one the crush CLI starts on demand. [StartServer]
// runs a private server from the crush binary and stops it again on
// [Client.Close], which is how an application embeds Crush.
//
// Everything the agent does happens in a [Workspace], a project directory
// the server hosts. A workspace holds sessions, and a session holds one
// conversation with the agent:
//
//	client, err := sdk.StartServer(ctx, sdk.ServerOptions{})
//	if err != nil {
//		return err
//	}
//	defer client.Close()
//
//	ws, err := client.OpenWorkspace(ctx, "/path/to/project", sdk.WorkspaceOptions{
//		PermissionMode: sdk.PermissionModeYolo,
//	})
//	if err != nil {
//		return err
//	}
//
//	sess, err := ws.NewSession(ctx, "Docs")
//	if err != nil {
//		return err
//	}
//	reply, err := ws.Prompt(ctx, sess.ID, "Summarize the README")
//
// [Workspace.Events] streams messages, permission requests, questions and
// run completions as they happen, for applications that show the agent's
// work live or answer its prompts.
//
// SDK releases are tagged sdk/vX.Y.Z together with Crush vX.Y.Z. Use the
// SDK version that matches the crush binary or server you talk to.
package sdk
