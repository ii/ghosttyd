package tunnel

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"cdr.dev/slog"
	"cdr.dev/slog/sloggers/sloghuman"
	"github.com/coder/wgtunnel/tunnelsdk"
)

type Config struct {
	Name      string
	APIURL    string
	LocalAddr string
	KeyFile   string
	Verbose   bool
}

type Tunnel struct {
	config    Config
	tunnel    *tunnelsdk.Tunnel
	ctx       context.Context
	cancel    context.CancelFunc
	log       slog.Logger
}

func New(cfg Config) (*Tunnel, error) {
	// Ensure key file directory exists
	keyDir := filepath.Dir(cfg.KeyFile)
	if err := os.MkdirAll(keyDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create key directory: %w", err)
	}

	log := slog.Make(sloghuman.Sink(os.Stdout))
	if !cfg.Verbose {
		log = slog.Make() // no-op logger
	}

	return &Tunnel{
		config: cfg,
		log:    log,
	}, nil
}

func (t *Tunnel) Start(ctx context.Context) (string, error) {
	t.ctx, t.cancel = context.WithCancel(ctx)

	// Load or generate WireGuard key
	key, err := loadOrGenerateKey(t.config.KeyFile)
	if err != nil {
		return "", fmt.Errorf("failed to load/generate key: %w", err)
	}

	apiURL, err := url.Parse(t.config.APIURL)
	if err != nil {
		return "", fmt.Errorf("invalid API URL: %w", err)
	}

	client := tunnelsdk.New(apiURL)

	// Launch the tunnel
	tunnel, err := client.LaunchTunnel(t.ctx, tunnelsdk.TunnelConfig{
		Log:        t.log,
		Version:    tunnelsdk.TunnelVersionLatest,
		PrivateKey: key,
		Name:       t.config.Name,
	})
	if err != nil {
		return "", fmt.Errorf("failed to launch tunnel: %w", err)
	}
	t.tunnel = tunnel

	// Get the tunnel URL
	tunnelURL := tunnel.URL.String()

	// Start proxying connections in background
	go t.proxyConnections()

	return tunnelURL, nil
}

func (t *Tunnel) proxyConnections() {
	for {
		select {
		case <-t.ctx.Done():
			return
		default:
		}

		conn, err := t.tunnel.Listener.Accept()
		if err != nil {
			if t.ctx.Err() != nil {
				return // Context cancelled, clean shutdown
			}
			t.log.Warn(t.ctx, "failed to accept tunnel connection", slog.Error(err))
			continue
		}

		go t.handleConnection(conn)
	}
}

func (t *Tunnel) handleConnection(tunnelConn net.Conn) {
	defer tunnelConn.Close()

	// Connect to local service
	localConn, err := net.DialTimeout("tcp", t.config.LocalAddr, 5*time.Second)
	if err != nil {
		t.log.Warn(t.ctx, "failed to connect to local service",
			slog.F("addr", t.config.LocalAddr),
			slog.Error(err))
		return
	}
	defer localConn.Close()

	// Bidirectional copy
	done := make(chan struct{}, 2)

	go func() {
		io.Copy(tunnelConn, localConn)
		done <- struct{}{}
	}()

	go func() {
		io.Copy(localConn, tunnelConn)
		done <- struct{}{}
	}()

	select {
	case <-done:
	case <-t.ctx.Done():
	}
}

func (t *Tunnel) Stop() {
	if t.cancel != nil {
		t.cancel()
	}
	if t.tunnel != nil {
		t.tunnel.Close()
	}
}

func (t *Tunnel) Wait() <-chan struct{} {
	if t.tunnel != nil {
		return t.tunnel.Wait()
	}
	return nil
}

func loadOrGenerateKey(keyFile string) (tunnelsdk.Key, error) {
	// Try to load existing key
	data, err := os.ReadFile(keyFile)
	if err == nil {
		key, err := tunnelsdk.ParsePrivateKey(string(data))
		if err == nil {
			return key, nil
		}
	}

	// Generate new key
	key, err := tunnelsdk.GeneratePrivateKey()
	if err != nil {
		return tunnelsdk.Key{}, fmt.Errorf("failed to generate key: %w", err)
	}

	// Save key
	if err := os.WriteFile(keyFile, []byte(key.String()), 0600); err != nil {
		return tunnelsdk.Key{}, fmt.Errorf("failed to save key: %w", err)
	}

	return key, nil
}
