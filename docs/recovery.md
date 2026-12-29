# GitLab recovery

**English** · [Русский](recovery.ru.md)

The `grd check` command verifies the repository structure. Run `grd restore` to verify the archive contents. Complete the application checks in an isolated environment.

## Procedure

1. On an isolated machine, use the independent backup to restore Vault access, the service configuration, the manifest and the `YYYYMMDD_source.verified` file. Make sure the local directory path exists. Configure only the Vault reader.
2. Run `sudo grd check` and check the result. Retrieve the archive with `sudo grd restore 20300102_gitlab /srv/recovery/20300102_gitlab_gitlab_backup.tar`, substituting the actual ID. The parent directory must exist. The file appears only if the SHA-256 checksum matches. Verify that the receipt’s own metadata is trustworthy.
3. Restore the configuration from the matching `config.tar.age` into a private directory on the recovery machine. Check the GitLab secrets, certificates and network settings. Disable outgoing email, webhooks and CI runners.
4. Install the exact same GitLab version and edition (CE/EE), then follow the [GitLab instructions for your installation](https://docs.gitlab.com/administration/backup_restore/restore_gitlab/). Check sign-in, repository read access, issues, LFS, the registry and CI variable decryption without displaying variable values. Record any unavailable components.
5. Measure the time from the start of the emergency procedure until the application checks pass. Record the age of the data and the download time separately. Report the actual RTO only after completing these checks.
