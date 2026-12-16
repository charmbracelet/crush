package app

import (
	"context"

	"github.com/charmbracelet/crush/internal/credprompt"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/sshaskpass"
)

// promptShellEnv returns the environment entry that tags a command with an app's prompt scope.
func promptShellEnv(scope string) []string {
	return []string{credprompt.ScopeEnv + "=" + scope}
}

// scopePrompts gives the app its own ssh and gpg prompt services, which get the prompts of commands tagged with scope until shutdown.
func (app *App) scopePrompts(scope string) {
	app.shellEnv = promptShellEnv(scope)
	app.SSHPrompts = sshaskpass.NewPrompts()
	app.PinentryPrompts = pinentry.NewPrompts()
	unregisterSSH := sshaskpass.RegisterScope(scope, app.SSHPrompts)
	unregisterPinentry := pinentry.RegisterScope(scope, app.PinentryPrompts)
	app.cleanupFuncs = append(app.cleanupFuncs, func(context.Context) error {
		unregisterSSH()
		unregisterPinentry()
		return nil
	})
}

// ShellEnv returns the entries that route the ssh and gpg prompts of a command run for the app to it, for [shell.WithEnv].
func (app *App) ShellEnv() []string {
	return app.shellEnv
}
