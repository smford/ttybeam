# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- `config.json` support with sensible defaults (`tv_mode: "image"`, `tv_keep_awake: true`, `tv_close_on_exit: true`, `tv_keep_awake_interval_sec: 15`) overridable by CLI flags.
- `--list-tvs` flag to list paired TVs from `tvs.json`.
- `--tv-close-on-exit` flag (default `true`) to close `com.webos.app.browser` on session exit.
- `TTYBEAM_PATH` environment variable override for the configuration directory.
- Automatic `ws://:3000` -> `wss://:3001` fallback when connecting to newer LG webOS TVs.
- Pointer-input socket wake fallback (`ssap://com.webos.service.networkinput/getPointerInputSocket`) when `turnOnScreen` returns `401 insufficient permissions`.

### Changed
- Standardized config directory to `~/.ttybeam` across all platforms (unless `TTYBEAM_PATH` is set).
- Removed legacy `keys.json` persistence in favor of `tvs.json` only.
- Prevented `WatchKeepAwake` from racing initial pairing or repeatedly triggering TV pairing prompts when unpaired, and increased initial pairing timeout to 60s.
- Added `READ_RUNNING_APPS`, `READ_APP_STATUS`, `CONTROL_INPUT_JOYSTICK`, and `CONTROL_MOUSE_AND_KEYBOARD` to SSAP registration manifest permissions.

## [0.1.0] - 2026-12-30

### Added
- Initial release of `ttybeam` CLI and `mocktv` LG webOS SSAP simulator.
- `internal/pty`: User-space PTY wrapper with raw mode restoration and `SIGWINCH` resize forwarding.
- `internal/hub`: Thread-safe fan-out hub with bounded 512 KB ring buffer and non-blocking slow-consumer eviction.
- `internal/server` and `internal/web`: Embedded dark-theme web terminal viewer with ANSI/VT100 rendering, auto-reconnect, resize sync, and optional bearer/query token auth.
- `internal/tv`: Best-effort asynchronous LG webOS SSAP launcher (`--tv-ip`) with XDG config persistence (`~/.config/ttybeam/`).
- `cmd/mocktv`: Standalone mock LG webOS SSAP server with fault-injection flags (`--accept-delay`, `--reject-pairing`, `--drop-after`, `--open-browser`, `--tls`).

### Decisions
- Module path set to `github.com/smford/ttybeam` per repository origin.
- Selected `github.com/coder/websocket` for context-native WebSocket handling.
- Implemented a zero-dependency self-contained ANSI/VT100 renderer in `internal/web/index.html` for offline/isolated LAN compatibility.
- Viewer authentication accepts `?token=...` on `GET /` and `GET /ws` (plus `Authorization: Bearer` on `GET /ws`) to support browser and webOS TV clients.
- Added optional `--tv-tls` support (default port `3000` WS, or `3001` WSS with `InsecureSkipVerify` for TV self-signed certs).
