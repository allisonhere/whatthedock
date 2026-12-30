# WhatTheDock

![WHAT THE DOCK?! logo](assets/whatthedock.png)

> [![NEW: Podman support](https://img.shields.io/badge/NEW-Podman%20support-e5484d?style=for-the-badge)](docs/podman.md)
> **WhatTheDock now runs on Podman.** Start the Podman socket and it is
> detected automatically, with no setup when Docker isn't running. Everything works the same: browsing, logs, Compose, and image updates
> with rollback. New in v0.1.41.
> [Set it up in two minutes →](docs/podman.md)

> [![NEW: File browser](https://img.shields.io/badge/NEW-File%20browser-e5484d?style=for-the-badge)](#files)
> **Browse and move files in any container.** Press `F` for two panes, this
> machine and the container: copy, move, rename, delete, edit in your editor,
> and change permissions and owners. New in
> v0.1.41. [See how it works →](#files)

> [![NEW: Vulnerability scanning](https://img.shields.io/badge/NEW-Vulnerability%20scanning-e5484d?style=for-the-badge)](#vulnerabilities)
> **See what's vulnerable before it bites.** Press `V` to scan a container's
> image with [Trivy](https://trivy.dev), right on this machine, and see what's
> critical, what has a fix, and whether an update fixes it. New since v0.1.42.
> [See how it works →](#vulnerabilities)

**A fast, keyboard-driven terminal app for Docker and Podman.** See every
container on every host and spot the broken ones. Fix them, update them
safely, and get back to work without typing a single `docker` command.

### Why you'll like it

- **Everything at a glance.** Containers grouped by Compose stack, live
  CPU, memory, and network sparklines, and a Problems pane for anything
  restarting, unhealthy, or dead. Optional AI analysis explains *why*.
- **Safe image updates.** WhatTheDock checks registries without pulling
  layers and shows exactly which digest you'll get. It deploys only what you
  approved, verifies health, and keeps the old image so a rollback is one key
  away. Press `U` to open Image Updates and `I` to silence containers you
  don't care about.
- **Alerts and hands-off updates.** `whatthedock watch` runs in the
  background and sends crash, health, and restart-loop alerts to ntfy, a
  webhook, or your desktop. It also auto-updates the containers you opt in
  with `O`, rolling back if the new image is unhealthy.
- **Know what's vulnerable.** Press `V` to scan a container's image for
  known vulnerabilities with [Trivy](https://trivy.dev), on this machine.
  See what's critical, what has a fix, and whether an available update
  fixes it before you deploy.
- **Edit without fear.** Create, edit, clone, and recreate containers and
  Compose services from a form with a live YAML preview. Your Compose files
  keep their comments, and every apply is backed up.
- **All your hosts, one app.** Local Docker, local Podman, or any machine
  over SSH (key, agent, or keychain password). Nothing listens on the
  network.
- **Move containers between hosts.** Yank a container's config on one host,
  switch hosts, and paste it on another with the Container Clipboard.
- **A Compose library.** Keep, tag, and archive your Compose files, import
  them from Git, and make them live on any host.
- **Housekeeping built in.** Curate unused images, networks, volumes, and
  Compose files, and shut down or reboot a host gracefully.

If `docker ps` (or `podman ps`) works on your machine, `whatthedock` almost
certainly does too. Try it with no Docker at all: `whatthedock --demo`.

It's still a young project, but the main workflow is solid.

## Screenshots

<table>
<tr>
<td width="50%">

**Problems, with AI analysis**
![Problems pane with an AI-generated analysis of a restarting container](screenshots/problems-ai-analysis.png)

</td>
<td width="50%">

**Logs**
![Color-coded log stream for a selected container](screenshots/logs.png)

</td>
</tr>
<tr>
<td width="50%">

**Dashboard**
![Full-screen dashboard with a fleet summary line and a CPU/memory/network sparkline row per running container](screenshots/dashboard.png)

</td>
<td width="50%">

**Create / edit**
![Compose service create form with a live generated YAML preview](screenshots/create.png)

</td>
</tr>
<tr>
<td colspan="2">

**Image Updates: review, deploy, roll back**
![Image Updates center listing available updates with digests, ages, and status](screenshots/image-updates.png)

</td>
</tr>
</table>

## Install

Install the latest release:

```bash
curl -fsSL https://raw.githubusercontent.com/allisonhere/whatthedock/main/scripts/install.sh | sh
```

It works on Linux and macOS (amd64 and arm64). Packages are on the way:

```bash
yay -S whatthedock-bin                   # Arch Linux (AUR)
brew install allisonhere/tap/whatthedock # Homebrew (macOS and Linux)
```

The installer downloads the latest release binary, verifies it, checks that it
runs, and only then puts it in `/usr/local/bin`. If that is not writable, it uses
`~/.local/bin`. It checks the release signature with OpenSSL 3 or later, and the
published checksum otherwise.
Set `INSTALL_DIR` if you want another location.

On Linux it also adds the app icon and a launcher entry (`WhatTheDock` in your
application menu, run in your terminal) under `~/.local/share`. If you already
have your own `WhatTheDock.desktop`, it is left as it is and only the icon is
added. After `go install`, run `whatthedock install-desktop` to do the same.

Build from source:

```bash
go install github.com/allisonhere/whatthedock/cmd/whatthedock@latest
```

To get the newest features before they're released (including Podman
support), build from `main`:

```bash
go install github.com/allisonhere/whatthedock/cmd/whatthedock@main
```

Run it:

```bash
whatthedock
```

Run the demo if you do not have Docker handy. It uses an in-memory Docker
provider. Compose deployment, host power, shell access, and switching to real
systems are disabled.

```bash
whatthedock --demo
```

## Finding Things

There are two search helpers:

- Press `Ctrl+K` for the command palette. Type to search, use the arrow
  keys or `Page Up` and `Page Down` to browse, and press `Enter` to run the
  highlighted command.
- Press `?` for Help. Use `↑` and `↓` to choose a category and `→` or
  `Enter` to focus its shortcuts. Use `←` to return to the categories.
  Press `/` to search across categories. `Enter` keeps the results and
  `Esc` clears a search before closing Help.

That is usually faster than remembering every key.

## Main Keys

| Key | What it does |
|---|---|
| `j` / `k` or `Up` / `Down` | Move around |
| `Tab` / `Shift+Tab` | Move between panes |
| `Left` / `Right` | Move between panes |
| `Enter` | Open/select the focused item |
| `Space` | Expand/collapse a stack row; mark/unmark a container row; pause/resume logs in Logs |
| `/` | Filter containers and stacks. With Logs focused, filter log lines. |
| `Esc` | Clear marks, then a container or log filter |
| `r` | Refresh Docker state |
| `s` | Start/stop the selected container, the whole stack on a stack row, or every marked container |
| `Alt+r` | Restart the selected container, stack, or marked containers |
| `Alt+p` | Pause or unpause the selected container, stack, or marked containers (Kill is in `Ctrl+K`) |
| `n` | Create a container or Compose service |
| `t` | Deploy from a template (opens the create form prefilled) |
| `E` | Docker activity: recent container events since launch |
| `m` | Edit the selected service; on a stack row, edit the whole stack |
| `C` | Clone the selected container/service |
| `y` | Yank the selected container's configuration (Container Clipboard) |
| `P` | Paste the yanked container onto the current host |
| `D` | Delete the selected container/service; on a stack row, delete the whole stack |
| `u` | Replicate with the existing pull-and-recreate flow; on a stack row, pull and recreate the whole stack |
| `U` | Open Docker Image Updates to review and deploy an exact digest |
| `I` | Ignore or unignore image updates for the selected container, removing its update indicator |
| `O` | Turn automatic image updates on or off for the selected container (see [Watch](#alerts-and-automatic-updates)) |
| `e` | Open a shell in the selected running container |
| `F` | Browse the selected container's files next to this machine's (see [Files](#files)) |
| `V` | Scan the selected container's image for known vulnerabilities (see [Vulnerabilities](#vulnerabilities)) |
| `c` | Copy selected details |
| `o` | Open a selected port, mount, or Compose path |
| `q` / `Ctrl+C` | Quit |

### Stacks and multiple containers

On a stack row, `s`, `Alt+r` and `Alt+p` act on every container in the stack,
and `u` pulls the latest images and recreates the services that changed
(`docker compose pull`, then `up -d`, after a confirm).

To act on any set of containers, press `Space` on each container row to mark
it (a `✓` appears), then press `s`, `Alt+r` or `Alt+p`, or pick Kill from
`Ctrl+K`. Marks win over the cursor: while anything is marked, these keys act
on the marked containers wherever the cursor is. `Esc` clears the marks; they
are also cleared when you switch systems.

For a group, start/stop stops whatever is running, or starts everything if
nothing is. Pause pauses the running ones, or unpauses them if they are all
paused. One failure doesn't stop the rest; the status line names each
container that failed. Containers are handled one at a time in the stack's
order; Compose `depends_on` order isn't applied.

## Logs, Problems, And Stats

| Key | What it does |
|---|---|
| `l` | Show logs; on a stack row, the merged logs of all its services |
| `L` | Expand logs across most of the screen |
| `e` / `w` / `i` / `a` in Logs | Show errors, warnings, info, or all log lines |
| `f` / `End` in Logs | Jump to the end and follow live output |
| `Home` / `PgUp` / `PgDn` in Logs | Move through log history |
| `c` in Logs | Copy all currently visible (filtered) log lines to the clipboard |
| `Esc` in Logs | Clear the active log filter |
| `p` | Show problems |
| `a` in Problems | Ask the configured AI provider to analyze the selected problem |
| `g` | Show stats graphs |

AI analysis is opt-in. It only runs when you press `a` in Problems, and only
after you configure a provider in Settings.

## Create And Edit

Press `n` to create something new. Press `m` to edit what is selected.

Useful keys in the create/edit form:

| Key | What it does |
|---|---|
| `[` / `]` | Switch between standalone, Compose service, and Compose stack modes |
| `Up` / `Down` / `Tab` | Move between fields |
| `h` / `l` or `Left` / `Right` | Change choices or move the cursor in text fields |
| `Enter` | Move to the next field; on the Compose file field, browse |
| `Ctrl+O` | Browse for a Compose file |
| `Ctrl+Y` | Edit the Compose YAML directly |
| `Ctrl+P` | Open the small create/edit Compose catalog picker |
| `Ctrl+S` | Validate or save changes |
| `Ctrl+Enter` / `Alt+Enter` | Show the final confirmation |
| `Esc` / `q` | Cancel/close |

Compose support is practical, not magical:

- A single-service Compose file can be edited as a service.
- A multi-service Compose file is treated as a stack.
- Editing a stack row edits the whole Compose file.
- Editing one service in a stack asks whether you mean that service or the
  whole stack.
- Local and SSH systems both work for Compose reads, writes, and `docker compose`
  runs against the selected Docker endpoint.
- Edit, delete, and pull operations preserve the recorded order of multi-file
  Compose projects. The service form loads the merged configuration and writes
  field edits to a WhatTheDock override. Replacing inherited lists requires
  Compose support for `!override`.

### Safe applies and recovery

Writing to a Compose file is treated as something you may want to undo:

- Before every apply, WhatTheDock snapshots the target file to a timestamped
  sibling (`compose.yaml.whatthedock-YYYYMMDD-HHMMSS.bak`) and keeps the newest
  ten.
- The confirmation screen shows a real diff of the file that will be written —
  the added and removed lines exactly as the merge will produce them — not just
  a generated preview.
- Only the fields you actually changed are merged in. Keys the form doesn't
  manage (`build`, `container_name`, `network_mode`, depends-on, comments, ...)
  are left untouched. An environment variable without a value, inherited from
  the host, is shown as just its name.
- `Restore last compose backup` (from `Ctrl+K`) puts the newest backup back,
  snapshotting the current file first so the restore is itself reversible. Run
  `u` (Replicate) afterwards to bring the running service up to match. Works on
  local and SSH systems. For a deployed image, use
  [Image Updates History](docs/image-updates.md#review-deployment-and-rollback).
- `whatthedock doctor` (see below) also flags any Compose file that is missing
  unmanaged keys its last backup still had.

## Compose Catalog

The Compose catalog is a library of Compose files.

Use it when you want to keep a Compose file around, edit it safely, add notes,
or later make it live on a local or remote Docker host.

Open it from the command palette:

```text
Ctrl+K -> Curate Compose files
```

Catalog keys:

| Key | What it does |
|---|---|
| `Tab` | Switch between Library, Live, and Unused views |
| `j` / `k` | Move selection |
| `f` | Filter entries |
| `A` | Add a draft from a URL or path |
| `G` | Clone a Git repository and add one of its Compose files as a draft |
| `U` | Sync an entry imported from Git: re-fetch the file, show the diff, apply on `y` |
| `B` | Browse for a Compose file and add it as a draft |
| `N` | Start a blank draft |
| `Enter` / `l` | Preview an entry |
| `e` | Edit an entry |
| `c` | Create a runnable draft from a live stack |
| `S` | Save a live stack as a draft |
| `M` / `p` | Make the selected entry live |
| `s` | Change status: draft, live, or archived |
| `m` | Toggle missing/unused review |
| `n` / `t` | Edit note or tags |
| `a` | Archive or unarchive |
| `D` | Delete the catalog entry |

Notes are saved in catalog metadata and mirrored into a WhatTheDock comment
block at the top of the Compose file. That way the note travels with the YAML
instead of only living in the app.

Make Live asks for a destination path, shows conflicts, writes the Compose file
to the active local or SSH system, then runs `docker compose up -d`.

## Other Curators

Open these from `Ctrl+K`:

- `Curate Docker images`
- `Curate Docker networks`
- `Curate Docker volumes`

The keys are the same in each one:

| Key | What it does |
|---|---|
| `j` / `k` | Move through the list |
| `Space` | Select a removable item |
| `r` | Reload |
| `d` | Delete selected items |
| `y` / `Enter` | Confirm deletion |
| `n` / `Esc` | Cancel |

In-use items are shown, but they cannot be selected for removal. Long lists
scroll with the selection and show the visible row range. Confirmation and
result messages stay visible while you navigate.

In **Curate Docker images**, `Enter` on an image opens the create form for a
plain Docker container, prefilled with that image and a name suggested from it
(for example `forgejo` from `codeberg.org/forgejo/forgejo`). An image with no
tag can't be run this way. The curator's other keys (`Space`, `d`) only select
and delete, so `Esc` closes it without changing anything.

`p` pulls an image, with live per-layer progress. Type a bare repository
(`nginx`, `linuxserver/radarr`) to list its tags from the registry and pick one,
or `repo:tag` to pull directly. Registries using the standard v2 token (Bearer)
or Basic authentication are supported. For a private image press `Ctrl+L` at the prompt
to save a username and password for that registry in your OS keychain; it is used
for tag listing and for Docker API pulls through the local socket or named pipe.
Leave both fields empty to remove the login. On an SSH system, Docker pulls
use the remote account's Docker credentials. See the
[registry credential guide](docs/image-updates.md#registry-access) for how
Image Updates resolves credentials.

`i` shows the highlighted image's size, creation time, and layer history (the
Dockerfile step behind each layer). For images, `a` selects unused images
eligible for deletion. Images held for rollback show **RETAINED** and stay
out of the selection. Press `d` to review the deletion.

In **Curate Docker networks** and **Curate Docker volumes**, `N` creates one. A
network can optionally take a subnet (CIDR) and a gateway inside it; the default
is Docker's bridge driver. Volumes use the local driver.

## Limits And Restart Policy

In the Inspector, `Enter` on **Restart** opens a picker for the restart policy
(`no`, `always`, `unless-stopped`, `on-failure`). `Enter` on **CPU** or **Memory**
under Limits edits the limit of a running container in place: cores for CPU
(`0.5`, `2`), `512m`/`1g`/bytes for memory. No recreate needed. `0` asks Docker to
remove the limit, but Docker can ignore that for a running container; WhatTheDock
checks the container afterwards and tells you if the old value is still in place
(use Edit, `m`, to recreate it without a limit).

## Templates

Press `t` (or `Ctrl+K` → *Deploy from template*) to pick a ready-made container:
Nginx, PostgreSQL, MariaDB, Redis, MinIO, Grafana, Prometheus, Uptime Kuma,
Vaultwarden, Jellyfin, Adminer, Whoami. Type to filter, `Enter` to open the
normal create form prefilled with the template's image, ports, volumes and
environment. Nothing is created until you confirm that form, so every field can
still be changed. Secrets (database passwords and the like) are always left
blank for you to fill in.

Add your own by putting a `templates.json` next to your settings file, in
Portainer's template format (version 2: `{"templates": [...]}`), so an existing
Portainer list can be reused. Container templates are used; stack templates and
Windows-only entries are skipped, and the picker says how many.

## Docker Activity

`E` shows the Docker events WhatTheDock has seen since it started, newest first
(start, stop, die, restart, health changes; `exec` noise is left out), with the
container's name. `c` copies the list. It is kept in memory only and cleared
when you switch systems.

## Git-imported Compose files

A catalog entry added with `G` remembers its repository and file. Select it and
press `U` to fetch the latest copy: you get a diff of what changed, and `y`
replaces the entry's file (its note and tags are kept; any local edits to the
file are replaced, and it goes back to draft). Updates are manual; nothing polls
the repository.

## Shut Down / Reboot Host

Open from `Ctrl+K`:

- `Shut down host machine`
- `Reboot host machine`

Both gracefully stop every running container on the current host first,
then run the actual OS-level shutdown/reboot — locally or over SSH,
matching whatever system you're currently connected to. An itemized
confirm screen lists exactly which containers will be stopped before
anything happens.

Confirmation is deliberately not a single keypress. Because the same actions
are reachable from the command palette, the confirm screen requires you to
type the host's own name before the action is armed, so a mis-highlighted row
can't power off a machine by accident. `Esc` cancels.

The OS command runs non-interactively (`sudo -n ...`) so it never hangs
waiting for a password on a terminal that isn't there. If the host needs
one, WhatTheDock asks for it in-app — a masked prompt, never a terminal
handoff — and retries with it piped to `sudo -S`. Wrong password just
reopens the prompt; `Esc` always cancels. If you'd rather never be asked,
configure passwordless `sudo` for `shutdown` on the host once and this
never comes up again.

Not available in demo mode — there's no real host behind it.

## Systems

Press `S` to manage Docker systems.

You can:

- switch between systems
- see each system's status (up/down, round trip) and its container, stack
  and image counts
- test a connection
- add a local or SSH system
- edit a system
- delete an inactive system

System keys:

| Key | What it does |
|---|---|
| `Enter` | Switch to the selected system and close the overlay |
| `t` | Test the selected system |
| `r` | Refresh every system's status and counts |
| `a` | Add a system |
| `e` | Edit a system |
| `d` | Delete an inactive system |
| `Ctrl+S` while editing | Save |
| `Esc` | Cancel/close |

Every system is checked when the overlay opens. Password-login SSH systems
aren't checked in the background; press `t` to test them.

Each system takes two rows: its name and address, then its status. The
selected system is highlighted across both rows. `Enter` closes the overlay
once the switch connects, or straight away if you picked the system you're
already on. If the switch fails, the overlay stays open with the error so you
can pick another. Selecting a password-login SSH system always re-opens its
password prompt, since its tunnel may have dropped.

Supported system types:

- `local`: Docker on this machine, using normal Docker defaults unless you set
  a host. Set the host to `podman` to use the local Podman API socket.
- `ssh`: a tunnel to a remote Docker socket.

Podman works through its Docker-compatible API. See the
[Podman guide](docs/podman.md) for socket setup and Compose requirements.

SSH auth modes:

- `config/agent`: use your normal SSH config, keys, and agent.
- `keychain`: store the SSH password in the OS keychain. WhatTheDock verifies
  the server against a supported key in `~/.ssh/known_hosts`. An additional
  `ssh-mldsa44-ed25519` host key can coexist with a supported key such as
  `ssh-ed25519`.
- `password prompt`: authenticate interactively when establishing the tunnel.
  Compose and other remote commands reuse that authenticated SSH connection.
  Select the system again to reconnect if the connection has expired.

To add one: install Docker on the remote host and confirm your user can reach
its socket there (`ssh user@host docker ps`), then give the system a name and
the SSH host (either `user@host` or a host alias from `~/.ssh/config`).
WhatTheDock opens a local unix socket and forwards the remote Docker socket
over SSH, so nothing Docker-related needs to listen on the network. By default
the local socket is in a private `whatthedock/tunnels` folder in
`$XDG_RUNTIME_DIR`, or in your cache folder. Key-based
auth (or an agent) is the smoothest choice; if you use a password, the
`keychain` mode keeps it in the OS keychain rather than `settings.json`.

Image Updates uses the SSH account's Docker configuration and credential
helpers for remote systems. The machine running WhatTheDock must be able to
reach the registry over HTTPS. The remote Docker daemon downloads any layers
needed for deployment.

Settings live in your platform config directory. On Linux that is usually:

```text
~/.config/whatthedock/settings.json
```

## Files

![NEW](https://img.shields.io/badge/NEW-e5484d?style=flat-square)

`F` on a container (or `Ctrl+K` → *Browse container files*) opens a two-pane
file browser: **this machine** on the left, the **container** on the right. On
an SSH system "this machine" is still the computer running WhatTheDock; files
travel through the same Docker connection.

| Key | What it does |
|---|---|
| `Tab` / `←` `→` | Switch panes |
| `Enter`, `l` / `Backspace`, `h` | Open a folder (Enter on a file views it) / go up |
| `Space`, `a`, `Esc` | Select, select all, clear the selection |
| `c` / `m` | Copy / move the selection (or the item under the cursor) to the other pane's folder |
| `y` / `x` / `p` | Copy / cut, then paste into the current folder, on either side |
| `F2` | Rename |
| `P` / `O` | Change permissions (octal, e.g. `644`) / owner (`user:group`). `Tab` in the prompt also applies it to everything inside a folder |
| `n` / `N` | New folder / new empty file |
| `Delete` | Delete, after a confirm listing what goes |
| `v` / `e` | View a text file (up to 1 MB) / edit it in `$VISUAL`, `$EDITOR` or `vi` |
| `/`, `s`, `S`, `.` | Filter, change sort (name, size, modified), reverse, show hidden files |
| `~` / `:` | Jump home / type a path |
| `r` | Reload both panes |
| `q` / `Esc` | Close |

When a name is already taken at the destination you choose **replace**, **keep
both** (the copy is named `name copy.ext`) or **skip**; Shift applies the choice
to every remaining conflict. Replace removes the existing item once the new copy
is complete, so there must be room for both, and a folder is replaced rather
than merged; on a container that can't delete, the copy is written over it
instead (files overwritten, folders merged). Long
transfers show progress in the status bar and `Esc` cancels them.

Editing a container file copies it to a temp file, opens your editor, and writes
it back only if you changed it. If the file changed in the container while you
were editing, you're asked before it's overwritten. The written file keeps its
owner and permissions.

When a pane is wide enough, each row shows its permissions and owner, like
`ls -l` (`rw-r--r--  abc:abc`). Owners on this machine can't be changed from the
browser, since that needs root.

**Who owns uploaded files** is a setting (Settings → Files → Upload owner):

- **folder owner** (default): the owner of the folder they land in. This is
  what most images need: an app running as its own user (linuxserver images'
  `PUID`, for example) can read and change what you upload into its folders.
- **container user**: the user the image is configured to run as. Many images
  are configured as root and switch user later, so this is often root.
- **root**: root, like `docker cp`.

Permission bits are always kept from the source.

**Permission denied.** Renames, moves, deletes and permission changes run as the
container's own user. If that user isn't allowed (a root-owned file in a
container running as user 1000), you're asked whether to run it again as root.
It is never done without asking; for a multi-item copy or move it resumes at the
item that failed.

How it reaches inside a container: copying in and out, viewing and editing go
through Docker's copy API, which works for any container, running or stopped.
Listing, renaming, moving and deleting run the container's own `find`, `stat`,
`mv` and `rm`, passed as arguments, never through a shell. A container without
them (a distroless image) or a stopped container is listed from an archive and
can't rename, move or delete; the pane footer says why. Text shown in the viewer has
control characters replaced, so a file can't send escape codes to your
terminal, and archives unpacked on this machine can't write outside the target
folder.

In `--demo`, each container has an in-memory filesystem to try this on.

## Vulnerabilities

![NEW](https://img.shields.io/badge/NEW-e5484d?style=flat-square)

`V` on a container scans its image for known vulnerabilities and lists what it
finds, most severe first: the vulnerability ID, the package, the installed
version and the version that fixes it. `Tab` narrows it to critical, high+ or
medium+, `f` shows only findings with a fix, `/` searches, `Enter` shows the
advisory text, `o` opens the advisory and `c` copies the ID. `i` ignores a
vulnerability ID everywhere (or stops ignoring it); `h` shows ignored ones.

Scanning uses [Trivy](https://trivy.dev), a free open-source scanner you
install yourself (`brew install trivy`, `pacman -S trivy`, or
[the other ways](https://trivy.dev/latest/getting-started/installation/)). If
it isn't installed, `V` says how to get it. Trivy downloads its vulnerability
database the first time (about 150 MB) and keeps it up to date; scans then take
a second or two. Everything runs on this machine. Images are read straight
from Docker or Podman, and nothing is uploaded.

While a scan runs, the panel shows its steps: downloading the database (with a
progress bar and megabytes), reading the image's layers, and checking its
packages. The current step spins, and the panel shows how long it has taken
and which image of the queue it's on. A rescan shows the same in one line
above the findings, and the Inspector shows the step too.

- **Results are kept by image.** Containers sharing an image are scanned once,
  and a report is reused until Trivy's database changes. The Inspector shows
  the counts, and the container tree marks images with critical (red `▲`) or
  high (amber `▲`) findings. The Dashboard's Fleet card counts them too.
- **Every image at once.** `Ctrl+K` → *Vulnerability overview* lists every
  image on the system with its counts, worst first; `a` scans them all, one at
  a time in the background. Settings → Security → Scan automatically does
  this for each new image.
- **SSH systems.** The image is fetched straight from its registry by digest
  (using your saved registry logins), so it doesn't cross the SSH link. Images
  that aren't in a registry are streamed through the tunnel instead.
- **Before you update.** In Image Updates, `V` scans the exact digest an
  available update would deploy and compares it with the running image:
  *fixes 2 critical · 5 high*, or what it would add. The comparison also shows
  on the deploy review screen.
- **Alerts.** With Settings → Security → Security alerts set to *critical* or
  *high*, `whatthedock watch` rescans running images daily and notifies you
  about new findings at that level, once each.
- **Safer automatic updates.** Turn on Settings → Security → *Hold auto-updates
  that introduce critical vulnerabilities* (off by default), and `watch`
  scans each automatic update's exact digest before deploying it. An update
  that adds a critical finding, or that can't be scanned, is held: the
  running container is left alone, and Image Updates shows why, with `u` to
  review and deploy it anyway. [How the policy decides](docs/watch.md#hold-updates-that-introduce-critical-vulnerabilities).

In `--demo`, scans return made-up findings (IDs start with `DEMO-`) so you can
try this without Trivy.

## Container Clipboard

Yank a container's configuration on one Docker host, switch hosts, paste it
on another — the vim-flavored `y` / `P` workflow:

```text
select container
y
switch host
P
review conflicts
deploy
```

`y` captures a container's full configuration (image, command, entrypoint,
env, ports, mounts, networks, restart policy, healthcheck, resource limits,
and more) into an in-session clipboard — shown as `[YANK: name]` in the
status bar. It persists while you switch between systems, and keeps a
short history of your last few yanks.

`P` checks the yanked container against whatever host you're currently on
— name/port collisions, whether the image needs pulling, whether a network
needs creating, bind-mount paths that don't exist there, secret-like env
vars — and shows a review screen before anything happens:

| Key | What it does |
|---|---|
| `Enter` | Open the paste for editing (name, ports, mounts, env, networks) before deploying |
| `d` | Deploy as-is (refused if there's a blocking conflict, e.g. a name collision) |
| `t` | Redirect any missing bind-mount source(s) to a placeholder directory, so a deploy isn't blocked on them |
| `Esc` | Cancel — the clipboard item is kept, so you can try again |

This is a **configuration clone, not a data migration**: named volumes are
created if needed, but volume and bind-mount *contents* are never copied
between hosts, and the source container is never touched. Env vars that
look like secrets (passwords, tokens, keys, ...) are flagged and their
values are never shown in the review screen.

A bind mount whose source directory doesn't exist on the destination is a
blocking conflict by default — Docker refuses to create a container with a
missing bind source. Press `t` to redirect it instead: WhatTheDock creates
an empty placeholder directory under
`~/.local/share/whatthedock/paste-placeholders/<container>/<mount>` on the
destination, points the mount at it so the deploy can proceed, and records
the *original* path as a label on the created container
(`com.whatthedock.paste.original-bind-source:<path-in-container>`) — visible
later via `docker inspect` or the Inspector, not just a one-time message.
The placeholder is empty: no data is migrated into it, and the confirm
screen says so again right before you deploy.

## Settings

Open Settings with `,` or `Ctrl+,`.

Settings has a section list on the left and the section's rows on the right.
`j` / `k` switch sections, `Enter` or `l` moves into the rows, `h` / `l` change a
value, and `Esc` steps back out (then closes).

Settings include:

- theme and graph style
- refresh interval
- default activity pane
- whether to start in Dashboard
- who owns files the file browser copies into a container
- vulnerability scanning: on or off, automatic scans of new images, hiding
  unfixed findings, ignored IDs, `watch` alert level, and holding automatic
  updates that introduce critical vulnerabilities
- editor mode
- AI provider/model/API key/base URL
- app activity log options
- an **About** section: **About WhatTheDock** opens the About screen, and **View
  changelog** shows what changed in each release (bundled into the app; `j` / `k`
  scroll). `Esc` returns to Settings from both
- Docker image update checks, registry and health timeouts, ignore rules, and retention
- signed application update checks

Press `Ctrl+S` to save.

A stored key is only used with the provider (for a custom provider, the host)
it was entered for. If you export a provider's normal API key environment
variable, that wins over a stored key:

- `ANTHROPIC_API_KEY`
- `OPENAI_API_KEY`
- `GEMINI_API_KEY`

## Dashboard

Press `d` for the Dashboard.

It shows a quick view of the host, running containers, CPU, memory, network
activity, and problems.

- **Cards.** Four cards across the top show fleet CPU, memory, network, and a
  status bar (running / restarting / stopped / dead / unhealthy). CPU and memory
  are measured against the host's capacity, each border is tinted by how hot
  that metric is, and the borders flash briefly on every refresh. On a small
  terminal the cards collapse to a one-line summary so the list keeps its rows.
- **List.** Each row has the container's uptime (`UP`), restart count (`RST`,
  fetched every 30 seconds, `↻N` when it has restarted), CPU and memory bars,
  and network trends. Rows are banded, hot rows are tinted, and the selected row
  is washed with the theme's accent. `UP` and `RST` appear when the row is wide
  enough.
- **Stacks.** `g` groups the list under a header per Compose stack, with each
  stack's running/stopped counts, summed CPU and memory, and a `⚠` for
  containers that need attention. Standalone containers come last.
- **Attention row.** The bottom row names the containers that need attention
  (dead, unhealthy, restarting, stopped), worst first. An update summary
  appears when updates are available. Click it or press `u` to open Image Updates.
- **Graph style.** The `←` / `→` keys cycle the Graph style, and every style
  changes the CPU, memory and network columns of the list: `gauge` is a thin
  bar and `bars` a chunky bar (both show the latest value); `wave` is a smoothed
  history that fades with age, `blocks` an unsmoothed history, and `braille` a
  high-resolution history.

| Key | What it does |
|---|---|
| `j` / `k` | Move through rows |
| `Enter` | Open the highlighted container |
| `s` | Sort by name, CPU, memory, or network (heaviest first); the highlight stays on its container |
| `g` | Group by Compose stack / back to a flat list |
| `p` | Jump to Problems |
| `u` | Open Docker Image Updates |
| `Esc` / `q` / `d` | Close Dashboard |

Mouse wheel and click work where the terminal supports them.

## Docker Image Updates

Press `U` (or `Ctrl+K` → **Open Docker image updates**) to check the current system
without pulling layers. Review OCI metadata, select one or more available
updates, and approve the exact image digest before deployment. History shows
the result and lets you restore a retained image when recovery is available.
To deploy, select with `Space`, press `u` to review, and press `y` to
confirm. From **History**, press `b` to review a rollback. Startup and
periodic registry checks are opt-in under **Settings → Image Updates**.

[Image update shortcuts, registry authentication, and rollback safety](docs/image-updates.md)

![Image Updates Center in the WhatTheDock demo](screenshots/image-updates.png)

<a id="updates"></a>

## Alerts And Automatic Updates

Run `whatthedock watch` in the background and WhatTheDock keeps an eye on
your hosts when the app is closed:

- a phone or desktop alert when a container crashes (with its exit code),
  goes unhealthy, gets stuck in a restart loop, or a host drops off the
  network;
- one heads-up per new image version, not a nag every check;
- **automatic updates** for the containers you pick with `O`, deployed
  through the same verified path as Image Updates: the exact checked
  digest, a health check afterwards, automatic rollback on failure;
- optionally, a daily [vulnerability](#vulnerabilities) rescan of running
  images, with an alert for new critical (or high) findings;
- optionally, holding an automatic update whose image would introduce a
  critical vulnerability, or that can't be scanned.

Alerts go to [ntfy](https://ntfy.sh), any webhook (Gotify, Discord, Slack,
Mattermost), or desktop notifications. Set them up in Settings →
**Notifications** and press **Send test notification**. Then make it a
service:

```bash
whatthedock install-service
systemctl --user enable --now whatthedock-watch
```

See the [watch guide](docs/watch.md) for details.

## Application Updates

**Settings → Maintenance → Check for update** checks GitHub for a new
WhatTheDock release.

When an update is available, it asks before installing. If you say yes, it
downloads the matching release asset, verifies its signature, replaces the
running binary, and restarts.

The release signing key is baked into the app. Unsigned or invalid updates are
rejected.

Because the verifying key lives in the binary you are already running,
rotating the release signing key needs one manual reinstall (for example with
the install command above). An old binary cannot verify a release signed with
the new key, so it refuses the very update that would move you onto it; after
that one-time reinstall, self-updates resume. The release tool checks that the
configured signing key matches the baked verifier before it will run.

## Diagnostics

```bash
whatthedock doctor
```

`doctor` prints a read-only health report: app environment and config, Docker
connectivity for the active system, config/log file permissions, remote system
config and tunnel sockets, and every Compose file WhatTheDock has backed up
(flagging one that has lost keys its last backup still had). It never changes
anything — no tunnels started, no files written, no credentials read beyond a
yes/no "is one stored" check.

Add `--json` for machine-readable output. Exit codes are `0` (clean), `1`
(warnings), and `2` (failures).

## Support

WhatTheDock is free and built and maintained by one person. If it saves you
time, you can [sponsor it on GitHub](https://github.com/sponsors/allisonhere),
one-time or monthly. Starring the repo and reporting bugs in
[issues](https://github.com/allisonhere/whatthedock/issues) help too.

## Development

Run the normal checks:

```bash
make check
```

That runs:

- `gofmt -l .`
- `go test ./...`
- `go test -race ./...`
- `go vet ./...`
- `go build -buildvcs=false ./...`

Run locally from source:

```bash
go run -buildvcs=false ./cmd/whatthedock
```

Run the demo from source:

```bash
./start.sh --demo
```

The launcher runs the current checkout. Use `./start.sh` for your configured
Docker system, or run `go run -buildvcs=false ./cmd/whatthedock --demo`
directly.

Build a binary:

```bash
go build -buildvcs=false -o whatthedock ./cmd/whatthedock
./whatthedock
```

Print the version:

```bash
whatthedock --version
```

More detail:

- [Container and Compose creation workflow](docs/creation.md)
- [Engineering handoff](docs/handoff.md)
- [Docker image update architecture and opt-in integration test](docs/image-updates.md#implementation-and-tests)

## Release

The release helper is a small TUI:

```bash
go run ./cmd/release
```

It shows the branch, latest tag, commit log, and diff since the last tag. It can
build, sign, tag, push the tag, and create the GitHub release.

Use a dry run first:

```bash
go run ./cmd/release -dry-run
```

Release binaries are signed with an ed25519 signature. Generate the signing key
once with:

```bash
go run ./cmd/release -genkey
```

Keep the private key in `WHATTHEDOCK_SIGNING_KEY`, or save it to the
gitignored `.whatthedock-signing-key` so you don't have to export it each time
(the environment variable wins if both are set). Do not commit it.

The release tool refuses to run when the configured key doesn't match the
public key baked into `internal/update/verify.go`, since a release signed that
way would be rejected by every installed app. Update the two together when
rotating.

## What It Uses TideUI For

WhatTheDock uses [TideUI](https://github.com/allisonhere/tideui) for the shared
terminal UI pieces: panes, borders, rows, overlays, themes, and status bars.

Docker behavior, Compose behavior, settings, actions, and app state live here in
WhatTheDock.

![TIDE logo](images/TIDE-small.png)