# Authentik on Kubernetes

The `k3s` profile runs a separate Authentik instance at
`https://sso.k3s.misiko.li`. It does not share colony's database, users, MFA,
sessions or signing keys. The shared Compose stack remains the application
source for both backends.


## Deployment and private inputs

Use the existing profile and durable state directory:

```sh
scripts/labctl service up core/authentik --profile k3s \
  --konverter /home/buba/repos/konverter/bin/konverter --timeout 5m
scripts/labctl service status core/authentik --profile k3s
```

The profile binds database, data, templates and certificates to separate
`local-path` claims. Server and worker share the data and template claims;
this profile assumes the existing single-node cluster. Storage is not HA and
requires independent backup. Deployment uses Recreate rollouts with downtime.

Private inputs live under `config/profiles/k3s/secrets/authentik/`:

- `postgresql-password` and `secret-key`: original deployment secrets.
- `admin-password`: locally generated break-glass administrator password.
- `api-token`: dedicated expiring API token for `authentik-apps`.
- `service-account-app-password`: separate service-account credential, not an
  API token.

Do not print these files or copy their contents into shell arguments. Store the
administrator password in a password vault, enroll MFA interactively, and retain
offline recovery. The onboarding account is not a superuser; the mounted
`authentik-apps-operator.yaml` blueprint supplies its ordinary automation role.
Rotate its API token before expiry.

Complete Authentik's initial setup flow when installing a new instance. Setting
the administrator password with `ak changepassword` alone does not mark setup
complete: the root URL can continue redirecting to `/setup`, where the initial
flow may be inapplicable. If recovering from that state, back up the database,
verify the administrator's login and inspect the deployed Authentik version's
setup behavior before making changes. Authentik 2026.8.7's documented
`set_flag` management command can set the `setup` flag after those checks.
This only marks setup complete; it does not perform the other post-setup steps.
Review the initial flow and out-of-box blueprint state separately; do not
re-enable a setup flow or reset the administrator to make it applicable.

## Local users

Local Authentik users can use application OIDC and ForwardAuth without a Google
source. Keep the break-glass `akadmin` account separate from daily access.

1. Agree on each person's username, email and ordinary access groups. Do not copy
   colony users or infer access from an email address.
2. Sign in as an administrator at `https://sso.k3s.misiko.li/if/admin/`.
3. Under **Directory > Users**, create an active internal user with the agreed
   username and email. Use a real email controlled by that person for
   applications that require an email claim; do not mark it verified merely
   because an administrator entered it.
4. Set a unique generated password through the user's password action. Deliver
   it through a password vault or other private channel, never chat or tracked
   configuration. If automation generates it, store it in a current-user-owned
   `0600` file beneath a `0700` directory, for example
   `config/profiles/k3s/secrets/authentik/users/<username>/password`.
   Preserve existing credentials rather than silently resetting them.
5. Add only the explicitly approved ordinary groups:

   | Group | Application access |
   | --- | --- |
   | `users` | Open WebUI when onboarded |
   | `developers` | Gitea, Adminer and Code Server when onboarded |
   | `monitoring` | Uptime Kuma when onboarded |

   Membership does not configure an application's SSO integration by itself.
   Never add daily users to the built-in superuser group to grant app access.
6. Have the person sign in through the default authentication flow in a fresh
   private browser session, change the delivered password and enroll MFA.
   Save recovery codes privately.
7. Test application login with the authorized user and denial with a separate
   user outside the application's bound group. Test membership removal,
   logout, local application recovery and relevant non-browser clients.

Authentik users and application-local users are separate identities. Open WebUI
has automatic email-based merging disabled: existing local accounts require a
reviewed linking procedure, not a change to the global merge setting.

## Optional Google login

