package main

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ii/ghosttyd/internal/terminal"
	"github.com/ii/ghosttyd/internal/tunnel"
	"github.com/urfave/cli/v2"
)

var version = "dev"

func main() {
	app := &cli.App{
		Name:      "ghosttyd",
		Usage:     "Share your terminal over the web with a public URL",
		ArgsUsage: "[command] [args...]",
		Description: `Runs a command in a PTY and exposes it via a web terminal at a public URL.
Anyone with the link gets a live terminal session in their browser.

Examples:
  ghosttyd              # Share your shell at https://user-host.sharing.io
  ghosttyd htop         # Share htop (read-only by default makes sense here)
  ghosttyd -n demo bash # Custom URL: https://demo.sharing.io
  ghosttyd -l vim       # Local only: http://localhost:PORT`,
		Version:   version,
		Flags: []cli.Flag{
			&cli.IntFlag{
				Name:    "port",
				Aliases: []string{"p"},
				Usage:   "Local port (0 for auto)",
				Value:   0,
				EnvVars: []string{"GHOSTTYD_PORT"},
			},
			&cli.BoolFlag{
				Name:    "writable",
				Aliases: []string{"w"},
				Usage:   "Allow terminal input (default: true)",
				Value:   true,
			},
			&cli.StringFlag{
				Name:    "name",
				Aliases: []string{"n"},
				Usage:   "Tunnel name (e.g., 'myproject' -> https://myproject.sharing.io)",
				EnvVars: []string{"GHOSTTYD_NAME"},
			},
			&cli.StringFlag{
				Name:    "api-url",
				Usage:   "Tunnel API URL",
				Value:   "https://try.sharing.io",
				EnvVars: []string{"GHOSTTYD_API_URL"},
			},
			&cli.BoolFlag{
				Name:    "local",
				Aliases: []string{"l"},
				Usage:   "Local only, don't create tunnel",
				EnvVars: []string{"GHOSTTYD_LOCAL"},
			},
			&cli.StringFlag{
				Name:    "wireguard-key-file",
				Usage:   "WireGuard private key file (created if missing)",
				Value:   defaultKeyFile(),
				EnvVars: []string{"GHOSTTYD_WG_KEY_FILE"},
			},
			&cli.BoolFlag{
				Name:    "verbose",
				
				Usage:   "Verbose logging",
				EnvVars: []string{"GHOSTTYD_VERBOSE"},
			},
		},
		Action: run,
	}

	if err := app.Run(os.Args); err != nil {
		log.Fatal(err)
	}
}

func defaultKeyFile() string {
	home, _ := os.UserHomeDir()
	return home + "/.config/ghosttyd/wireguard.key"
}

func run(c *cli.Context) error {
	if c.NArg() < 1 {
		// Default to user's shell
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		return runWithCommand(c, shell)
	}

	cmd := c.Args().First()
	args := c.Args().Tail()
	return runWithCommand(c, cmd, args...)
}

func runWithCommand(c *cli.Context, command string, args ...string) error {
	ctx := c.Context

	port := c.Int("port")
	localOnly := c.Bool("local")
	tunnelName := c.String("name")
	apiURL := c.String("api-url")
	keyFile := c.String("wireguard-key-file")
	verbose := c.Bool("verbose")

	// Generate default tunnel name if not specified
	if tunnelName == "" && !localOnly {
		tunnelName = generateDefaultName()
	}

	// Create terminal server
	srv, err := terminal.NewServer(terminal.Config{
		Port:     port,
		Command:  command,
		Args:     args,
		Writable: c.Bool("writable"),
		Verbose:  verbose,
	})
	if err != nil {
		return fmt.Errorf("failed to create terminal server: %w", err)
	}

	// Bind first to get the actual port
	if err := srv.Bind(); err != nil {
		return fmt.Errorf("failed to bind terminal server: %w", err)
	}

	// Start serving in background
	go func() {
		if err := srv.Serve(); err != nil {
			log.Printf("Terminal server error: %v", err)
		}
	}()

	actualPort := srv.Port()
	fmt.Printf("Terminal server running on http://localhost:%d\n", actualPort)

	var tunnelURL string
	if !localOnly {
		// Start tunnel
		t, err := tunnel.New(tunnel.Config{
			Name:      tunnelName,
			APIURL:    apiURL,
			LocalAddr: fmt.Sprintf("localhost:%d", actualPort),
			KeyFile:   keyFile,
			Verbose:   verbose,
		})
		if err != nil {
			return fmt.Errorf("failed to create tunnel: %w", err)
		}

		tunnelURL, err = t.Start(ctx)
		if err != nil {
			return fmt.Errorf("failed to start tunnel: %w", err)
		}

		fmt.Printf("\nTunnel ready: %s\n", tunnelURL)
	}

	// Wait for interrupt
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	fmt.Println("\nShutting down...")
	srv.Stop()
	return nil
}

func generateDefaultName() string {
	user := os.Getenv("USER")
	if user == "" {
		user = "user"
	}

	host, _ := os.Hostname()
	if host == "" {
		host = "local"
	}
	// Take first part of hostname
	if idx := strings.Index(host, "."); idx > 0 {
		host = host[:idx]
	}

	name := strings.ToLower(user + "-" + host)
	// Sanitize: only lowercase alphanumeric and hyphens
	var sanitized strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			sanitized.WriteRune(r)
		} else if r >= 'A' && r <= 'Z' {
			sanitized.WriteRune(r + 32) // lowercase
		} else {
			sanitized.WriteRune('-')
		}
	}

	result := sanitized.String()
	// Trim to 32 chars
	if len(result) > 32 {
		result = result[:32]
	}
	// Remove trailing hyphens
	result = strings.TrimRight(result, "-")

	return result
}
