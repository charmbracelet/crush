package cmd

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	crushlog "github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/server"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
)

var (
	serverHost        string
	serverAllowRemote bool
)

func init() {
	serverCmd.Flags().StringVarP(&serverHost, "host", "H", server.DefaultHost(), "Server host  (HTTP, TCP or Unix socket)")
	serverCmd.Flags().BoolVar(&serverAllowRemote, "allow-remote", false, "Allow a TCP host other machines can reach (traffic is not encrypted)")
	rootCmd.AddCommand(serverCmd)
}

var serverCmd = &cobra.Command{
	Use:   "server",
	Short: "Start the Crush server",
	Long: `Start the Crush server.

Usage:

  # Serve over HTTP
  crush server --host http://127.0.0.1:8080

  # Serve over TCP
  crush server --host tcp://127.0.0.1:8080

  # Serve over a Unix socket (default)
  crush server --host unix:///tmp/crush.sock

Only you can connect to a Unix socket or named pipe. Over TCP, clients need
the server's token. The server makes a new one each time it starts, and
clients you run on the same machine find it on their own. To connect from
another machine, set the same CRUSH_SERVER_AUTH_TOKEN on both.

Whoever has the token can run commands as you, and traffic isn't encrypted,
so a TCP host must be a loopback address unless --allow-remote is given.

While the server is running, browse the HTTP API docs at /v1/docs/
(e.g. http://127.0.0.1:8080/v1/docs/). The OpenAPI 3.1 spec is served
at /v1/docs/openapi.json.

The server keeps running until it is stopped (Ctrl+C, SIGTERM, or a
shutdown request), and its workspaces remain hosted after their clients
detach or exit. That supports headless workflows; delete a workspace
explicitly to close it. Unlike a server a client spawns on demand, one
started this way does not reap itself or its workspaces when idle.
`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		spawned := takeSpawnedMarker()
		token := takeServerToken()

		dataDir, err := cmd.Flags().GetString("data-dir")
		if err != nil {
			return fmt.Errorf("failed to get data directory: %v", err)
		}
		debug, err := cmd.Flags().GetBool("debug")
		if err != nil {
			return fmt.Errorf("failed to get debug flag: %v", err)
		}

		cfg, err := config.Load(cmd.Context(), config.GlobalWorkspaceDir(), dataDir, debug)
		if err != nil {
			return fmt.Errorf("failed to load configuration: %v", err)
		}
		cfg.Config().Options.Experimental.ExportEnv()
		cfg.ExportEnvToProcess() // the global config's env block, as if the starting shell exported it

		hostURL, err := server.ParseHostURL(serverHost)
		if err != nil {
			return fmt.Errorf("invalid server host: %v", err)
		}
		if !serverAllowRemote {
			if err := server.CheckLoopback(cmd.Context(), hostURL); err != nil {
				return err
			}
		}

		logFile := serverLogFile(hostURL)

		if term.IsTerminal(os.Stderr.Fd()) {
			crushlog.Setup(logFile, debug, os.Stderr)
		} else {
			crushlog.Setup(logFile, debug)
		}

		srv := server.NewServer(cfg, hostURL.Scheme, hostURL.Host)
		srv.SetLogger(slog.Default())
		if server.NeedsToken(hostURL) {
			if _, err := perHostServerDir(hostURL); err != nil {
				return err
			}
			tokenFile := serverTokenFile(hostURL)
			if err := srv.RequireToken(cmp.Or(token, rand.Text()), tokenFile); err != nil {
				return fmt.Errorf("invalid %s: %w", server.TokenEnv, err)
			}
			slog.Info("Clients need the server's token to connect", "token_file", tokenFile)
		}
		if !spawned {
			// Started explicitly: keep running when idle and keep hosted
			// workspaces open for headless work whose caller exits.
			srv.DisableIdleShutdown()
			srv.DisableWorkspaceAutoClose()
		}
		slog.Info("Starting Crush server...", "addr", serverHost)

		errch := make(chan error, 1)
		go func() {
			errch <- srv.ListenAndServe()
		}()

		if err = awaitStop(cmd.Context(), srv, errch); err != nil {
			if !errors.Is(err, server.ErrServerClosed) {
				_ = srv.Close()
				slog.Error("Server error", "error", err)
				return fmt.Errorf("server error: %v", err)
			}
		}

		if errors.Is(err, server.ErrServerClosed) {
			return nil
		}

		// The signal already cancelled cmd.Context(); detach so the
		// shutdown gets its full budget instead of none.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(cmd.Context()), 15*time.Second)
		defer cancel()

		slog.Info("Shutting down...")

		if err := srv.Shutdown(ctx); err != nil {
			slog.Error("Failed to shutdown server", "error", err)
			return fmt.Errorf("failed to shutdown server: %v", err)
		}

		return nil
	},
}

// takeSpawnedMarker reports whether a client spawned us and unsets the marker so children don't inherit it.
func takeSpawnedMarker() bool {
	spawned := os.Getenv(spawnedServerEnv) != ""
	_ = os.Unsetenv(spawnedServerEnv)
	return spawned
}

// takeServerToken returns the token the user set, if any, and unsets it so the agent's commands don't inherit it.
func takeServerToken() string {
	token := strings.TrimSpace(os.Getenv(server.TokenEnv))
	_ = os.Unsetenv(server.TokenEnv)
	return token
}

// awaitStop blocks until the root context is cancelled by a termination
// signal, returning nil, or the server stops on its own, returning its
// error. A server has no terminal to lose, so SIGHUP reloads config here
// instead of stopping it, and is ignored once a stop has begun.
func awaitStop(ctx context.Context, srv *server.Server, errch <-chan error) error {
	signal.Reset(syscall.SIGHUP)
	hupch := make(chan os.Signal, 1)
	signal.Notify(hupch, syscall.SIGHUP)
	defer signal.Stop(hupch)

	for {
		select {
		case <-hupch:
			slog.Info("Received SIGHUP, reloading config...")
			reloadCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := srv.ReloadConfig(reloadCtx); err != nil {
				slog.Error("Failed to reload config", "error", err)
			}
			cancel()
		case <-ctx.Done():
			// On its own, the deferred Stop would give SIGHUP back its
			// default action, and a late one (the terminal closing after
			// Ctrl+C, say) would kill the process mid-shutdown.
			signal.Ignore(syscall.SIGHUP)
			slog.Info("Received termination signal...")
			return nil
		case err := <-errch:
			return err
		}
	}
}
