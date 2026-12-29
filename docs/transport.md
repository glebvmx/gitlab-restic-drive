# Restic transport for Google Drive

**English** · [Русский](transport.ru.md)

## How Restic starts the Go process

Restic can start a child process that serves the REST protocol over HTTP/2. The configuration uses the `rclone` family of options. The executable is `restic-drive`, built from this repository. You do not need to install rclone.

| Restic setting | Value |
|---|---|
| Repository | `rclone:gdrive:restic` |
| `rclone.program` | `restic-drive` |
| `rclone.args` | `serve` |
| `rclone.connections` | `5` |

Restic runs `restic-drive serve gdrive:restic`. The binary protocol uses the process’s standard input and output. The transport checks the parent folder and repository ID. It maps Restic names to Drive objects. For data packs, it uses a subdirectory named after the first two characters of the pack name.

The server handles up to five HTTP/2 streams. The receive window is 1 MiB per stream and 5 MiB per connection. The transport serializes writes and deletions for each combination of folder and object name. If a request is canceled, the waiting operation releases its reference to the lock. The repository format, object IDs, and records of unfinished uploads remain compatible with v1.0.0.

## How the transport handles a partial response

```mermaid
sequenceDiagram
    participant T as Transport
    participant D as Drive API
    T->>D: files.generateIds
    D-->>T: ID for the new file
    T->>T: Save ID before writing
    T->>D: Create upload session
    T->>D: Send byte range
    D-->>T: HTTP 503 after receiving part of the range
    T->>D: Query session status
    D-->>T: HTTP 308 and received range
    T->>D: Resume at the first unacknowledged byte
    D-->>T: HTTP 200
    T->>D: Fetch metadata by ID
    T->>T: Check folder, size, and SHA-256
```

The client sends chunks of up to 8 MiB. During an active session, it queries the offset before retrying. For temporary errors, the client limits the number of retries and uses exponential backoff.

The client saves the new object ID to disk. The session URL stays in memory. After a restart, the client checks whether an object with the saved ID exists. If the upload stopped before Drive created the file, the client may restart that object’s upload from the beginning. A mismatch in the name, size, or hash stops the write.

## Reading and deleting objects

The transport supports HTTP Range requests and prefetches packs for snapshot verification. It caches encrypted packs in memory, up to 32 MiB per pack and 96 MiB in total per process. The cache disappears when the command exits.

The client allows DELETE only for Restic locks. Do not use it to run `forget`, `prune`, or other operations that require deleting data. The [access model](security.md) explains how Google OAuth permissions affect access.

## How to test the transport

`make chaos` simulates an interrupted write and a retry after a lost receipt. The test environment checks the offset, object count, deduplication, data reads, and rejection of tampered data. Separate Go tests in `make test` cover range reads, an incorrect hash, and the ban on deleting data.
