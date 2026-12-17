# Podman

WhatTheDock talks to Podman through its Docker-compatible API socket, so
nothing about the app changes: browsing, logs, stats, events, exec, creation,
Compose, and Image Updates (including rollback) all use the same code paths
as Docker.

Tested with rootless Podman 6.2.1. Podman 4.4 or newer is expected to work.

## Local Podman

1. Start the API socket (rootless):

   ```sh
   systemctl --user enable --now podman.socket
   ```

   For rootful Podman use `sudo systemctl enable --now podman.socket`; your
   user then needs read/write access to `/run/podman/podman.sock`.

   That's it if Docker isn't running: with no `DOCKER_HOST` set and no
   answering Docker socket, the default local system connects to Podman on
   its own, and `S` shows it as `podman (…, detected)`. When Docker is
   running too, Docker wins; use step 2 to pick Podman explicitly.

2. To choose Podman explicitly, press `S`, add a `local` system, and set **Docker host** to:

   ```text
   podman
   ```

   `podman` is a shorthand. WhatTheDock uses the first socket that accepts a connection
   out of `$XDG_RUNTIME_DIR/podman/podman.sock`,
   `/run/user/<uid>/podman/podman.sock`, and `/run/podman/podman.sock`. You
   can also enter an explicit URI such as
   `unix:///run/user/1000/podman/podman.sock`.

3. Run `whatthedock doctor`. The Docker section should report a server
   version like `Podman 6.2.1 (API 1.44)`. If the socket isn't running, the
   failure names the `systemctl` command that fixes it.

## Remote Podman over SSH

Add an `ssh` system and set **Remote socket** to the remote user's Podman
socket, for example `/run/user/1000/podman/podman.sock` (check with
`ssh host 'podman info --format {{.Host.RemoteSocket.Path}}'`). The socket
must be enabled on the remote host as above, and the remote user needs
`loginctl enable-linger` so the user socket survives logout.

SSH login uses your `ssh` client and `~/.ssh/config` (with **Auth** set to
`config/agent`), so a `Host` entry's `IdentityFile`, `User` and `Port` apply.
If the tunnel comes up but the remote socket refuses the connection, test the
system with `t` in Systems: it looks on the host for Docker and Podman sockets
and names the one to set as **Remote socket**.

## Compose

Compose features run the `docker compose` CLI (v2) against the Podman
socket; WhatTheDock passes the socket address to every subprocess for you.
Install the Docker CLI and Compose plugin alongside Podman.

`podman-compose` is not supported: it doesn't write the
`com.docker.compose.*` labels that WhatTheDock uses to find projects,
services, and their compose files.

## Known limits

- The CPU percentage reads 0 until the second stats sample, same as Docker.
  Rootless Podman on cgroup v1 may not report CPU or memory at all.
- Pods are a Podman-only concept with no Docker API representation. Their
  containers show up individually.
- Remote Podman over SSH is untested.
