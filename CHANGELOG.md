# Changelog

## [0.2.0] - 2026-11-28

### Added

- Guided Minecraft Java installation with official release selection, Java version checks, EULA consent, and verified server JAR downloads.
- Experimental CS2 installation through SteamCMD, including Windows bootstrap download, anonymous installation and validation of app 730.
- Installation status, byte-level download progress, cancellation and SteamCMD output.
- Separate installation folders and registration only after successful installation.
- Optional TCP/UDP port availability checks before launch.
- Graceful stop requests for Minecraft and CS2; force stop remains an explicit separate action.
- Last process exit result and improved dashboard connection status.
- Tests for download integrity, consent, port conflicts, Java parsing and process shutdown.

### Notes

Keep the existing `data/` directory when upgrading. Windows is the packaged platform; Linux and macOS can build from source. CS2 requires Windows or Linux. Game binaries and prerequisites are not bundled. Live game installs and multiplayer connections are not covered by the automated test suite.

## [0.1.0] - 2026-11-28

Initial public foundation release.

- Persistent local registry for Minecraft Java, CS2 and custom server processes.
- Launch, process state, force stop and recent console output.
- Local browser workspace without external runtime dependencies.
- Loopback-only HTTP API, per-session token, origin validation and response hardening.
- Cross-platform CI and automatic Windows release packaging.

Game installation and graceful shutdown are not included in this release.
