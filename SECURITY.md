# Security policy

## Supported versions

Security fixes target the latest version on `main`.

## Threat model

Hostforge executes operator-selected programs under the account running Hostforge. v0.1.0 binds exclusively to `127.0.0.1:8788`. Its session token and origin checks provide defense in depth, **not** multi-user authentication or process isolation. Anyone with access to the local machine must be considered trusted.

Do not expose Hostforge via port forwarding, a reverse proxy, or a public bind address. Do not run it as administrator or root unless strictly necessary for a separately managed game installation.

## Reporting security concerns

Do not post exploit details, credentials, or confidential logs in public issues. Use the repository's private vulnerability reporting capability where available, or reach the maintainer through a private channel. Include an affected version, platform, impact and minimal reproduction.