Google is optional; defer it without blocking local-user SSO. The detailed
source, verified-email and admission-policy procedure is in
[Add Google Login](authentik.md#add-google-login). For this separate instance:

1. Register a Google web OAuth client with the exact redirect URI:

   ```text
   https://sso.k3s.misiko.li/source/oauth/callback/google/
   ```

2. Store the client ID and secret privately as
   `config/profiles/k3s/secrets/authentik/google-client-id` and
   `google-client-secret`, with file mode `0600` and directory mode `0700`.
   These are private handoff inputs, not automatically consumed by the
   application-onboarding helper.
3. Obtain an explicit approved-email allowlist and intended group assignments.
   Do not automatically grant application access or administrator privileges
   based on Google login.
4. In Authentik, configure a Google OAuth source with slug `google` using these
   credentials. Preserve source-specific user/group matching rather than
   automatically linking existing local identities by email.
5. Configure the private `google-email-allowlist` policy and verify the mounted
   Google email-verification blueprint has applied. Follow the canonical guide
   for both enrollment and repeat-login checks; fail closed on missing or
   unverified email claims.
6. Only then add the source to the default authentication identification
   stage. While the Google OAuth app is in Testing, configure its approved test
   users as well.
7. Verify approved and rejected Google accounts, explicit group assignment,
   local-user login, break-glass recovery and logout. Review account linking
   separately for people who already have local Authentik/application accounts.

Do not expose credentials in commands, logs or chat. Adding Google later must
not disable local login or replace the original issuer hostname.

## File-mounted secrets

The profile uses `composeSecret` to associate each private source file with a
named secret in the shared Compose definition. Compose mounts the validated
source file; Kubernetes uses a labctl-managed Secret projected at the same
container target. Both server and worker consume the same original key.

Keep mounts in Compose rather than duplicating their target paths in profile
settings. See [managed secrets](labctl-design.md#managed-secrets).

## Open WebUI

The Kubernetes profile uses local password authentication; OAuth is disabled.
The Kubernetes stack profile omits the OIDC client settings, and readiness
requires authentication, local login, closed public signup and the retained
local administrator. This differs from colony's SSO configuration.

The previously created Authentik application and private client credential are
retained for future review, but are not consumed by the Kubernetes workload.
Retaining them is not credential revocation; review any existing provider
sessions and credentials before relying on revocation.

ForwardAuth onboarding through the helper currently rejects Kubernetes targets
before contacting Authentik or editing Docker callback routes. The bootstrap
Traefik compiler does not yet support an authentication middleware adapter.
Do not remove the three local-only middleware overrides until a reviewed
Kubernetes middleware/callback deployment path and acceptance tests exist.

## Gitea

The shared Authentik application manifest defines a native OIDC provider bound
to `developers`. The Kubernetes profile currently uses local access and does
not declare the Gitea SSO client settings. To prepare SSO later, configure the
client ID and signing key and declare the private client credential using
`helperSecrets`; review the Authentik helper plan and back up Authentik before
applying it:

```sh
scripts/authentik-apps.py --host k3s --application gitea
```

Once Gitea is installed, has a tested local administrator, and its application
data has a verified backup, the Gitea helper can inspect its existing source:

```sh
docker/dev/gitea/gitea-auth.py --host k3s \
  --kubeconfig /home/buba/.kube/config --context k3s
```

Add `--apply` only after reviewing the plan and creating the matching Authentik
provider. The helper uses Gitea's supported administration command inside the
selected Kubernetes workload. That CLI accepts the client secret as a command
argument: the secret can be visible to privileged processes and Kubernetes API
audit logs. Use this method only when those logs and the cluster are trusted.
The helper does not print command output on errors. Gitea must remain on
`localaccess@file`; preserve local login, test account linking and native Git,
API and SSH clients before calling the migration accepted.

## Backup and recovery

Private database exports are stored under
`config/profiles/k3s/backups/authentik/<timestamp>/`. An export consists of
`database.dump` and `globals.sql`; it is not a complete recovery set.
Open WebUI's pre-change, integrity-checked SQLite backup is under
`config/profiles/k3s/backups/open-webui/`.

For complete recovery retain:

- Checked database exports and compatible PostgreSQL image.
- Authentik data, certificate and template claim contents.
- Original private deployment secrets and application credentials.
- Both the profile and complete labctl state directory, including history.
- Shared Compose definitions and blueprints.

The local export directory is on the controller, not an independently verified
off-host backup. Schedule exports and off-host copies through a reviewed
Kubernetes backup workflow, and test restoration before relying on recovery.
Never generate replacement secret keys for a restore, adopt unrelated resources,
or delete receipts to retry. Preserve the issuer hostname and recover identity
before dependent applications. See [Authentik recovery](../docker/core/authentik/README.md#recovery).

## Acceptance

Readiness over HTTPS:

```sh
curl --fail --silent --show-error \
  https://sso.k3s.misiko.li/-/health/ready/
```

Readiness does not prove user login, group denial, revocation, logout, session
expiry, MFA, application account linking or recovery. Exercise the
[application onboarding checklist](../docker/core/authentik/app-onboarding.md#acceptance-checklist)
with approved ordinary accounts before declaring application SSO accepted.
