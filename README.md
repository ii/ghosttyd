# ghosttyd

**Share your terminal over the web with a public URL in one command.**

```bash
$ ghosttyd
Terminal server running on http://localhost:37081
Tunnel ready: https://hh-bluefin.sharing.io
```

Anyone with the link gets a live terminal session in their browser. Uses [ghostty-web](https://github.com/coder/ghostty-web) for GPU-accelerated terminal rendering and WireGuard for secure tunneling.

Like [ttyd](https://github.com/tsl0922/ttyd) meets [ngrok](https://ngrok.com), but simpler.

## Usage

```bash
# Run a shell (default: $SHELL)
ghosttyd

# Run a specific command
ghosttyd bash
ghosttyd tmux new -A -s dev
ghosttyd vim myfile.txt

# With tunnel (auto-generates name from user-hostname)
ghosttyd bash
# → https://hh-bluefin.sharing.io

# Custom tunnel name
ghosttyd --name myproject bash
# → https://myproject.sharing.io

# Local only (no tunnel)
ghosttyd --local bash
# → http://localhost:7681
```

## Options

```
--port, -p       Local port (default: 7681)
--name, -n       Tunnel name (e.g., 'myproject' -> https://myproject.sharing.io)
--api-url        Tunnel API URL (default: https://try.sharing.io)
--local, -l      Local only, don't create tunnel
--writable, -w   Allow terminal input (default: true)
--verbose, -v    Verbose logging
```

## Building

### 1. Build ghostty-web assets

Requires [Zig](https://ziglang.org/) and [Bun](https://bun.sh/):

```bash
git clone https://github.com/coder/ghostty-web
cd ghostty-web
bun install
bun run build
```

Copy the built assets:
```bash
cp dist/ghostty-web.js /path/to/ghosttyd/internal/terminal/assets/
cp ghostty-vt.wasm /path/to/ghosttyd/internal/terminal/assets/
```

### 2. Build ghosttyd

```bash
cd ghosttyd
go build -o ghosttyd ./cmd/ghosttyd
```

## Architecture

```
┌──────────────────────────────────────────────────────────┐
│                 ghosttyd [flags] <command>                │
├──────────────────────────────────────────────────────────┤
│  Terminal Server                                         │
│  ├─ Serves ghostty-web UI on localhost:7681              │
│  ├─ WebSocket /ws → PTY (creack/pty)                     │
│  └─ Runs <command> in PTY                                │
├──────────────────────────────────────────────────────────┤
│  Tunnel Client (optional)                                │
│  ├─ Connects to try.sharing.io via WireGuard             │
│  ├─ Exposes localhost:7681 → https://name.sharing.io     │
│  └─ Uses tunnelsdk from wgtunnel                         │
└──────────────────────────────────────────────────────────┘
```

## License

MIT
