# Security policy

## Supported versions

Security fixes target the latest version on `main`.

## Threat model

Hostforge executes operator-selected programs under its own operating-system account. The panel binds exclusively to `127.0.0.1:8788`. Its session token and origin checks provide defense in depth, **not** multi-user authentication or process isolation. Anyone with access to the local machine must be considered trusted.

Do not expose Hostforge via port forwarding, a reverse proxy, or a public bind address. Do not run it as administrator or root unless strictly necessary for a separately managed game installation.

Downloads are restricted to HTTPS URLs on the expected Mojang and Valve hosts, including redirect targets. Minecraft metadata and JARs are checked against the upstream SHA-1 values, and download sizes are bounded. SteamCMD uses its own validation for game content; its Windows bootstrap has no separate pinned checksum. Explicit consent is required before installation. Tool paths selected by the operator are trusted executable code.

## Process and storage safety

Launch settings are trusted local executable paths. Restart policy is opt-in, bounded, and suppressed after manual stop. Windows Job Object attachment is best effort; Unix force-stop targets the tracked process group. Neither provides a security sandbox. Keep the manager restricted to a trusted account.

Offline backups require stopped server records and a separate archive destination. Restore rejects traversal paths, non-regular archive entries, duplicate file writes and excessive declared sizes; extraction uses a fresh directory and never overwrites an existing server. Backup archives may contain save data, credentials or other private configuration and must be treated as sensitive. Hostforge does not upload them.

## Reporting security concerns

Do not post exploit details, credentials, or confidential logs in public issues. Use the repository's private vulnerability reporting capability where available, or reach the maintainer through a private channel. Include an affected version, platform, impact and minimal reproduction.
