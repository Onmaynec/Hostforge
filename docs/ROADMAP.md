# Roadmap

Hostforge is a local-first game server manager. Release numbers describe milestones, not deadlines.

## v0.1.0 — Local foundation
- Persistent registry for manually installed games
- Start, process status, force stop and recent logs
- Local web dashboard and loopback API

## v0.2.0 — Installation engine
- Minecraft Java and Counter-Strike 2 guided installation
- SteamCMD detection and setup with operator consent
- Download progress, integrity checks, error recovery
- Port availability checks
- Graceful game-specific server shutdown

## v0.3.0 — Process reliability
- Process tree supervision, restart policy and reattachment
- Log rotation and history
- Registry edit and delete
- Safe backup and update support

## v0.4.0 — Server workspace
- Configuration editing and input validation
- Resource monitoring and health checks
- Scheduled backups and workflows
- Accessibility and keyboard navigation

## Future
- Secure remote agents
- Authentication, authorization and audit logs
- Mods and plugins per game
- Game template SDK and broader compatibility

Remote management will not ship until secure transport and access control are implemented and tested.
