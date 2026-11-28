# Hostforge

**A local-first workspace for dedicated game servers.**

Install Minecraft Java or Counter-Strike 2, register existing servers, start and stop processes, and inspect their output from a browser. Hostforge is a single Go executable with a static dashboard; it does not need Docker, a database, or a hosted account.

## Quick start

Download the Windows x64 package from [Releases](https://github.com/Onmaynec/Hostforge/releases), extract all files together and run `START_WINDOWS.bat`. Open <http://127.0.0.1:8788>.

Build from source with Go 1.22 or later (CI uses Go 1.25):

```sh
go test ./...
go run .
```

Run from the project root. Runtime settings, installations and server logs live in `data/`. Back up that directory before upgrading. Keep it in place when replacing the executable and web files.

## Install a server

| Game | Installer | Requirements |
| --- | --- | --- |
| Minecraft Java | Official vanilla release catalog and verified server JAR | Matching Java runtime; network access |
| Counter-Strike 2 | SteamCMD app 730, anonymous login | Windows or Linux, SteamCMD and game prerequisites; substantial disk space |
| Custom | Register an existing executable | The application must already be installed |

### Minecraft Java

1. Enter a name, select a release (or latest stable), set memory and port.
2. Install the Java major version required by that Minecraft release. Hostforge finds Java on PATH, or accepts an absolute executable path.
3. Read the [Minecraft EULA](https://www.minecraft.net/en-us/eula) and privacy terms and explicitly accept them in the panel.
4. Select **Install server**. Hostforge downloads the vanilla JAR, validates size and SHA-1 from Mojang metadata, creates a dedicated directory and registers the server after verification. It writes `eula=true` only after consent.
5. Select **Start** when the installer reports completion. Generated settings use the selected server port.

### Counter-Strike 2 (experimental)

Install the game prerequisites for your OS. Hostforge detects SteamCMD on PATH or accepts an absolute executable path. On Windows it can download the SteamCMD bootstrap from Valve if missing; on Linux install SteamCMD first. Read and accept the Steam terms in the panel. Choose an unused port and start installation. SteamCMD reports progress and diagnostics in the installer output.

The initial map is `de_dust2`. CS2 needs considerable disk space; check available storage before installing. SteamCMD validates the game files. The bootstrap is obtained over HTTPS from Valve; Hostforge does not have an independent pinned checksum for that archive.

Installation jobs are cancellable and retained in the dashboard until Hostforge exits (up to 30 jobs per session). Failed or cancelled installations may leave partial files in their displayed directories; after ensuring SteamCMD has exited, review or remove those files manually. Retrying creates a new folder instead of overwriting existing data.

## Register an existing server

Provide a display name, game type, **absolute executable path**, **absolute working directory**, and arguments (one per line, without shell quoting). Set a port to enable a bind check; this does not alter your existing game's configuration. Leave the port empty to skip the check.

For an existing Minecraft server, point to Java and supply arguments such as:

```text
-Xmx2G
-jar
server.jar
nogui
```

## Operation

- **Start:** checks the configured port and launches the process.
- **Stop:** sends `stop` to Minecraft or `quit` to CS2 via stdin and waits for the process to exit. A server that ignores stdin may remain in the stopping state. Check the console; no automatic forced termination is performed.
- **Force stop:** explicitly kills the tracked process; unsaved state may be lost.
- **View logs:** displays the last 64 KiB of combined process output. The last process exit result is shown until Hostforge exits.

Port checks test IPv4 loopback and wildcard binds; they are best effort, not reservations or firewall configuration. IPv6 and game-specific secondary ports are not checked. The running state describes the process, not game readiness. Hostforge does not install game dependencies (Java, Linux Steam libraries, etc.), configure networking, rotate logs, reconnect to processes after restart, or supervise entire process trees yet. Full live game installs and multiplayer connectivity have not been validated in CI; mocked download and subprocess tests cover the core paths.

## Security

This is a **trusted-local-machine-only** manager. Do not expose its HTTP port, reverse proxy it, run it as administrator/root, or select untrusted executables. Hosts and installed games may have their own security/networking requirements. Game binaries are downloaded separately and are not included in the Hostforge distribution.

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
