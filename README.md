# Hostforge

**Local-first game server process management.**

Hostforge is an open-source control panel for registering, starting and inspecting already installed dedicated game servers. Version 0.1.0 supports Minecraft Java, Counter-Strike 2 and custom programs as manually configured processes.

## Quick start

Download the Windows x64 package from [Releases](https://github.com/Onmaynec/Hostforge/releases), extract all files together and run `START_WINDOWS.bat`. Open http://127.0.0.1:8788.

Build from source with Go 1.22 or later:

```sh
go test ./...
go run .
```

Run from the project root. Runtime settings and logs are stored in `data/`.

## Register a server

Provide a display name, game type, **absolute executable path**, **absolute working directory**, and arguments (one per line without shell quoting).

For Minecraft Java, point to an installed `java.exe` and use:

```text
-Xmx2G
-jar
server.jar
nogui
```

Download the Minecraft server independently and accept its EULA yourself. For CS2, install the dedicated server with the appropriate platform tools before registering its executable and arguments.

## Current scope and safety

This is a **trusted-local-machine-only** process manager, not a secure public hosting panel. Do not expose its HTTP port, reverse proxy it, or run untrusted executables. The Stop action **forcibly kills** the process; save game progress first. Child processes may survive if Hostforge exits, and process reattachment is not implemented. Logs grow without rotation. The panel does not yet install games, manage mods, provide remote access, or gracefully shut down servers. Compatibility with actual game installations requires additional testing.

See [SECURITY.md](SECURITY.md), [CONTRIBUTING.md](CONTRIBUTING.md) and [the roadmap](docs/ROADMAP.md).

## Development

```sh
go test ./...
go vet ./...
go build ./...
```

No external Go dependencies. CI runs checks on Windows, Linux and macOS.

## License

[MIT](LICENSE).
