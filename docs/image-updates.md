# Docker image updates

Press `U` in the main view, or choose **Open Docker image updates** from the command palette (`Ctrl+K`). The first visit checks the current Docker system if there are no results yet. Open **All Images** for up-to-date, pinned, and unchecked rows. **Errors** shows registry and platform failures. The container tree marks available (`↑`), downloaded (`↓`), current (`✓`), pinned (`◇`), ignored or local (`–`), unchecked or unknown (`?`), and failed (`!`) images. The Inspector shows the last successful check and image identities. The Dashboard opens Image Updates with `u`.

| Key | In Image Updates |
| --- | --- |
| `Tab` / `Shift+Tab` | Switch views |
| `↑` / `↓`, `j` / `k`, `PgUp` / `PgDn` | Navigate |
| `/` | Search containers, images, or operations |
| `s` / `g` | Cycle sort order or group by Compose stack |
| `r` / `Esc` | Check the current system or cancel a check. In History, `r` reloads the records. |
| `Enter` | Inspect the selected image |
| `n` / `c` | Look up release notes or copy image details while inspecting |
| `Space`, `a`, `A`, `x` | Toggle the current row, select visible updates, select all eligible updates on this system, or clear selection |
| `i` | Ignore or unignore this registry manifest digest |
| `I` | Ignore or unignore all updates for this container. Compose replicas of the same service are ignored together. Ignored containers move to the **Ignored** tab, where `I` restores them. `I` in the main container view does the same for the selected container. |
| `u` | Review the selected updates, or the highlighted update if there is no selection. While inspecting an update, review that update. |
| `e` | Change the batch failure policy during review |
| `y` | Confirm a reviewed update or rollback |
| `b` | Review a rollback from History |
| `F` | Show the current system or all systems in History |

The command palette also checks the selected container, checks the whole system, reviews available updates, updates a selected container or Compose stack, and opens history. Select an available image and press `u` inside Image Updates for digest-bound deployment. The main container view's `u` still opens Replicate with its existing pull-and-recreate behavior; `U` opens Image Updates.

