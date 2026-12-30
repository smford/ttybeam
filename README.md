# ttybeam

`ttybeam` is a single-binary, user-space Go CLI tool that wraps your interactive shell in a PTY, renders it normally in your local terminal, and simultaneously broadcasts a read-only copy over HTTP/WebSocket to any LAN browser (designed for LG webOS TVs).

## Features

- **Unprivileged user space:** Runs on headless Linux or macOS without X11, Wayland, `/dev/fb0`, or root.
- **Strict blast-radius isolation:** Slow or disconnected WebSocket viewers are evicted immediately; TV pairing failures or timeouts never lag or crash your local shell.
- **Read-only by design:** WebSocket clients cannot send keyboard input or control signals to your shell.
- **Zero-dependency web viewer:** Embedded dark-theme ANSI/VT100 viewer (`internal/web/index.html`) with auto-reconnect and resize sync; works on isolated LANs.
- **Optional token auth:** Protect the viewer URL with `--token` or `--random-token`.
- **Optional LG webOS auto-launch:** `--tv-ip` / `--tv-auto` asynchronously asks the TV's SSAP API to open `com.webos.app.browser` at your viewer URL (automatically falling back from `ws://:3000` to `wss://:3001` when required) and caches pairing/WoL metadata in `~/.ttybeam/tvs.json` (or `$TTYBEAM_PATH/tvs.json`).

## Build

```sh
go build -ldflags "-X main.version=$(cat VERSION)" ./cmd/ttybeam
go build ./cmd/mocktv
```

## Usage

```sh
./ttybeam [flags]
```

Flags:
- `--bind string`: Bind IP address (default: auto-detected primary non-loopback LAN IPv4).
- `--port int`: HTTP/WebSocket listen port (default `8080`, `0` for ephemeral).
- `--buffer-kb int`: Ring buffer size in KB for late-joining viewers (default `512`).
- `--token string`: Optional viewer access token.
- `--random-token`: Generate a random viewer access token.
- `--tv-ip string`: Optional LG webOS TV IP address to auto-launch the browser.
- `--tv-port int`: LG webOS TV SSAP port (default `3000`, or `3001` when `--tv-tls` is set).
- `--tv-mac string`: Optional TV MAC address to send a Wake-on-LAN packet before connecting.
- `--tv-tls`: Use WSS (`wss://`) when connecting to the LG webOS TV.
- `--tv-mode string`: TV viewer mode: `dom` (webpage) or `image` (1080p MJPEG stream, default `image`).
- `--tv-keep-awake`: Poll TV over SSAP and automatically wake/relaunch if screensaver activates (default `true`).
- `--tv-close-on-exit`: Close the TV browser when the `ttybeam` session exits (default `true`).
- `--tv-auto`: Scan the LAN via SSDP and auto-select the first LG webOS TV found.
- `--scan`: Scan the LAN via SSDP for LG webOS TVs, print results, and exit.
- `--list-tvs`: List paired TVs from `tvs.json` and exit.
- `--version`: Print version and exit.

On exit, `ttybeam` restores your terminal state, closes the TV browser if `--tv-close-on-exit` is enabled, shuts down the HTTP server, and exits with the child shell's exact exit code.

## Configuration

`ttybeam` stores its configuration and paired TV state in `~/.ttybeam` on all platforms, or in the directory specified by the `TTYBEAM_PATH` environment variable:

- `config.json`: Default settings (created automatically on first run if missing). CLI flags override values in `config.json`.
  - `tv_mode`: `"image"` (default) or `"dom"`
  - `tv_keep_awake`: `true` (default)
  - `tv_keep_awake_interval_sec`: `15` (default)
  - `tv_close_on_exit`: `true` (default)
  - `tv_auto`: `false` (default)
  - `tv_ip`: `""` (default)
  - `port`: `8080` (default)
  - `buffer_kb`: `512` (default)
  - `bind`: `""` (default)
- `tvs.json`: Paired/scanned TV metadata (`ip`, `mac`, `client_key`, `friendly_name`, `port`, `use_tls`).

## LAN & Firewall Notes

`ttybeam` uses the following network ports:
- **Inbound TCP `8080`** (or your custom `--port`): Serves the HTTP/WebSocket viewer and MJPEG stream to the TV.
- **Outbound TCP `3000` / `3001`**: Connects to the TV's SSAP control API (`ws://` on `3000`, `wss://` on `3001`).
- **Outbound UDP `1900`** (and ephemeral UDP response port): SSDP multicast discovery for `--scan` and `--tv-auto`.
- **Outbound UDP `9`**: Wake-on-LAN magic packet when `--tv-mac` (or a saved MAC) is used.

Ensure inbound TCP traffic on `8080` (or your custom `--port`) is allowed on your workstation's firewall:

- **macOS (Application Firewall):**
  When prompted on first launch, click **Allow** for `ttybeam` incoming connections, or add it via CLI:
  ```sh
  sudo /usr/libexec/ApplicationFirewall/socketfilterfw --add /path/to/ttybeam --unblockapp /path/to/ttybeam
  ```
- **Linux (`ufw`):**
  ```sh
  sudo ufw allow 8080/tcp
  ```
- **Linux (`firewalld`):**
  ```sh
  sudo firewall-cmd --add-port=8080/tcp --permanent && sudo firewall-cmd --reload
  ```
- **Windows (PowerShell as Administrator):**
  ```powershell
  New-NetFirewallRule -DisplayName "ttybeam" -Direction Inbound -Protocol TCP -LocalPort 8080 -Action Allow
  ```

- Use `--random-token` on shared networks so only someone with the printed URL can view the session.

## LG webOS TV Setup

1. Ensure your TV and workstation are on the same LAN and "LG Connect Apps" (or network IP control) is enabled on the TV.
2. Run `ttybeam --tv-ip <TV_IP>` (or `ttybeam --tv-auto`). `ttybeam` automatically falls back from `ws://:3000` to `wss://:3001` on newer webOS versions that require TLS.
3. On first connection, accept the pairing prompt on the TV screen (60s pairing timeout). `ttybeam` saves the returned `client-key` under `~/.ttybeam/tvs.json` (or `$TTYBEAM_PATH/tvs.json`) for future runs.
4. Alternatively, open the printed `viewer:` URL manually in the TV's web browser.

## Local Testing with `mocktv`

`mocktv` simulates an LG webOS SSAP WebSocket server so you can test pairing, browser launch, and fault-injection scenarios without a physical TV.

Terminal 1 (start the mock TV):

```sh
./mocktv --open-browser
```

Terminal 2 (run `ttybeam` targeting `mocktv`):

```sh
./ttybeam --tv-ip 127.0.0.1 --random-token
```

Fault-injection flags on `mocktv`:
- `--accept-delay 10s`: Simulate a slow pairing prompt (tests `ttybeam`'s 5s non-blocking TV timeout).
- `--reject-pairing`: Simulate the user denying pairing on the TV.
- `--drop-after 1s`: Abruptly close the WebSocket connection.
- `--tls`: Listen with an in-memory self-signed certificate on port `3001` (pair with `ttybeam --tv-ip 127.0.0.1 --tv-tls`).

## Versioning

The current release version is tracked in [`VERSION`](VERSION) and [`CHANGELOG.md`](CHANGELOG.md) (SemVer). To tag a release:

```sh
git tag -a "v$(cat VERSION)" -m "Release v$(cat VERSION)"
```
