# Architecture

**English** · [Русский](architecture.ru.md)

GitLab Restic Drive connects GitLab’s native backup tool to a Restic repository in Google Drive. Python manages jobs, Restic handles the snapshot format, encryption, and deduplication, and Go provides access to the Drive API v3. You do not need an external HTTP server to receive backups.

## How a snapshot moves through the system

```mermaid
sequenceDiagram
    participant G as GitLab
    participant C as grd
    participant V as Vault HA
    participant R as Restic
    participant T as Go
    participant D as Google Drive
    C->>G: gitlab-backup create
    G-->>C: tar
    C->>C: Check structure and SHA-256
    C->>V: Log in with mTLS and read KV v2
    V-->>C: OAuth credentials and Restic password
    C->>C: Refresh token and check folders
    C->>R: Look up snapshot by tag
    opt New backup set
        C->>R: backup
        R->>T: Encrypted objects
        T->>D: Resumable upload
    end
    C->>R: Run dump for each file
    R->>T: Read objects
    T->>D: GET with Range support
    D-->>T: Data
    T-->>R: Encrypted blocks
    R-->>C: Decrypted stream
    C->>C: Compare hashes and write receipt
```

## Where data is stored

| Data | Location | Use |
|---|---|---|
| Native archive and exclusion list | Local directory and Restic snapshot in Drive | Restore GitLab data and check backup coverage |
| GitLab configuration | Local `config.tar.age` file | Restore separately with the age private key |
| `SHA256SUMS` manifest | Backup set directory | Verify the integrity of all three local files |
| `*.verified` receipt | State directory | Link the snapshot ID, source, destination, and hashes |
| Restic password and Google OAuth credentials | Vault KV v2 | The service authenticates with a client certificate |

**To recover after losing the host**, keep copies of the encrypted configuration, manifests, and receipts off the host. Make sure you can access Vault and the age private key independently of that host. The built-in transport sends only the archive and exclusion list to Drive.

## State and repeated runs

- `capture` collects data in a temporary directory and renames it to publish the completed set. The name combines the date and source. A second run on the same day checks the existing set.
- `sync` looks for a snapshot tagged `gitlab-<set-id>`. If the remote write finished before the service could write the local receipt, the service verifies the snapshot again. If several snapshots match, the service stops the operation.
- Once both hashes match, the service creates the receipt atomically. On subsequent runs, it checks the source, destination, and manifest hash. To verify stored data again, perform a [test restore](recovery.md).
- A single local lock serializes repository operations. Use one active writer host per repository. Vault HA keeps secrets available but does not coordinate multiple writers.

## Local retention

The `keep` setting specifies how many of the latest verified sets to retain, with a minimum of three. Before deleting older sets, the service checks their contents against their receipts. Sets without receipts stay in the queue. This interface does not manage remote retention.
