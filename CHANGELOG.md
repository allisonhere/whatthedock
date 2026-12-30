# Changelog

Notable changes to WhatTheDock. Versions follow the git tags; patch releases that
only re-cut a build are folded into the nearest entry.

## [Unreleased]

## [0.1.46] - 2026-12-30

### Added
- Vulnerability scanning: `V` on a container scans its image with Trivy (when
  installed; it says how to install it when not) and lists findings most
  severe first, with the installed and fixed versions. Filter by severity
  (`Tab`), fixable only (`f`) or search (`/`); `Enter` shows the advisory,
  `o` opens it, `c` copies the ID, `i` ignores an ID everywhere. Reports are
  cached by image ID and reused until Trivy's database changes. The Inspector
  shows the counts, the tree marks images with critical or high findings, and
  the Dashboard's Fleet card counts them. Scanning runs on this machine; on SSH
  systems the image is read from its registry by digest, falling back to the
  tunnel. While a scan runs, the panel lists its steps (database download,
  reading the image's layers, checking packages) with the current one
  spinning, a progress bar with megabytes for the database download, the
  elapsed time and the queue position; a rescan shows the same in one line.
- Vulnerability overview (`Ctrl+K`): every image on the system with its
  counts, worst first; `a` scans them all in the background, one at a time.
- Image Updates: `V` scans the exact digest an available update would deploy
  and shows what it fixes or adds compared with the running image, also on
  the deploy review.
- Settings → Security → Hold auto-updates that introduce critical
  vulnerabilities (off by default): before an automatic update, `whatthedock
  watch` scans the running image and the exact candidate digest and compares
  them finding by finding. A new critical finding, or one that became
  critical, holds the update; fixed findings don't offset it. A missing
  Trivy, a failed scan or an unknown digest holds it as "Scan unavailable".
  Held updates are never pulled or recreated and are checked again each
  cycle. Image Updates shows held rows with the host, workload, candidate
  digest, reason and findings; `u` reviews and deploys anyway, with the hold
  shown in the review. `u` now also works while inspecting an update.
- Settings → Security: turn scanning off, scan new images automatically, hide
  unfixed findings, edit ignored IDs, and set the `whatthedock watch` alert
  level. With alerts on, `watch` rescans running images daily and notifies
  about new critical (or high) findings once each.

### Fixed
- CPU usage on Podman older than 6.2 with cgroup v2 was far too high, up to
  every core at 100% for a nearly idle container, because those versions leave
  idle time out of the host CPU counter. Podman containers are now measured
  against elapsed time.
- An SSH system whose remote socket refused the connection blamed the
  `docker` group even when the host runs Podman and **Remote socket** was still
  `/var/run/docker.sock`. The message now names the Remote socket setting and
  the rootless Podman path, and testing the system (`t`) or the Systems
  overview looks on the host and names the Docker or Podman socket to use, or
  says the configured one exists but can't be opened or has nothing behind it.
- Security updates: WhatTheDock now requires Go 1.26.12, which fixes known
  vulnerabilities in Go's standard library, and updates its SSH library, where
  a misbehaving server could hang a connection, and its OpenTelemetry
  libraries.
- `whatthedock watch` could lose or corrupt `watch-state.json` when two
  saves overlapped (several systems, or an image check and a security scan
  at once), so already-announced updates were announced again.
- After an out-of-memory kill that the restart policy recovered from, the
  container's next normal stop was reported as another unexpected
  out-of-memory kill.
- File browser: moving between folders quickly could put a pane back in a
  folder you had already left, and viewing a second file before the first
  had loaded could show the first one.
- File browser: saving a file edited in `$EDITOR` overwrote the container's
  copy without asking when it couldn't be re-read to check for changes
  (it had grown too large, permissions, or a dropped connection). It now
  asks first.
- Systems overlay: refreshing (`r`) or reopening it while a check was still
  running could show the older check's result.
- Switching systems while something was still running could apply it to the
  wrong host: a late `sudo` prompt could shut down or reboot the new system,
  and late image, network and volume lists or paste checks were shown for it.
- A new SSH system could reuse the tunnel of a deleted one and control the old
  host. Tunnel sockets now belong to one exact SSH endpoint and live in a
  private directory. Sockets of other users are refused.
- Replicate, restart policy and resource limits apply to the container the
  dialog was opened for, even if the list changes meanwhile. Changing the
  restart policy keeps the retry limit, and the CPU and memory editors start
  from the current values.
- Editing or replicating a standalone container keeps the original until the
  new one has stayed up for a few seconds or passed its health check, and goes
  back to it otherwise.
- File browser: **replace** keeps the original until the new copy is complete,
  so a failed or cancelled copy no longer loses it. Copying or moving a folder
  onto itself through a link or bind mount no longer deletes it. A backslash in
  a file name is no longer treated as a folder separator, which could overwrite
  another file. Rename acts on the file it was opened for.
- Compose: choosing another file in the form could write the first file's
  content into it. Saving a whole local stack now makes a backup first, as it
  already did over SSH. Deleting a service reports an error, and changes
  nothing, when its file can't be read. A dropped SSH connection is no longer
  taken for a missing file.
- Compose: editing one environment variable leaves the others alone, with their
  comments. Variables inherited from the host (`TOKEN:` without a value) stay
  inherited instead of becoming empty.
- Compose Catalog: entries belong to one system, so saving a stack no longer
  replaces another host's entry with the same path. Files keep Compose's order,
  so an override file is no longer applied before its base file. Saving a stack
  over SSH no longer freezes the screen, and a late Git result no longer closes
  an open editor.
- Image Updates: with Docker's containerd image store, current images were
  shown as outdated and updates failed. Containers attached with `docker
  network connect` were blocked as having a static address. MAC addresses are
  kept.
- Image Updates: recovery checks that the original container really is back,
  including its name, restart policy and running state. An interrupted manual
  rollback can be recovered from History.
- `whatthedock watch` finishes or undoes a replacement in progress before it
  stops. Run `whatthedock install-service` again so systemd allows time for it.
  It also reports a stopped local daemon as unreachable instead of connected.
- Vulnerability scans of SSH systems ask the registry for the platform that is
  running, not always `linux/amd64`. With a severity filter on, `Enter` and `r`
  act on the highlighted image.
- Logs of a stopped container could miss their last lines, and refreshing Stats
  or reopening the Dashboard added another polling loop each time.
- Settings are saved atomically, so an interrupted save can't damage them.
- Security: a saved AI key is only sent to the provider, or custom host, it was
  entered for. Registry logins are only sent to the registry or its known token
  server when listing tags; a self-hosted registry with its token server on
  another host is now listed anonymously. Webhook addresses are left out of
  error messages, and control codes in container labels no longer reach the
  terminal.
- The install script verifies the download and checks that it runs before it
  replaces an installed version.

## [0.1.41] - 2026-12-14

### Added
- File browser: `F` on a container opens two panes, this machine and the
  container, keyed like TideFTP. Copy or move between them (`c`/`m`) or within
  a side with a clipboard (`y`/`x`/`p`); rename (`F2`), new folder/file
  (`n`/`N`), delete, filter, sort and hidden files. `v` views a text file and
  `e` edits it in `$EDITOR`, writing it back with its owner and permissions
  kept, and asking first if it changed meanwhile. Name conflicts offer
  replace, keep both or skip. Works on running and stopped containers; one
  with no `rm`/`mv` (or a stopped one) is browse-and-copy only.
- File permissions in the browser: rows show permissions and owner; `P` and
  `O` change them (optionally for everything inside a folder). Uploaded files
  are owned by the destination folder's owner by default (Settings → Files →
  Upload owner: folder owner, container user or root). A permission error in a
  container offers to retry as root, resuming a multi-item copy or move where
  it stopped.
