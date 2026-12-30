# Watch: alerts and automatic updates

`whatthedock watch` runs without the TUI. It follows every Docker or Podman
system you've configured and:

- **alerts you about problems**: a container that stops unexpectedly (with
  its exit code, and a note if it ran out of memory), becomes unhealthy, or
  is restart-looping (3 crashes in 10 minutes), plus a system becoming
  unreachable and coming back;
- **tells you about new image updates**, once per new version, so a
  container you haven't updated doesn't nag you every check;
- **deploys updates automatically** for containers you opt in, through the
  same verified path as the Image Updates screen: the exact digest it
  checked, a health check afterwards, automatic rollback on failure, and the
  previous image kept for manual rollback from History.

It uses the same `settings.json` as the app and re-reads it on every check,
so changes you make in the TUI apply without restarting the service.

## Set up notifications

Open Settings (`,`) → **Notifications** and set one or more channels:

| Setting | What to enter |
|---|---|
| ntfy topic URL | A full topic URL, for example `https://ntfy.sh/your-private-topic` or your own server. Install the ntfy app and subscribe to the same topic. |
| ntfy token | Optional, for protected topics. |
| Webhook URL | Receives a JSON POST. The payload has `title`, `message`, and `priority` (Gotify), `text` (Slack, Mattermost), `content` (Discord), plus `kind` and `tags` for anything custom. |
| Desktop notifications | Shows alerts with `notify-send` on the machine running watch. |

Choose **Send test notification** to check the values before you save them.
**Notify on problems / updates / auto-updates** turn each kind of alert on or
off.

## Opt containers into automatic updates

Select a container and press `O`, in the main view or in Image Updates. You
can also use `Ctrl+K` → **Turn automatic image updates on or off**. For a
Compose service, `O` covers every replica. The list lives in Settings →
Image Updates → **Auto-update containers**.

Containers you've ignored with `I` are never updated. Automatic updates use
your Image Updates settings: check interval (default 30 minutes), health
timeout, auto rollback, and rollback retention.

### Hold updates that introduce critical vulnerabilities

Settings → Security → **Hold auto-updates that introduce critical
vulnerabilities** is off by default. Turn it on, and before each automatic
update `watch` scans two images with [Trivy](https://trivy.dev): the running
image, and the exact candidate digest it would deploy, pulled from the
registry. It compares them finding by finding (the same vulnerability in the
same package). The update is **held** when the candidate:

- has a critical finding the running image doesn't have, or
- has a finding the running image has at a lower severity that is now
  critical.

Findings the update fixes don't offset these: fixing five low-severity
findings doesn't make up for one new critical one. A critical finding that's
in both images doesn't hold the update. Ignored IDs (Settings → Security)
are left out; findings with no fix still count.

The update is also held, with the reason **Scan unavailable: …**, when
Trivy isn't installed, scanning is turned off, a scan fails, or the exact
candidate digest isn't known.

A held update never reaches the deployment step: nothing is pulled, stopped
or recreated, and the running container is left alone. `watch` records the
hold in the update history and sends one notification (an auto-update alert)
per hold. It checks again on every cycle, so a temporary failure such as a
registry outage or a missing login recovers on its own. An update that passes
goes through the normal path: exact digest, health check, and rollback on
failure.

In Image Updates, a held row's status reads **Held · new critical** or
**Held · scan unavailable**. `Enter` shows the host, the container or Compose
service, the candidate digest, the reason, and the IDs and packages of the
new critical findings. `u` opens the usual deploy review, which repeats the
hold reason; `y` deploys anyway, for that run only. History lists each hold
with its reason.

Reports are kept in the same cache as the TUI's scans, and reused while
Trivy's database hasn't changed. Both sides of a comparison always come from
the same database: if one report is older, that image is scanned again.

## Run it as a service (Linux)

```sh
whatthedock install-service
systemctl --user daemon-reload
systemctl --user enable --now whatthedock-watch
loginctl enable-linger "$USER"   # keep it running while you're logged out
journalctl --user -u whatthedock-watch -f
```

`install-service` writes `~/.config/systemd/user/whatthedock-watch.service`
pointing at the binary you ran it from. Run it again after moving the
binary, or if you installed the service with version 0.1.45 or older, followed
by `systemctl --user daemon-reload`.

Stopping the service while it replaces a container waits until that is finished
or undone. This can take several minutes; the service allows up to 30.

To try it in a terminal first, run `whatthedock watch`. Use
`whatthedock watch -system nas,local` to limit it to some systems (by ID or
name).

## What it watches

- Every configured system. SSH systems that use the **password prompt**
  auth mode are skipped, because nobody is there to type the password. Use
  config/agent or keychain auth for systems you want watched.
- Image checks start a minute after connecting, then run at the configured
  interval.
- A container that you, Compose, or a restart stops is not reported. Exit
  codes 130, 137, and 143 (stop signals) count as requested stops, unless
  the kernel killed the container for running out of memory. Exit code 0 is
  a clean exit, but it still counts toward restart-loop detection.
- Each kind of alert is sent at most once an hour per container.
- Which update versions you've already been told about is kept in
  `watch-state.json` next to `settings.json`.
- **Vulnerability alerts** are off until you set Settings → Security →
  Security alerts to *critical* or *high*. Running images are then scanned
  with [Trivy](https://trivy.dev) a few minutes after connecting, and again
  once a report is a day old or Trivy's database has changed. One alert per
  round lists the new findings at that level by image. A finding is reported
  once; if it goes away and later returns, it's reported again. Ignored IDs
  are left out. Trivy must be on the PATH of the service (or in
  `~/.local/bin`).

On macOS, `install-service` isn't supported yet. Run `whatthedock watch`
under launchd or another service manager.
