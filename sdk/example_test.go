package sdk_test

import (
	"context"
	"fmt"
	"log"

	"charm.land/crush/sdk"
)

func ExampleStartServer() {
	ctx := context.Background()

	client, err := sdk.StartServer(ctx, sdk.ServerOptions{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	ws, err := client.OpenWorkspace(ctx, ".", sdk.WorkspaceOptions{
		PermissionMode: sdk.PermissionModeYolo,
	})
	if err != nil {
		log.Fatal(err)
	}

	sess, err := ws.NewSession(ctx, "")
	if err != nil {
		log.Fatal(err)
	}
	reply, err := ws.Prompt(ctx, sess.ID, "What does this project do?")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(reply)
}

func ExampleWorkspace_Events() {
	ctx := context.Background()

	client, err := sdk.Connect(ctx, "")
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	ws, err := client.OpenWorkspace(ctx, ".", sdk.WorkspaceOptions{})
	if err != nil {
		log.Fatal(err)
	}
	sess, err := ws.NewSession(ctx, "")
	if err != nil {
		log.Fatal(err)
	}

	// Subscribe before sending, so no event of the run is missed.
	events, err := ws.Events(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if err := ws.ViewSession(ctx, sess.ID); err != nil {
		log.Fatal(err)
	}
	runID, err := ws.Send(ctx, sess.ID, "Add a test for the parser")
	if err != nil {
		log.Fatal(err)
	}

	for ev := range events {
		switch e := ev.(type) {
		case sdk.PermissionEvent:
			fmt.Printf("Allowing %s: %s\n", e.Request.ToolName, e.Request.Description)
			if err := ws.AnswerPermission(ctx, e.Request, sdk.Allow); err != nil {
				log.Fatal(err)
			}
		case sdk.ToolProgressEvent:
			fmt.Print(e.Output)
		case sdk.RunCompleteEvent:
			if e.RunID == runID {
				fmt.Println(e.Text)
				return
			}
		}
	}
}