- Stack actions: on a stack row, `s`, `Alt+r` and `Alt+p` start/stop, restart
  or pause every container in the stack, and `u` pulls and recreates the whole
  stack (`docker compose pull`, then `up -d`). Previously these keys on a stack
  row acted on whichever container had been selected before.
- Multi-select: `Space` marks container rows (shown with `✓`). While any are
  marked, `s`, `Alt+r`, `Alt+p` and Kill act on all of them. `Esc` clears the
  marks. Failures are reported per container without stopping the rest.
- The Systems overlay (`S`) shows each system as up or down, with its round
  trip, engine version, running/stopped/unhealthy container counts, stacks,
  images and host CPU/RAM. Press `r` to refresh.
- `whatthedock watch` runs in the background and sends alerts to ntfy, a
  webhook (Gotify, Discord, Slack, Mattermost), or desktop notifications.
  It alerts when a container stops unexpectedly (with its exit code and any
  out-of-memory kill), becomes unhealthy, or is restart-looping, when a
  system becomes unreachable, and once per new image version. Configure it
  in Settings → Notifications, which can send a test notification.
  `whatthedock install-service` writes a systemd user unit for it. See the
  [watch guide](docs/watch.md).
- Automatic image updates: `O` (main view, Image Updates, or the palette)
  opts a container, or a whole Compose service, into updates that
  `whatthedock watch` deploys through the verified path, with health checks
  and automatic rollback.