An automatic update that `whatthedock watch` held under the vulnerability
policy shows **Held · new critical** or **Held · scan unavailable** as its
status; inspect it for the reason and findings, and press `u` to review and
deploy it anyway. See [Hold updates that introduce critical
vulnerabilities](watch.md#hold-updates-that-introduce-critical-vulnerabilities).

## Try the demo

Run `./start.sh --demo` from a source checkout. Open Image Updates and select
`media-jellyfin-1` to try a successful deployment, or `media-radarr-1` to
see a simulated download failure. To roll back the successful deployment,
dismiss the batch results with `Esc`, switch to **History**, highlight the
operation, then press `b` and `y`. Demo operations only affect the fixtures
for that session.

## Registry access

Checks read the running image's immutable Docker configuration ID and platform. The configured image reference is normalized using Docker rules. The registry client reads the current tag's manifest or index, selects the running OS, architecture, and variant, and validates the selected manifest and small configuration document. Docker's running image ID is compared to the registry configuration digest, or to the manifest and index digests that Docker's containerd image store uses as image IDs. The registry root digest, platform manifest digest, and repository digest reported by Docker remain separate. A matching configuration ID on disk can be reused even when the original tag now points elsewhere. Checks download no filesystem layers.

Docker Hub, GHCR, GitLab, Quay, Codeberg, and private OCI-compatible registries are addressed using the image's registry hostname and port. Public checks work anonymously. For a local Unix socket or Windows named pipe, WhatTheDock uses a matching saved OS keychain login first and then Docker's `$DOCKER_CONFIG/config.json` or `~/.docker/config.json`. Registry-specific `credHelpers` and the global `credsStore` can supply a username and password or a registry PAT. An SSH system uses the SSH account's Docker configuration and remote credential helpers. A direct TCP Docker endpoint uses anonymous image checks. The check's HTTPS requests run on the machine running WhatTheDock, so that machine needs registry DNS and network access. Pulls are sent to the connected Docker daemon.

The checker uses normal HTTPS trust roots. A private registry with a custom certificate authority needs that CA trusted on the machine running WhatTheDock and by the Docker daemon. Plain HTTP, insecure TLS, credential-helper identity tokens, and private cross-host credential issuers outside the recognized public issuers are currently unsupported for checks. Registry credentials are scoped to the matching registry. Cross-host configuration blob redirects carry no registry authorization. Registry and SSH errors in Image Updates use fixed messages.

| Check result | What to try |
| --- | --- |
| Authentication required | Refresh the login for the matching registry. For SSH, sign in as the SSH account on the remote host. Press `r` in Image Updates to check again. |
| Rate limited | Wait for the registry limit to reset, or configure a valid registry login where the registry offers a higher authenticated limit. |
| Registry unavailable | Check DNS, HTTPS trust, and reachability from the machine running WhatTheDock. |
| Digest pinned | Change the image reference through your normal configuration workflow if you intend to deploy a different digest. |

The Details view shows OCI metadata when the image publishes it. A digest change can come from a rebuild. The GitHub lookup uses the image's HTTPS source repository, OCI version, and full revision. It presents a release only when its exact tag resolves to the OCI revision. WhatTheDock sends no registry credentials or container settings to GitHub.

## Review, deployment, and rollback

A plan lists the target system, current and approved image, Compose service, replicas, runtime state, and persistent mounts. Confirmation authorizes the selected platform manifest digest. WhatTheDock verifies that manifest again, reuses or pulls the approved image, verifies its configuration ID on the connected daemon, and checks the workload for changes before replacement. Only the selected workloads are recreated. A running workload will be interrupted. The writable container layer can be lost.

Standalone replacement uses the original Docker configuration and HostConfig. Docker mounts declared without a volume name are attached by their existing volume identity. Containers with unsafe or unrecognized configuration are blocked with a reason. Docker may apply defaults from the new image to previously unspecified configuration. Compose replays the recorded project directory, ordered Compose files, and project environment files. It validates the resolved service against the recorded configuration. A temporary stdin override supplies the verified local image ID to `compose up` with `--no-deps`, `--no-build`, and `--pull never`. The original Compose files stay as written. A later external Compose deployment can reconcile the service to whatever the original reference resolves to at that time.

Compose requires a project whose files, environment, and service configuration still reproduce what is running. Services with mixed replica images or mixed running states require manual reconciliation. A missing replica during interrupted recovery can require manual volume reattachment. Updates preserve the replica count and check each replica's mounted storage, image, and state. Named volumes, bind mounts, and anonymous volumes retain their identities on supported workloads.

Downloads can be cancelled. Once a replacement starts, cancellation stops remaining batch items and allows the active replacement to finish verification or recovery. Batches deploy sequentially and stop after the first unrecovered failure unless the user selects **continue**. Docker's health check is used when configured. For workloads without one, WhatTheDock observes that the containers stay running without restarting and reports the absence of a health check. Stopped workloads stay stopped.

History is stored alongside settings in `image-update-history`. Before recreation, the old image receives a unique local retention tag and its recovery record is written with owner-only permissions. The image curator protects these tags. Opening History or completing a deployment releases eligible expired or restored tags on the connected system. The default retention period is seven days. Use History to restore a retained image even if the original upstream tag has moved or disappeared. Rollback requires the same Docker daemon and a workload that still matches the operation. The history view contains image identities and summaries. Standalone recovery records contain the Docker configuration needed for recreation and can include environment values. Treat the history directory as private. Rollback leaves databases, migrations, and volume contents as they are.

## Settings

Open Settings with `,`, select **Image Updates**, and press `Ctrl+S` to
save changes. Startup and periodic checks are read-only.

| Setting | Default | Range or format |
| --- | --- | --- |
| Automatic image checks | Off | Checks periodically while WhatTheDock is open |
| Check images on startup | Off | Checks when a Docker system connects |
| Image check interval | 30 minutes | `1m` to `24h` |
| Registry timeout | 15 seconds | `1s` to `1m` |
| Registry concurrency | 4 | 1 to 32 simultaneous checks |
| Registry cache | 5 minutes | `0s` to `1h`. Pressing `r` bypasses the cache. |
| Health timeout | 1 minute | `5s` to `10m` |
| Auto rollback | On | Restores the previous image after failed health verification where recovery is available |
| Rollback retention | 7 days | `1h` to `2160h` |
| Ignored images | Empty | Space-separated repositories or tagged references, such as `nginx` or `redis:7` |
| Ignored containers | Empty | Space-separated system ID and container name pairs, such as `local/redis`. Press `I` to add or remove one. |
| Ignored digests | Empty | Space-separated normalized `registry/repository@digest` entries. Press `i` in Image Updates to add or remove one. |

## Implementation and tests

`internal/registry` handles normalized references, authentication, bounded OCI reads, and verified descriptors. `internal/imageupdates` contains the checker, deployment and recovery orchestration, versioned history, and optional release notes. The Docker adapter uses the existing local or SSH provider and exposes raw SDK configuration only to the update engine. The Compose adapter runs through the existing Compose command infrastructure. The Bubble Tea UI tags async checks with both the system epoch and request generation. The history store serializes operations against the same daemon within the settings directory.

Normal tests use fake registries, the deterministic demo, and mocked Docker or SSH boundaries. To exercise standalone and Compose recreation and rollback on an explicitly separate disposable daemon, preload two Linux test images containing `sh` and `sleep`, and run:

```sh
WTD_IMAGEUPDATE_INTEGRATION=1 \
WTD_TEST_DOCKER_HOST=unix:///path/to/disposable-docker.sock \
WTD_TEST_OLD_IMAGE=existing-test-image:old \
WTD_TEST_NEW_IMAGE=existing-test-image:new \
go test ./internal/docker ./internal/ui -run DockerImageReplacementIntegration -v
```

Both tests reject the default Docker socket. They clean up their disposable standalone containers, Compose project, and volumes. The Compose test also checks two replicas and verifies an unrelated service keeps its original container.
