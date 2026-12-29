# Monitoring

**English** · [Русский](monitoring.ru.md)

## Demo environment

Run `make monitoring`. Grafana is available at [localhost:3000](http://127.0.0.1:3000) and Prometheus at [localhost:9090](http://127.0.0.1:9090). A local generator supplies synthetic data. Stop the demo with `docker compose down --volumes`.

## Connecting the service

Configure the Node Exporter textfile collector to read the directory containing `grd.prom`. Import the rules and dashboard from `monitoring` and set the Prometheus data source UID to `grd`. Set the scrape interval to five minutes or less. Configure Alertmanager routes in your deployment. Schedule regular `grd check` runs and independent recovery drills. Use `node_textfile_mtime_seconds` to detect a stale metrics file.

## Metrics

| Metric | Meaning |
|---|---|
| `grd_last_verified_timestamp_seconds` | Timestamp of the original manifest for the latest verified set |
| `grd_verified_bytes` | Size of that set’s archive before encryption |
| `grd_pending` | Number of local sets without receipts |
| `grd_access_success` | Result of checking Vault, Drive, and the Restic key |
| `grd_capture_success`, `grd_sync_success` | Result of the latest run of each stage |
| `grd_headroom_bytes`, `grd_reserve_bytes` | Estimated free space after backup and the configured reserve |
| `grd_probe_success` | Availability of local directories during metrics collection |

When a sync finds an empty queue, the last verified timestamp stays the same and the age of the data keeps increasing. Use `time() - grd_last_verified_timestamp_seconds` to measure freshness. Set the `BackupStale` threshold to account for your capture interval and the transfer delay you can tolerate.

## Troubleshooting

| Symptom | What to do |
|---|---|
| A `.partial` directory remains | Read `journalctl -u grd-capture.service`. Check that no GitLab backup is running. Keep the unfinished set separate for investigation. Verify the integrity of the original tar archive. |
| Drive returned 403 | Determine whether the cause is denied consent, an API quota, an account error, or an inaccessible folder. Check the application and the reader role. If access was revoked, run `authorize`. |
| The operation stopped after upload | Preserve the `intents` directory. Run `sync` again. If several snapshots share a tag, pause the schedule and check the data manually. |
| No recent verified backup | Check the age of the original manifest and inspect the queue. A zero exit code from a run with an empty queue leaves the verified backup timestamp unchanged. |
| The repository is locked | Check all processes and active writers. Do not remove locks automatically. |