- Releases ship linux-arm64, darwin-amd64, and darwin-arm64 binaries alongside
  linux-amd64. Each is signed for self-update, and a
  `whatthedock-<tag>-checksums.txt` sha256 manifest is included.
- Packaging for the AUR (`whatthedock-bin`) and a Homebrew tap formula. See
  [docs/packaging.md](docs/packaging.md). Package-managed installs (AUR,
  Homebrew, or distro builds that set `UpdatesManagedExternally`) turn off
  the in-app updater and show the package manager's update command instead.
  `./publish.sh aur|homebrew|all vX.Y.Z` publishes a release (each step shows
  its diff and asks before pushing). The release tool offers `a` and `h` on
  its done screen, and `-auto` accepts `-aur` and `-homebrew`.
- Podman support through its Docker-compatible API. On a Podman-only
  machine (no running Docker, no `DOCKER_HOST`) whatthedock finds the Podman
  socket on its own. Otherwise, set a local system's Docker host to `podman`
  to use the detected socket. `doctor` labels
  Podman servers and explains how to start an inactive socket. See the
  [Podman guide](docs/podman.md).
- `U` opens Image Updates from the main view. `u` is still Replicate.
- `I` ignores image updates for the selected container, or the whole Compose
  service, until you press `I` again. It works from the main view, Image
  Updates, and the command palette.
- Image Updates checks registry manifests for the running container's platform
  without downloading layers. The container tree, Inspector, and Dashboard
  show available updates and images already downloaded.
- Review and deploy exact digests for standalone containers or Compose services.
  The Updates Center supports search, multi-selection, sequential batches,
  pull progress, health verification, and rollback from persistent history.
- Image update settings cover automatic read-only checks, registry credentials
  from the selected system, ignores, health timeouts, and rollback retention.
  The image curator protects images retained for rollback. On the Dashboard,
  `u` opens Image Updates. Demo mode illustrates updates and recovery.
  See the [Docker image updates guide](docs/image-updates.md).

### Changed
- In the Systems overlay the selected system is highlighted across both of
  its rows (name and status), with the rail running down both and all text
  white in every theme.
- `Enter` on the system you're already connected to closes the Systems
  overlay instead of leaving it open. Switching to another system closes it
  once connected; a failed switch keeps it open with the error.

### Fixed
- Image updates on Podman could fail with "workload changed after review".
  Podman generates a new daemon ID every time its socket-activated service
  restarts, and it restarts when idle, even mid-update. Podman systems are
  now identified by host name and storage root.
- A hand-edited Compose catalog `index.json` with an ID like `../..` could
  make Delete remove directories outside the catalog, including
  `settings.json`. Catalog IDs that the app didn't generate are now refused.
- Git import followed a repository's symlinked `compose.yml` to any local
  file, and Git sync trusted the stored file path, which allowed `../`. Both
  now read only regular files inside the clone.
- The `podman` host shorthand picked a stopped socket's leftover file over a
  live socket. It now picks the first socket that accepts a connection.
- One network that couldn't be inspected emptied the whole Networks curator.
  It is now skipped.
- Paste placeholders for missing bind mounts could be created outside their
  folder when a mount destination was `/..`.

## [0.1.40] - 2026-11-28

Covers 0.1.30 through 0.1.40.

### Added
- WhatTheDock has an app icon. The release installer adds it and a launcher
  entry under `~/.local/share` on Linux (a `WhatTheDock.desktop` you already
  have is left alone), and `whatthedock install-desktop` does the same after
  `go install`.
- `l` on a stack row shows the merged, service-tagged logs of every service in
  the stack (filter, pause, follow and copy work as usual).
- Pause/unpause (`Alt+p`) and kill (command palette) for the selected container.
- Curate Docker images: `Enter` on an image opens the create form for a Docker
  container prefilled with that image and a suggested name. The curator used to
  be delete-only, with no way to run what it lists.
- Dashboard: `s` sorts the list by name, CPU, memory, or network (heaviest
  first), and the header marks the active column. The highlight follows its
  container when a refresh reorders the rows.
