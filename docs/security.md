# OAuth 2.0 and Vault HA

**English** · [Русский](security.ru.md)

## Vault HA

Use the HTTPS address of the active load balancer and verify its certificate against your internal CA. The client does not follow redirects. The example uses KV v2 at `kv/data/example/prod/gitlab-drive` and authenticates through `auth/cert/login`. Replace the example values consistently in the configuration and policies.

- The Vault administrator creates two policies from `deploy/reader.hcl` and `deploy/writer.hcl`. The policy names match the role names in the example. Bind a separate client certificate with ClientAuth to each role. Do not attach the default policy. Limit both TTL and max TTL to 120 seconds.
- Only the service should have access to the reader’s private key. Mount the writer’s key only during authorization. Set permissions to 0600 and verify trust in the CA.
- Create the first version of the secret in the Vault UI. In `client`, store an object with the keys `client_id` and `client_secret`. In `repository_password`, store a random password for a new repository or the saved password for an existing one. The `refresh_token` field appears after authorization. Keep these values out of the command line, Git, dotenv files and logs.
- Make sure a Vault backup and the procedure for restoring access are available independently of this repository. During normal operation, the service passes secrets to child processes through a restricted environment. The host administrator can read them. Isolate the host and prevent diagnostic agents from collecting environment variables.

## Google Drive and initial consent

Enable the Drive API and create a Desktop OAuth client. Use a dedicated account. In that account, create three nested private folders forming the path `Backups/GitLab/restic`. Record their IDs and the expected email address in the drive section. This implementation requires the full `https://www.googleapis.com/auth/drive` scope to access a repository created in advance. The account permissions extend beyond the folders the application checks.

In External / Testing mode, this scope [limits the refresh token lifetime to seven days](https://developers.google.com/identity/protocols/oauth2#expiration). Before putting the service into regular use, check the publishing status, Google’s requirements for restricted scopes and test user access. Obtain fresh consent after changing the publishing status. The absence of an expiration time in Google’s response does not establish the app’s status.

Open a tunnel from the machine running your browser. Replace the hostname in the command.

```bash
ssh -tt -o ExitOnForwardFailure=yes -L 127.0.0.1:53682:127.0.0.1:53682 operator@backup.example.org 'sudo /usr/local/bin/grd authorize'
```

Open the displayed link on the same machine. Do not save the session output. The program uses PKCE, validates state, tests token refresh and checks the email address and folders. When you renew consent, it also reads the Restic configuration. It then writes the data using CAS and reads it back for comparison. If versions conflict, review the changes before retrying.

Once you have confirmed access, return to the [first run](deployment.md).

## Access boundaries

The Python code checks the account email address and the IDs, names and hierarchy of the three folders. The folders must be private and writable. The Go transport rechecks the repository folder and its parent.

The transport enforces its restrictions within the client. The full OAuth scope allows other clients with the same permissions to modify and delete data. If you need protection against deletion by the owner, use a dedicated account and keep an independent, protected copy.

You need the Restic password to read snapshots and the age key to decrypt the configuration. Restoring OAuth access cannot replace either credential. Test the [recovery procedure](recovery.md) before enabling scheduled backups.
