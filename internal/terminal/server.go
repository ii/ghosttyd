package terminal

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
)

//go:embed assets/*
var assets embed.FS

type Config struct {
	Port     int
	Command  string
	Args     []string
	Writable bool
	Verbose  bool
}

type Server struct {
	config   Config
	server   *http.Server
	listener net.Listener
	port     int
	upgrader websocket.Upgrader
	sessions sync.Map // map[*websocket.Conn]*session
}

// Port returns the actual port the server is listening on
func (s *Server) Port() int {
	return s.port
}

type session struct {
	ptmx *os.File
	cmd  *exec.Cmd
}

type resizeMsg struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

func NewServer(cfg Config) (*Server, error) {
	s := &Server{
		config: cfg,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				return true // Allow all origins for simplicity
			},
		},
	}
	return s, nil
}

// Bind creates the listener and returns the actual port (useful when port=0)
func (s *Server) Bind() error {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", s.config.Port))
	if err != nil {
		return fmt.Errorf("failed to listen: %w", err)
	}
	s.listener = listener
	s.port = listener.Addr().(*net.TCPAddr).Port

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/dist/", s.handleAssets)
	mux.HandleFunc("/ghostty-vt.wasm", s.handleWasm)
	mux.HandleFunc("/ws", s.handleWebSocket)
	s.server = &http.Server{Handler: mux}

	return nil
}

// Serve starts the HTTP server (blocks until stopped)
func (s *Server) Serve() error {
	if s.listener == nil {
		return fmt.Errorf("must call Bind() before Serve()")
	}
	return s.server.Serve(s.listener)
}

// Start binds and serves (convenience method)
func (s *Server) Start() error {
	if err := s.Bind(); err != nil {
		return err
	}
	return s.Serve()
}

func (s *Server) Stop() {
	if s.server != nil {
		s.server.Close()
	}
	// Kill all sessions
	s.sessions.Range(func(key, value interface{}) bool {
		if sess, ok := value.(*session); ok {
			sess.cmd.Process.Kill()
			sess.ptmx.Close()
		}
		return true
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}

	data, err := assets.ReadFile("assets/index.html")
	if err != nil {
		// Fallback to embedded template
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(indexHTML))
		return
	}
	w.Header().Set("Content-Type", "text/html")
	w.Write(data)
}

func (s *Server) handleAssets(w http.ResponseWriter, r *http.Request) {
	path := "assets" + r.URL.Path[5:] // strip "/dist/"
	data, err := assets.ReadFile(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Set content type
	switch {
	case len(path) > 3 && path[len(path)-3:] == ".js":
		w.Header().Set("Content-Type", "application/javascript")
	case len(path) > 5 && path[len(path)-5:] == ".wasm":
		w.Header().Set("Content-Type", "application/wasm")
	case len(path) > 4 && path[len(path)-4:] == ".css":
		w.Header().Set("Content-Type", "text/css")
	}

	w.Write(data)
}

func (s *Server) handleWasm(w http.ResponseWriter, r *http.Request) {
	data, err := assets.ReadFile("assets/ghostty-vt.wasm")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/wasm")
	w.Write(data)
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("WebSocket upgrade failed: %v", err)
		return
	}
	defer conn.Close()

	// Get initial size from query params
	cols := 80
	rows := 24
	if c := r.URL.Query().Get("cols"); c != "" {
		fmt.Sscanf(c, "%d", &cols)
	}
	if r := r.URL.Query().Get("rows"); r != "" {
		fmt.Sscanf(r, "%d", &rows)
	}

	// Start PTY
	cmd := exec.Command(s.config.Command, s.config.Args...)
	cmd.Env = append(os.Environ(),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
	)

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{
		Cols: uint16(cols),
		Rows: uint16(rows),
	})
	if err != nil {
		log.Printf("Failed to start PTY: %v", err)
		conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf("Error: %v\r\n", err)))
		return
	}
	defer ptmx.Close()

	sess := &session{ptmx: ptmx, cmd: cmd}
	s.sessions.Store(conn, sess)
	defer s.sessions.Delete(conn)

	// PTY -> WebSocket
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			if err != nil {
				if err != io.EOF {
					if s.config.Verbose {
						log.Printf("PTY read error: %v", err)
					}
				}
				conn.Close()
				return
			}
			if err := conn.WriteMessage(websocket.TextMessage, buf[:n]); err != nil {
				return
			}
		}
	}()

	// WebSocket -> PTY
	for {
		_, message, err := conn.ReadMessage()
		if err != nil {
			break
		}

		// Check for resize message
		if len(message) > 0 && message[0] == '{' {
			var msg resizeMsg
			if err := json.Unmarshal(message, &msg); err == nil && msg.Type == "resize" {
				s.resizePty(ptmx, msg.Cols, msg.Rows)
				continue
			}
		}

		// Write to PTY
		if s.config.Writable {
			ptmx.Write(message)
		}
	}

	// Wait for command to exit
	cmd.Wait()
}

func (s *Server) resizePty(f *os.File, cols, rows int) {
	syscall.Syscall(
		syscall.SYS_IOCTL,
		f.Fd(),
		syscall.TIOCSWINSZ,
		uintptr(unsafe.Pointer(&struct {
			rows, cols, xpixel, ypixel uint16
		}{uint16(rows), uint16(cols), 0, 0})),
	)
}

// Fallback HTML if assets not embedded
const indexHTML = `<!DOCTYPE html>
<html>
<head>
  <meta charset="UTF-8">
  <title>ghosttyd</title>
  <style>
    body { margin: 0; background: #1e1e1e; }
    #terminal { width: 100vw; height: 100vh; }
  </style>
</head>
<body>
  <div id="terminal"></div>
  <script type="module">
    import { init, Terminal, FitAddon } from '/dist/ghostty-web.js';

    await init();
    const term = new Terminal({
      fontFamily: 'monospace',
      fontSize: 14,
      theme: { background: '#1e1e1e', foreground: '#d4d4d4' },
    });

    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    await term.open(document.getElementById('terminal'));
    fitAddon.fit();

    const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const ws = new WebSocket(protocol + '//' + location.host + '/ws?cols=' + term.cols + '&rows=' + term.rows);

    ws.onmessage = (e) => term.write(e.data);
    ws.onclose = () => term.write('\r\n[Disconnected]\r\n');

    term.onData((data) => ws.send(data));
    term.onResize(({cols, rows}) => ws.send(JSON.stringify({type: 'resize', cols, rows})));

    window.addEventListener('resize', () => fitAddon.fit());
  </script>
</body>
</html>`