- Dashboard: the header is now four stat cards (CPU, MEM, NET, FLEET) with
  heat-tinted borders that pulse on refresh and a segmented status bar; small
  terminals keep the compact summary.
- Dashboard: `g` groups containers under a header per Compose stack, with a
  per-stack rollup of counts, CPU, memory and attention.
- Dashboard: UP and RST columns show each container's uptime and restart count
  (the count is inspected every 30 seconds, not every poll), rows are banded,
  and the selected row is washed with the accent colour.
- Dashboard: the bottom row names the containers that need attention, with the
  reason.
- Dashboard: every Graph style now redraws the CPU, memory and network columns of
  the container list (before, only network and memory changed, and CPU never
  did). `gauge` and `bars` fill a bar with the latest value (thin, or chunky
  with eighth-cell precision); `wave`, `blocks` and `braille` draw the recent
  history of each metric.
- Settings has an **About** section with **About WhatTheDock** (the About screen;
  `Esc` returns to Settings) and **View changelog**, which shows this file
  (bundled into the binary) in a scrollable overlay.
- Inspector: `Enter` on **Restart** opens a picker (`no`, `always`,
  `unless-stopped`, `on-failure`) that changes the container's restart policy in
  place. `Enter` on the new **Limits** rows (CPU, Memory) edits the limit in place
  (`0.5`/`2` cores; `512m`/`1g`/bytes). `0` asks Docker to remove a limit; Docker
  can ignore that on an in-place update, so the app re-inspects the container
  and reports it if the old value is still there.
- Curate Docker networks and volumes: `N` creates one. A network can also take a
  subnet and gateway (checked before anything is sent).
- Curate Docker networks, volumes and images: `a` selects every unused item (and
  clears them again), so `a` then `d` prunes after the usual confirmation.
- Curate Docker images: `i` shows an image's size, creation time and layer
  history (the Dockerfile step behind each layer).
- Curate Docker images: `p` pulls an image, showing per-layer progress. A bare
  repository (`nginx`, `linuxserver/radarr`) lists its tags from the registry so
  you can pick one; `repo:tag` pulls directly. Registries using the standard v2
  token (Bearer) or Basic authentication are supported. `Ctrl+L` at the prompt saves a registry
  login in the OS keychain for tag listing and direct Docker pulls through the
  local socket or named pipe. SSH pulls use the remote account's Docker credentials.
- Compose catalog: `G` clones a Git repository (shallow), lists its Compose
  files, and adds the one you pick as a draft. Needs `git` on the machine running
  WhatTheDock.
- Compose catalog: `U` re-fetches a Git-imported entry from its repository,
  shows a diff, and updates the entry on confirmation. Entries now remember
  their repository URL and file path.
- `t` opens an app-template picker (Nginx, PostgreSQL, MariaDB, Redis, MinIO,
  Grafana, Prometheus, Uptime Kuma, Vaultwarden, Jellyfin, Adminer, Whoami) that
  opens the create form prefilled. A `templates.json` next to the settings file
  in Portainer's v2 format adds more. Built-in secrets are left blank.
- `E` shows recent Docker events (start, die, restart, health…) with container
  names, newest first. In memory since launch; cleared on system switch.
- Docker Hub's pull rate-limit error now says what to do (save a docker.io
  login). Tag lists follow the registry's pagination. Raising a container's
  memory limit above its swap limit now updates swap too, so Docker no longer
  rejects it.

### Changed
- Settings is restyled after TideMail's: a quiet sidebar with the active section
  in capitals, rows marked by a left rail instead of a highlight bar, `●`/`○`
  toggles, `‹›` on values you cycle, and a one-line description under every
  setting.
- Settings is now a split panel: a section list on the left and the selected
  section's rows on the right. `Esc` leaves the rows first, then closes.
- Graph style `wave` is now a smoothed trend whose older samples fade, in the
  Dashboard and the Stats pane. Its old glyph list was not monotonic, so a bigger
  value could draw shorter than a smaller one.

### Fixed
- An empty argument in a container's command was dropped when the command was
  shown or edited as text (`a "" b` became `a b`); it is quoted now so it
  round-trips.
- After a theme change the FLEET card and the help legend kept the default
  theme's status colors.
- The application update check read GitHub's release JSON with no size limit; it is capped
  at 1 MiB like the binary and signature downloads.
