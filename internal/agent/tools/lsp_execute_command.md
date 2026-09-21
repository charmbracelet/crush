Execute a named command on the language server via LSP `workspace/executeCommand`. Prefer this over hand-editing files when the server registers a command that does what you need (e.g. refactoring or code actions the server owns): the server performs the change itself, using its own conventions.

The command identifier must match one of the server's registered commands (`executeCommandProvider.commands`). The protocol gives servers no way to describe what a command's arguments are, so only use commands whose argument shape you already know from documentation or skills.

Server-side effects (typically `workspace/applyEdit`) are applied directly by the server. Changed files are listed in the output, and diagnostics for them are appended.
