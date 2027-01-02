# Crush Go SDK

Drive [Crush](https://github.com/charmbracelet/crush) from Go programs, or
embed it in your own application.

```bash
go get charm.land/crush/sdk@v1.0.0
```

Use the SDK version that matches your `crush`: Crush `vX.Y.Z` is released
with SDK `sdk/vX.Y.Z`.

```go
client, err := sdk.StartServer(ctx, sdk.ServerOptions{})
if err != nil {
	return err
}
defer client.Close()

ws, err := client.OpenWorkspace(ctx, ".", sdk.WorkspaceOptions{
	PermissionMode: sdk.PermissionModeYolo,
})
if err != nil {
	return err
}

sess, err := ws.NewSession(ctx, "")
if err != nil {
	return err
}
reply, err := ws.Prompt(ctx, sess.ID, "What does this project do?")
```

- Guide: [crush.charm.land/sdk](https://crush.charm.land/sdk)
- Reference: [pkg.go.dev/charm.land/crush/sdk](https://pkg.go.dev/charm.land/crush/sdk)

## Development

The SDK is its own Go module. Its tests run against a fake server, plus a
real one when `CRUSH_BINARY` names a crush binary:

```bash
go build -o /tmp/crush .
cd sdk && CRUSH_BINARY=/tmp/crush go test ./...
```

`testdata/wire` holds what the server sends and `testdata/requests` what the
SDK sends. After an intended change to either, regenerate them:

```bash
go test ./internal/server -run TestSDKWire -update
cd sdk && go test -run TestRequests -update
```
