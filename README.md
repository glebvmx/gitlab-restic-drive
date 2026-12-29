# GitLab Restic Drive

**English** · [Русский](README.ru.md)

[![CI](https://github.com/glebvmx/gitlab-restic-drive/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/glebvmx/gitlab-restic-drive/actions/workflows/ci.yml)
[![Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

**Back up GitLab to Google Drive with Restic and verify the data by reading it back.**

Restic encrypts and deduplicates the data. A Go transport connects Restic to the Google Drive API v3 over standard input and output. The service reads secrets from Vault HA and refreshes Google OAuth 2.0 credentials without a browser after the initial consent.

[Installation](docs/deployment.md) · [Architecture](docs/architecture.md) · [Transport](docs/transport.md) · [OAuth and Vault](docs/security.md) · [Recovery](docs/recovery.md) · [Monitoring](docs/monitoring.md) · [Changelog](CHANGELOG.md)

## How it works

```mermaid
flowchart LR
    G[GitLab] -->|tar| S[grd service]
    V[Vault HA] -->|mTLS and KV v2| S
    S -->|backup| R[Restic]
    R <-->|HTTP/2 over stdio| T[Go transport]
    T <-->|Drive API v3| D[(Google Drive)]
    R -->|restic dump| H[SHA-256 verification]
    H -->|Receipt| M[Prometheus and Grafana]
```

1. **Prepare the archive.** The service runs `gitlab-backup create`, checks the archive components and writes a manifest. It can also accept a [prepared backup set](docs/deployment.md).
2. **Upload to Drive.** Restic stores the archive and the exclusions list in an encrypted repository. The transport preallocates Drive file IDs and resumes interrupted uploads from the last confirmed offset. No rclone installation is required.
3. **Verify both files.** The service streams both files from the snapshot with `restic dump` and compares their SHA-256 digests against the manifest. It writes a receipt only when both match. If the process stops before that, the next run looks up the snapshot by tag.
4. **Monitor backup freshness.** Prometheus reports the age of the source data in the last verified backup, the queue depth and operation results. An empty sync leaves the backup timestamp unchanged, so the reported age keeps increasing.

> **For a full GitLab restore**, keep the encrypted configuration (`config.tar.age`), manifest, receipt and access to the decryption keys separately. The service keeps these files locally. See the [recovery guide](docs/recovery.md).

## Run the local demo

Use Docker with BuildKit and GNU Make. The example uses the GitHub CLI (`gh`) to download the release. Docker Compose is needed for the dashboards. Allocate at least 2 GiB of memory to Docker, or 4 GiB for the race detector. The initial image build downloads dependencies. The demo runs in a container with external networking disabled and a temporary filesystem.

```bash
git clone --branch v1.0.1 https://github.com/glebvmx/gitlab-restic-drive.git
cd gitlab-restic-drive
mkdir -p dist/v1.0.1
gh release download v1.0.1 --repo glebvmx/gitlab-restic-drive --dir dist/v1.0.1 \
  --pattern restic-drive-linux-amd64 --pattern SHA256SUMS
./deploy/verify-artifact dist/v1.0.1
chmod 755 dist/v1.0.1/restic-drive-linux-amd64
make demo
```

You can also download both files from [release v1.0.1](https://github.com/glebvmx/gitlab-restic-drive/releases/tag/v1.0.1). The demo uses the verified Linux amd64 binary. Set `RELEASE_DIR` if you saved the files elsewhere.

The demo runs Restic and the Go transport against a local Drive API simulator. It encrypts two synthetic archives with overlapping data and interrupts the first large upload. After accepting 256 KiB, the simulator returns HTTP 503. The client queries the confirmed offset and resumes at byte 262144.

The demo then removes the local marker for the first operation and repeats it. It checks the snapshot count, object uniqueness, storage growth and the result of `restic check --read-data`. It also compares the restored file byte for byte with the original.

The final line reports two snapshots, one HTTP 503, one resumed upload and zero duplicates. The demo prints it in Russian.

```text
OK | снимков 2 | ошибок 503 1 | возобновлений 1 | дубликатов 0
```

| Command | What it does |
|---|---|
| `make test` | Runs Go tests with the race detector, go vet, Python tests and Prometheus rule checks |
| `make chaos` | Runs the demo, tests data corruption and retries after Restic stops |
| `make restore` | Creates a fresh demo environment and extracts the archive from the second snapshot |
| `make monitoring` | Starts [Grafana](http://127.0.0.1:3000) and [Prometheus](http://127.0.0.1:9090) with synthetic metrics |
| `make clean` | Stops monitoring and removes the demo volumes and the demo and test images |

## Building behind a network gateway

If BuildKit cannot resolve DNS names, check the Docker network settings. On a trusted Linux host with access to the package repositories, you can run `make demo BUILD_FLAGS=--network=host`. This setting applies only to the image build. The demo still runs with `--network none`.