- Restoring or pruning Compose backups found nothing when the compose file's path
  contained `[`, `]`, `*` or `?`.
- Confirming an edit of a Compose service with nothing changed rewrote the
  compose file from the copy read when the form opened, undoing any edit made to
  the file in between. It now just brings the service up.
- A Compose service with a container-only port (`"80"`, `80/udp`,
  `127.0.0.1::80`) or an anonymous volume (`/data`) loaded into the edit form
  but could never be applied. Those entries stay out of the form and are left
  untouched in the file.
- Editing an adopted container over SSH could have fields you had already typed
  into replaced by the live container's values when the file check returned.
- Ranged port bindings (`8000-8010/tcp`) showed up as container port 0 in Edit
  and Clone; they are expanded to one entry per port.
- The command palette's Delete skipped the multi-service stack warning that the
  `D` key shows.
- `Ctrl+C` did nothing in the shutdown/reboot confirm; it now cancels, like `Esc`.
- Keychain SSH systems with no username sent an empty one and failed to log in;
  the current OS user is used, as the `ssh` command does.
- Container memory on cgroup v1 subtracted `inactive_file` instead of
  `total_inactive_file`; it now matches `docker stats`.
- Copy/paste and clone dropped an `on-failure` restart policy's retry cap; it is
  kept now unless you change the policy. A pasted container with no restart
  policy also stays "no restart" instead of becoming `unless-stopped`.
- Editing a Compose service's ports or volumes deleted every entry the form
  can't show (a container-only `target: 80` port, an anonymous or tmpfs volume)
  and the extras on long-form entries you hadn't touched. Only entries you
  removed or changed are rewritten now.
- Editing a service defined in both the base file and a leftover override
  reverted every setting only the override had. The override's fields are folded
  into the base (ports and volumes added, environment merged by name), and an
  override that still holds keys the form doesn't manage is kept without the
  fields that moved. Local and SSH.
- Adding a system after deleting one could reuse an ID that was still in use,
  and with it the same tunnel socket and keychain entry. New systems get an
  unused ID, and a duplicate is refused before anything is written to the
  keychain.
- Switching a system off keychain auth, or deleting it after that, left its
  stored password behind. Both now remove it.
- Env values named like `STRIPE_KEY`, `ENCRYPTION_KEY`, `DATABASE_URL`,
  `REDIS_URL` or `MONGO_URI` were not masked in a copied container's preview.
- Pasting or editing a container could turn a volume whose source looks like a
  path into a bind mount; unchanged mounts keep their recorded type.
- Keychain SSH can verify a saved host key when `known_hosts` also contains an
  `ssh-mldsa44-ed25519` host key.
- `Alt+r` (restart) never fired: the key handler matched `r` and then checked
  for Alt, but Bubble Tea reports the key as `alt+r`.
