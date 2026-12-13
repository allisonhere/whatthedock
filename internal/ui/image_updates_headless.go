package ui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/registry"
)

// This file is the image-update surface shared by the TUI and the headless
// `whatthedock watch` service, so both deploy through exactly the same
// verified path (Compose overrides, identity checks, rollback).

// ImageSystemKey identifies a Docker system for update history and locking.
func ImageSystemKey(provider app.Provider, system config.System) string {
	endpoint := system.DockerHost
	if live, ok := provider.(interface{ DockerEndpoint() string }); ok && system.Kind != "ssh" {
		endpoint = live.DockerEndpoint()
	}
	data := strings.Join([]string{system.Kind, string(provider.Host().ID), endpoint, system.SSHHost, system.SSHUser, system.SSHPort, system.RemoteSocket}, "\x00")
	return fmt.Sprintf("%s/%x", provider.Host().ID, sha256.Sum256([]byte(data)))
}

// ImageDeploymentBackend wraps provider with the Compose-aware deployment
// backend. ok is false when the provider can't deploy image updates.
func ImageDeploymentBackend(provider app.Provider, system config.System) (imageupdates.Backend, bool) {
	backend, ok := provider.(imageupdates.Backend)
	return imageDeploymentBackend{Backend: backend, provider: provider, system: system}, ok
}

// ImageUpdateStore is the on-disk deployment history next to settings.json.
func ImageUpdateStore(settingsPath string) imageupdates.Store {
	if settingsPath == "" {
		return imageupdates.Store{}
	}
	return imageupdates.Store{Directory: filepath.Join(filepath.Dir(settingsPath), "image-update-history")}
}

// BuildImagePlans makes one plan per eligible standalone container or
// Compose service (replicas collapse into one plan), sorted by name.
func BuildImagePlans(key, systemName string, containers []domain.Container, result func(domain.Container) imageupdates.Result, include func(domain.Container) bool) []imageupdates.Plan {
	var plans []imageupdates.Plan
	services := map[string]bool{}
	for _, ctr := range containers {
		check := result(ctr)
		if !include(ctr) || !check.Eligible() {
			continue
		}
		plan := imageupdates.Plan{System: key, SystemName: systemName, Name: ctr.DisplayName(), Project: ctr.Compose.Project, Service: ctr.Compose.Service, Check: check,
			Members: []imageupdates.Member{{ID: ctr.ID}}}
		if plan.Project != "" {
			service := plan.Project + "/" + plan.Service
			if services[service] {
				continue
			}
			services[service] = true
		}
		plans = append(plans, plan)
	}
	sort.SliceStable(plans, func(i, j int) bool { return plans[i].Name < plans[j].Name })
	return plans
}

// PrepareImagePlans captures each plan's workload configuration and blocks
// any plan whose daemon identity can't be verified or whose running image
// changed since the check.
func PrepareImagePlans(ctx context.Context, backend imageupdates.Backend, plans []imageupdates.Plan) []imageupdates.Plan {
	request, stop := context.WithTimeout(ctx, 10*time.Second)
	daemon, daemonErr := backend.UpdateSystemIdentity(request)
	stop()
	for i, plan := range plans {
		if daemonErr != nil || daemon == "" {
			plans[i].Block = "Docker daemon identity could not be verified"
			continue
		}
		plan.Daemon = daemon
		if ctx.Err() != nil {
			break
		}
		request, stop := context.WithTimeout(ctx, 30*time.Second)
		prepared, err := backend.PrepareUpdate(request, plan)
		stop()
		if err != nil {
			prepared = plan
			prepared.Block = "workload configuration could not be captured"
		} else if prepared.Block == "" {
			before, e1 := registry.ParseReference(prepared.OriginalReference)
			if len(prepared.Members) == 0 || prepared.Members[0].Image != plan.Check.RunningID || e1 != nil || before != plan.Check.Reference {
				prepared.Block = "running image changed; check again"
			}
		}
		plans[i] = prepared
	}
	return plans
}

// ImageDeploymentOptions maps settings onto engine options.
func ImageDeploymentOptions(settings config.ImageUpdateSettings, continueOnError bool) imageupdates.DeploymentOptions {
	return imageupdates.DeploymentOptions{RegistryTimeout: settings.Options().Timeout, HealthTimeout: settings.VerificationTimeout(),
		Retention: settings.RetentionPeriod(), AutoRollback: !settings.DisableAutoRollback, ContinueOnError: continueOnError}
}
