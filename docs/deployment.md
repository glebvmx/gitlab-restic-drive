# Installation and operation

**English** · [Русский](deployment.ru.md)

## Before the first run

The service requires Linux amd64 with systemd, GitLab running in Docker, Python 3.11+, Restic 0.18, age, GNU tar, the Docker CLI, Vault HA and a Google Cloud project. Start with a test GitLab instance and a dedicated empty Drive folder. Each process handles one repository.

1. Verify that the host has direct access to the bind mount for the container’s `/var/opt/gitlab/backups` directory. Check the GitLab configuration directory as well. Disable any concurrent jobs that create archives with the same name.
2. Create a dedicated local storage directory, for example with `install -d -m 700 /srv/gitlab-dr`. If you use a separate volume, add `RequiresMountsFor=` to a systemd drop-in and specify the storage, staging and configuration paths. Verify the actual mount points. Do not run a capture on a full root partition.
3. Generate an age key on a separate recovery machine. Only the public recipient goes into the server configuration. Make sure you can retrieve the private key through an independent recovery procedure. Test decryption in advance.
4. Download `restic-drive-linux-amd64` and `SHA256SUMS` from the release whose tag matches the source code you reviewed. From the root of the clone, run `./deploy/verify-artifact dist/v1.0.1`, then `sudo ./deploy/install.sh dist/v1.0.1`. The installer verifies the SHA-256 checksum again and installs the binary, code and systemd units. Fill in `/etc/gitlab-restic-drive/config.toml`. Upgrades preserve the existing configuration. The capture code runs as root. Docker access grants the equivalent of administrative privileges.
5. Timers and backup set names use the system time zone. Choose a short, stable source name containing only ASCII letters, digits, hyphens and underscores.

## Access setup

[Configure Vault HA and Google OAuth](security.md). For an empty repository, run `sudo grd init` once. If the repository already exists, proceed to the check.

## First backup cycle

```bash
sudo grd check
sudo grd capture
sudo grd sync
sudo grd metrics
sudo systemctl enable --now grd-capture.timer grd-sync.timer grd-metrics.timer
systemctl list-timers 'grd-*'
```

The capture process runs `gitlab-backup create`. The verification profile expects a local PostgreSQL database and repository data in the backup archive. Adapt the profile before using it with an external database. CI artifacts are included by default. Check [what GitLab backs up](https://docs.gitlab.com/administration/backup_restore/backup_gitlab/) for your GitLab version, registry, object storage and external services.

Each `YYYYMMDD_source` directory contains a native GitLab tar archive, a JSON file named `upstream-excluded`, the encrypted configuration `config.tar.age` and `SHA256SUMS`. If you supply existing archives, disable the capture timer and move directories in the same format into storage atomically. The files must be named `YYYYMMDD_source_gitlab_backup.tar`, `upstream-excluded` and `config.tar.age`. The manifest must contain exactly three lines in standard sha256sum format. Use relative filenames without a directory prefix.

**Replicate the encrypted configuration and manifests** from the backup set directories **and the receipts** from the `state` directory to independent, protected storage. Rotation can delete a configuration version you need as soon as the fourth verified set becomes available. Increase `keep` until replication is in place. Do not rely on a single disk to recover from the loss of a site.

### Schedule setup

The example timers use the server’s local time. To change the schedule, run `sudo systemctl edit grd-capture.timer`. Clear the list of directives first to replace the previous schedule.

```ini
[Timer]
OnCalendar=
OnCalendar=*-*-* 03:00:00
```

Check the expression with `systemd-analyze calendar '*-*-* 03:00:00'` and restart the timer you changed. Set up [monitoring](monitoring.md) and run a [recovery drill](recovery.md).