- Dashboard: fleet RAM summed every container's limit, so containers without a
  limit (which report the host's total) counted the whole machine once each. It
  now shows the host's capacity once.
- Dashboard: the bottom row said "all healthy" while the header counted an
  UNHEALTHY container. Unhealthy and restarting containers now count as needing
  attention.
- Dashboard: fleet CPU is shown as a share of the whole machine, with the core
  count, instead of a sum of per-core percentages.
- Container CPU% was a lifetime average, not current load: Docker's one-shot
  stats carry no previous sample, so it divided the container's CPU time since
  start by the host's uptime. CPU is now measured against the previous poll of
  the same container (the first poll of a container shows 0%).
- Logs could show garbage or lose their first characters on a line: the
  multiplexed stdout/stderr stream was un-framed by guessing per line, which
  broke whenever a frame header's length byte happened to be a newline. Logs are
  now demultiplexed properly (TTY containers pass through untouched), and a log
  line over 1 MiB is split instead of silently ending the stream.
- The keychain-mode SSH tunnel never recovered after a network drop or
  sleep/wake: the local socket stayed up, so the dead connection was reused until
  the app restarted. It now reconnects on its own (re-reading the password from
  the keychain), and opening a channel on a stalled connection times out.
- The keychain-mode SSH handshake had no timeout when the caller's context had no
  deadline, so a server that accepted the connection and went silent hung the
  app at startup. It is now bounded to 10 seconds.
- Editing, creating, deleting or restoring a Compose file reset its permissions to
  `0644`, making a `0600` file with secrets world-readable, and replaced a
  symlinked file with a regular one. The original mode is now kept (remotely via
  `cp -p`) and writes go through a symlink to its target.
- Keychain-mode SSH failed with `knownhosts: key mismatch` for a trusted host
  whenever the server negotiated a different host-key type (say ECDSA) than the
  one in `known_hosts` (say ed25519). It now retries once, offering only the key
  types `known_hosts` has for that host, as OpenSSH does. A genuinely changed key
  of the same type is still refused.
- An SSH tunnel whose remote end refuses the Docker socket (the remote user isn't
  in the `docker` group) showed only `connection reset by peer`; the status line
  now says the remote socket refused the connection and what to check.

## [0.1.29] - 2026-10-18

### Fixed
- Stuck "connecting" status, clipped help text, placeholder image, and the
  start/stop label.
- Non-socket paths are preserved; resource curators scroll.

## [0.1.28] - 2026-09-13

### Added
- Restore-last-compose-backup action.
- Secret and recovery hygiene checks in `doctor`.
- Shutdown/reboot of a host now requires typing the host name to confirm.
- End-to-end tests for the dangerous Compose edit seams.

### Fixed
- Paste failures for missing bind mounts and host networking; errors are surfaced.
- System-id collisions, download caps, and compose parsing bugs.
- Update client no longer caps downloads; the signing key matches the baked
  verifier, with a preflight against drift.
- Batch of data-loss bugs; Compose applies are now recoverable.
- Compose edit dirty tracking replaced with a baseline-based model.

## [0.1.27] - 2026-09-13

### Changed
- README and docs refreshed for the current app.

## [0.1.26] - 2026-09-12

### Added
- The UI follows the Omarchy desktop theme, and every widget obeys it.
  `OMARCHY_DIR` overrides the theme-color resolver.

### Changed
- Dashboard highlight appears only after navigation, rail-only.

## [0.1.24] - 2026-09-11

### Added
- `whatthedock doctor` diagnostic command.
- CPU gauge, braille-dot level coloring, and longer stats history with peak labels.

### Fixed
- Compose service edits silently discarding changes or wiping the base file.
- IPv6 port parsing and env whitespace loss in create/edit/paste.
- Published ports duplicated as exposed-only in Container Clipboard yank.
- Unsafe remove-before-create sequence when replicating a standalone container.
- Remote SSH Compose operations hanging or failing on auth.
- `start.sh` silently tunneling to a hardcoded remote host.

## [0.1.23] - 2026-08-28

### Added
- Container Clipboard, real field editing, and host shutdown/reboot.
- Missing bind-mount sources are redirected to a placeholder on paste.
- Copy the full app log from the overlay.
- Command palette organized into labeled categories.
- Dashboard eye candy: mood strip, fleet sparklines, hot-row tint.

### Fixed
- Leaked Compose labels on paste and gutted Adopt YAML.

## [0.1.21] - 2026-08-24

### Added
- Docker image and Compose catalog curation workflows.

### Changed
- Dashboard graphs are color-graded; ANSI codes are stripped from log lines.

## [0.1.17 – 0.1.20] - 2026-08-20 to 2026-08-22

### Added
- Create Stack: a multi-service compose paste deploys whole.
- Delete Stack, mirroring Edit Stack entry points.
- Compose catalog workflow.

### Changed
- Simpler stack tree; the topbar counts only multi-container stacks.
- Inspector mounts are sorted so they stop reshuffling.

## [0.1.8 – 0.1.16] - 2026-08-19

### Added
- Keychain SSH auth mode for non-interactive connections.
- Space toggles live/paused log tailing; live inline log filter; `L` expands logs.
- Install progress on the update popup.

### Fixed
- Password-auth SSH systems no longer hang launch.
- Create failures keep the form instead of losing it.
- Topbar wrapping and multi-line error mangling.

## [0.1.5 – 0.1.7] - 2026-08-17 to 2026-08-18

### Added
- Self-update, AI-assisted problem analysis, app log, and Compose adoption.
- Full-screen fleet Dashboard (`d`), bars and gauge graph styles, and a
  "start in dashboard" setting.

## [0.1.0 – 0.1.4] - 2026-08-13 to 2026-08-16

### Added
- Managed Docker systems, container/Compose creation, Ripple Compose editor.
- Delete, Replicate, Clone, and in-place edit (`m`) for containers and services.
- Exec shell into running containers; SSH tunnel reconnect on stale sockets.
- Status-bar spinner and real pull progress.
- Initial TideDock vertical slice, renamed WhatTheDock.
