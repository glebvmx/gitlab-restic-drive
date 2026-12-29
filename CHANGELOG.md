# Changelog

**English** · [Русский](CHANGELOG.ru.md)

## v1.0.1

- Fixed a hang during parallel Restic uploads. Locking is now per Drive object, and the HTTP/2 window accommodates five concurrent streams.
- The installer and demo verify the SHA-256 digest of the Linux amd64 release binary before using it.

## v1.0.0

First public release.

- Go transport for Restic over standard I/O with range reads, reconciliation of uncertain writes and resumable uploads.
- Offline demo with a Drive simulator, real Restic and verification of the restored archive.
- systemd services for local GitLab backups, synchronization and metrics.
- Google OAuth Desktop integration through Vault HA with mTLS.
- Seven Prometheus rules and a Grafana dashboard.
- Component interaction diagram and recovery checks.
