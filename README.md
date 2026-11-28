# Hostforge

**A local-first workspace for dedicated game servers.**

Install Minecraft Java or Counter-Strike 2, register existing servers, start, stop and supervise processes, inspect logs, and make offline backups from a browser. Hostforge is a single Go executable with a static dashboard; it does not need Docker, a database, or a hosted account.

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

- **Start:** checks the configured port and launches the process. Overlapping registered working directories cannot run concurrently.
- **Stop:** sends `stop` to Minecraft or `quit` to CS2 via stdin. A configurable stop deadline changes the displayed state to **Stop overdue** but never automatically kills the game.
- **Force stop:** terminates the tracked process group on Linux/macOS or Windows Job Object when available. Unsaved state may be lost. Windows shows a warning and uses direct-process termination if job attachment fails; very early child processes may escape attachment.
- **View logs:** select the current log or one of three previous segments. Each is limited to 4 MiB, with the last 64 KiB shown in the panel. A larger legacy log is trimmed to its most recent 4 MiB on the next launch.
- **Manage:** edit launch settings, choose a backup source and configure restart policy while stopped. Removing a registration leaves game directories, logs and archives untouched.

### Restart policy

The default is **Never**, preserving v0.2.0 behavior. Choose **On failure** for nonzero exits or **Always** for any unrequested exit. Configure 1–20 retries (default 3), a delay of 1–300 seconds (default 5), and a stop warning deadline of 5–300 seconds (default 30). The budget applies to an entire manually started session; starting explicitly resets it. Stop and Force stop cancel scheduled retries, and manually stopped processes are never automatically restarted.

Press Ctrl+C once to initiate a manager shutdown: pending retries are cancelled, installers are asked to cancel, game-specific stop requests are sent, and Hostforge waits for running processes and backup jobs. Use the still-available dashboard to handle remaining custom or unresponsive processes. A second interrupt or closing the terminal can exit immediately. On Windows, closing an attached Job Object terminates its associated processes; stop servers in the dashboard before closing the manager. Linux/macOS process groups support explicit force-stop; descendants that outlive their leader or detach are not tracked. Hostforge does not reattach to processes after a restart or automatically launch previously running servers.

Port checks test IPv4 loopback and wildcard binds; they are best effort, not reservations or firewall configuration. IPv6 and game-specific secondary ports are not checked. The running state describes the process, not game readiness.

### Offline backup and restore

1. Stop the server and open **Manage**.
2. Confirm the saved backup source. For new guided CS2 installs this is the installed server directory; existing registrations default to their working directory, so review the path before backing up.
3. Select **Create backup**. The ZIP is streamed to `data/backups/<server-id>/` and only listed once creation succeeds. Known file sizes are checked against available space, conservatively allowing for the uncompressed data and archive overhead.
4. Pick **Restore copy** to extract a selected archive into a new directory under `data/restored/<server-id>/`. It does not modify the running configuration or original world. Inspect the restored directory and register or edit a server to use the copy.

Storage jobs are serialized. Overlapping active servers prevent backups and launches during backup are blocked. External writes are not controlled by Hostforge; stop external game processes and avoid modifying source files during backup. Symbolic links and special files are rejected, with limits of 128 GiB of input and 200,000 entries. Archives are not automatically deleted. Review free storage and keep a separate off-machine copy for important worlds. A manager crash may leave an incomplete `.part` archive or an incomplete restore directory; only completed ZIPs appear in the list.

## Limitations

Hostforge does not install game dependencies, configure networking, resume interrupted game downloads, reattach to orphaned processes, or guarantee full process-tree isolation on every platform. SteamCMD's final game size is not known in advance and must be checked manually. Full live game installations and multiplayer connectivity have not been validated in CI; mocked downloads, registry, archive and subprocess tests cover the core paths.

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
