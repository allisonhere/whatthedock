package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/systems"
	"github.com/allisonhere/whatthedock/internal/watch"
)

const watchServiceName = "whatthedock-watch.service"

// runWatchCommand is `whatthedock watch`: the headless notifier and
// auto-updater, meant to run as a systemd user service.
func runWatchCommand(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	only := fs.String("system", "", "comma-separated system IDs or names to watch (default: every system that can connect unattended)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	logger := log.New(stderr, "", log.LstdFlags)
	settingsPath, settings, err := loadSettings()
	if err != nil {
		logger.Printf("whatthedock watch: %v", err)
		return 1
	}
	selected, skipped := watchSystems(settings, *only)
	for _, name := range skipped {
		logger.Printf("skipping %s: password-prompt SSH can't connect unattended (use config/agent or keychain auth)", name)
	}
	if len(selected) == 0 {
		logger.Printf("whatthedock watch: no systems to watch")
		return 1
	}
	if !settings.Notifications.Configured() {
		logger.Printf("no notification channel is configured (Settings > Notifications); alerts are only logged")
	}
	names := make([]string, len(selected))
	for i, system := range selected {
		names[i] = system.Name
	}
	logger.Printf("watching %s", strings.Join(names, ", "))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	factory := systems.NewFactory()
	err = watch.Run(ctx, watch.Deps{
		SettingsPath: settingsPath,
		Connect: func(ctx context.Context, system config.System) (app.Provider, error) {
			return factory.Provider(ctx, system)
		},
		Log: logger.Printf,
	}, selected)
	if err != nil {
		logger.Printf("whatthedock watch: %v", err)
		return 1
	}
	return 0
}

// watchSystems picks the systems to watch: those named in only (by ID or
// name), or every configured system. Password-prompt SSH systems are
// returned in skipped.
func watchSystems(settings config.Settings, only string) (selected []config.System, skipped []string) {
	list := settings.Systems
	if len(list) == 0 {
		list = []config.System{config.DefaultSystem()}
	}
	wanted := map[string]bool{}
	for _, part := range strings.Split(only, ",") {
		if part = strings.TrimSpace(part); part != "" {
			wanted[part] = true
		}
	}
	for _, system := range list {
		if len(wanted) > 0 && !wanted[system.ID] && !wanted[system.Name] {
			continue
		}
		if !watch.Headless(system) {
			skipped = append(skipped, system.Name)
			continue
		}
		selected = append(selected, system)
	}
	return selected, skipped
}

// installServiceCommand writes a systemd user unit that runs `watch`.
func installServiceCommand(stdout, stderr io.Writer) int {
	if runtime.GOOS != "linux" {
		fmt.Fprintln(stderr, "whatthedock install-service: only systemd (Linux) is supported; run `whatthedock watch` under your own service manager")
		return 1
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		fmt.Fprintf(stderr, "whatthedock install-service: %v\n", err)
		return 1
	}
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(stderr, "whatthedock install-service: %v\n", err)
			return 1
		}
		configHome = filepath.Join(home, ".config")
	}
	path, err := writeWatchService(configHome, exe)
	if err != nil {
		fmt.Fprintf(stderr, "whatthedock install-service: %v\n", err)
		return 1
	}
	if strings.Contains(exe, string(filepath.Separator)+"go-build") {
		fmt.Fprintln(stderr, "warning: this binary is a temporary `go run` build; install whatthedock and run install-service from the installed binary")
	}
	fmt.Fprintf(stdout, "Wrote %s\n\nStart it now and on every login:\n  systemctl --user daemon-reload\n  systemctl --user enable --now %s\n\nKeep it running while you're logged out:\n  loginctl enable-linger %s\n\nFollow its log:\n  journalctl --user -u %s -f\n", path, watchServiceName, os.Getenv("USER"), watchServiceName)
	return 0
}

func writeWatchService(configHome, exe string) (string, error) {
	dir := filepath.Join(configHome, "systemd", "user")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, watchServiceName)
	return path, os.WriteFile(path, []byte(watchServiceUnit(exe)), 0o644)
}

func watchServiceUnit(exe string) string {
	return fmt.Sprintf(`[Unit]
Description=WhatTheDock watch: container alerts and automatic image updates
Documentation=https://github.com/allisonhere/whatthedock/blob/main/docs/watch.md
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=%s watch
Restart=on-failure
RestartSec=30
# Stopping waits for an image replacement in progress to finish or be undone,
# and the docker compose or ssh process doing it must not be stopped meanwhile.
KillMode=mixed
TimeoutStopSec=%d

[Install]
WantedBy=default.target
`, systemdQuote(exe), int(watchStopTimeout.Seconds()))
}

// watchStopTimeout covers the longest replacement plus its recovery (4 minutes
// and the health timeout, at most 10 minutes, each) and closing notifications.
const watchStopTimeout = 30 * time.Minute

// systemdQuote quotes a path for ExecStart when it contains spaces.
func systemdQuote(path string) string {
	if !strings.ContainsAny(path, " \t\"\\") {
		return path
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path) + `"`
}
