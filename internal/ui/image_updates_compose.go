package ui

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/config"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/opencontainers/go-digest"
	"gopkg.in/yaml.v3"
)

const (
	composeWorkingDirectory = "com.docker.compose.project.working_dir"
	composeEnvironmentFiles = "com.docker.compose.project.environment_file"
	composeOriginalFiles    = "io.whatthedock.image-update.compose-files"
	composeProfileConfig    = "io.whatthedock.image-update.compose-config"
)

var (
	updateProjectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	updateServiceName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
)

func validComposeUpdateNames(plan imageupdates.Plan) bool {
	return updateProjectName.MatchString(plan.Project) && updateServiceName.MatchString(plan.Service)
}

type imageDeploymentBackend struct {
	imageupdates.Backend
	provider app.Provider
	system   config.System
}

type composeUpdateConfig struct {
	Files, EnvFiles []string
	Directory, Hash string
}

func (b imageDeploymentBackend) UpdateMembers(ctx context.Context, plan imageupdates.Plan) ([]domain.Container, error) {
	if plan.Project == "" || b.system.Kind == "demo" {
		return b.Backend.UpdateMembers(ctx, plan)
	}
	snapshot, err := b.provider.Snapshot(ctx)
	if err != nil {
		return nil, errors.New("Compose service containers could not be listed")
	}
	var members []domain.Container
	for _, project := range snapshot.Projects {
		if project.Name != plan.Project {
			continue
		}
		for _, service := range project.Services {
			if service.Name != plan.Service {
				continue
			}
			for _, item := range service.Containers {
				if item.Labels["com.docker.compose.oneoff"] == "True" || item.Labels["com.docker.compose.oneoff"] == "true" {
					continue
				}
				ctr, err := b.provider.Container(ctx, item.ID)
				if err != nil {
					return nil, errors.New("Compose replica could not be inspected")
				}
				members = append(members, ctr)
			}
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].DisplayName() < members[j].DisplayName() })
	return members, nil
}

func (b imageDeploymentBackend) PrepareUpdate(ctx context.Context, plan imageupdates.Plan) (imageupdates.Plan, error) {
	if plan.Project == "" || b.system.Kind == "demo" {
		return b.Backend.PrepareUpdate(ctx, plan)
	}
	if !validComposeUpdateNames(plan) {
		plan.Block = "Compose project or service name is invalid"
		return plan, nil
	}
	members, err := b.UpdateMembers(ctx, plan)
	if err != nil || len(members) == 0 {
		return plan, errors.New("Compose service has no inspectable replicas")
	}
	first := members[0]
	plan.Name = plan.Project + "/" + plan.Service
	plan.OriginalReference = first.Image
	plan.Members = nil
	spec := composeUpdateConfig{
		Files:     splitComposeConfigFiles(first.Compose.ConfigFiles),
		EnvFiles:  splitComposeConfigFiles(first.Labels[composeEnvironmentFiles]),
		Directory: first.Labels[composeWorkingDirectory],
	}
	for _, file := range append(append([]string(nil), spec.Files...), spec.EnvFiles...) {
		if !path.IsAbs(file) && b.system.Kind == "ssh" || strings.TrimSpace(file) == "-" {
			plan.Block = "Compose project has a non-replayable file path"
			return plan, nil
		}
	}
	if len(spec.Files) == 0 || spec.Directory == "" {
		plan.Block = "Compose project did not record its files and working directory"
		return plan, nil
	}
	for _, ctr := range members {
		if ctr.ImageID != first.ImageID || ctr.Image != first.Image || ctr.IsRunning() != first.IsRunning() ||
			ctr.Compose.ConfigFiles != first.Compose.ConfigFiles || ctr.Labels[composeWorkingDirectory] != spec.Directory ||
			ctr.Labels[composeEnvironmentFiles] != first.Labels[composeEnvironmentFiles] {
			plan.Block = "Compose replicas have mixed images, state, or project configuration"
			return plan, nil
		}
		if ctr.AutoRemove || ctr.State != domain.StateRunning && ctr.State != domain.StateExited && ctr.State != domain.StateStopped {
			plan.Block = "Compose replicas must all be running or stopped"
			return plan, nil
		}
		health := ctr.HealthCheck != nil && len(ctr.HealthCheck.Test) > 0 && ctr.HealthCheck.Test[0] != "NONE"
		plan.Members = append(plan.Members, imageupdates.Member{
			ID: ctr.ID, Name: ctr.DisplayName(), Image: digest.Digest(ctr.ImageID), Running: ctr.State == domain.StateRunning, HealthCheck: health, Mounts: ctr.Mounts,
		})
	}
	spec.Hash, err = b.composeUpdateHash(ctx, plan, spec)
	if err != nil {
		plan.Block = err.Error()
		return plan, nil
	}
	hashOutput, hashErr := imageComposeOutput(ctx, b.system, plan.Project, spec, "", "config", "--hash="+plan.Service)
	hashFields := strings.Fields(string(hashOutput))
	if hashErr != nil || len(hashFields) != 2 || hashFields[0] != plan.Service {
		plan.Block = "Compose service configuration hash could not be verified"
		return plan, nil
	}
	for _, ctr := range members {
		// WhatTheDock's temporary image override changes Compose's live
		// service hash. Its base project fingerprint is kept with it.
		hash := ctr.Labels[composeProfileConfig]
		if hash != "" && spec.Hash != hash || hash == "" && ctr.Labels["com.docker.compose.config-hash"] != hashFields[1] {
			plan.Block = "Compose configuration changed outside the image update workflow"
			return plan, nil
		}
	}
	plan.Data, err = json.Marshal(spec)
	return plan, err
}

func (b imageDeploymentBackend) composeUpdateHash(ctx context.Context, plan imageupdates.Plan, spec composeUpdateConfig) (string, error) {
	// Compare the canonical resolved project without retaining or exposing
	// interpolated environment and secret values.
	data, err := imageComposeOutput(ctx, b.system, plan.Project, spec, "", "config", "--format", "json", "--", plan.Service)
	if err != nil {
		return "", errors.New("Compose configuration could not be resolved")
	}
	var resolved struct {
		Services map[string]struct {
			Image    string
			Provider json.RawMessage
		}
	}
	if json.Unmarshal(data, &resolved) != nil {
		return "", errors.New("Compose configuration output could not be read")
	}
	service, ok := resolved.Services[plan.Service]
	if len(service.Provider) > 0 && string(service.Provider) != "null" {
		return "", errors.New("provider-backed Compose services require manual updates")
	}
	actual, e1 := registry.ParseReference(service.Image)
	expected, e2 := registry.ParseReference(plan.OriginalReference)
	if !ok || e1 != nil || e2 != nil || actual != expected {
		return "", errors.New("Compose service image no longer matches the running reference")
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func (b imageDeploymentBackend) ApplyUpdate(ctx context.Context, plan imageupdates.Plan, reference string, target digest.Digest, operation string) (imageupdates.Change, error) {
	if plan.Project == "" || b.system.Kind == "demo" {
		return b.Backend.ApplyUpdate(ctx, plan, reference, target, operation)
	}
	var spec composeUpdateConfig
	if !validComposeUpdateNames(plan) || len(plan.Members) == 0 || json.Unmarshal(plan.Data, &spec) != nil || len(spec.Files) == 0 {
		return imageupdates.Change{}, errors.New("invalid Compose rollback configuration")
	}
	hash, err := b.composeUpdateHash(ctx, plan, spec)
	if err != nil || hash != spec.Hash {
		return imageupdates.Change{}, errors.New("Compose configuration changed after review")
	}
	members, err := b.UpdateMembers(ctx, plan)
	if err != nil || len(members) != len(plan.Members) {
		return imageupdates.Change{}, errors.New("Compose replica count changed after review")
	}
	before := digest.Digest(members[0].ImageID)
	beforeOp := members[0].Labels[imageupdates.OperationLabel]
	for i, member := range members {
		if digest.Digest(member.ImageID) != before || member.IsRunning() != members[0].IsRunning() ||
			(member.ID != plan.Members[i].ID && (member.ImageID != plan.Check.Remote.Configuration.String() || member.Labels[imageupdates.OperationLabel] != beforeOp || beforeOp == "")) {
			return imageupdates.Change{}, errors.New("Compose service changed after review")
		}
	}
	if b.EnsureImage(ctx, reference, target) != nil {
		return imageupdates.Change{}, errors.New("approved local image is unavailable")
	}
	// Pass the verified local configuration ID to Docker through Compose.
	// This remains immutable even when a local tag is changed concurrently.
	if target.Validate() != nil || before.Validate() != nil {
		return imageupdates.Change{}, errors.New("Compose image identity is invalid")
	}
	up := func(ctx context.Context, id digest.Digest, op string, running bool) error {
		return runImageComposeDeployment(ctx, b.system, plan, spec, id.String(), op, running)
	}
	if err := validateImageComposeDeployment(ctx, b.system, plan, spec, target.String(), operation); err != nil {
		return imageupdates.Change{}, err
	}
	change := imageupdates.Change{
		Undo: func(recovery context.Context) error {
			if err := up(recovery, before, beforeOp, members[0].IsRunning()); err != nil {
				return err
			}
			restore := plan
			restore.Members = append([]imageupdates.Member(nil), plan.Members...)
			for i := range restore.Members {
				restore.Members[i].Running = members[i].IsRunning()
			}
			result, err := b.UpdateMembers(recovery, restore)
			if err != nil || len(result) != len(restore.Members) {
				return errors.New("Compose recovery replicas could not be verified")
			}
			for i, ctr := range result {
				if ctr.ImageID != before.String() || ctr.IsRunning() != restore.Members[i].Running {
					return errors.New("Compose recovery state could not be verified")
				}
			}
			return nil
		},
	}
	return change, up(ctx, target, operation, plan.Members[0].Running)
}

func imageComposeOverride(plan imageupdates.Plan, spec composeUpdateConfig, image, operation string) string {
	content, _ := yaml.Marshal(map[string]any{"services": map[string]any{plan.Service: map[string]any{
		"image": image, "pull_policy": "never", "labels": map[string]string{
			imageupdates.OriginalReferenceLabel: plan.OriginalReference,
			imageupdates.OperationLabel:         operation,
			composeOriginalFiles:                strings.Join(spec.Files, ","),
			composeProfileConfig:                spec.Hash,
		},
	}}})
	return string(content)
}

func validateImageComposeDeployment(ctx context.Context, system config.System, plan imageupdates.Plan, spec composeUpdateConfig, image, operation string) error {
	if _, err := imageComposeOutput(ctx, system, plan.Project, spec, imageComposeOverride(plan, spec, image, operation), "config", "--quiet", "--", plan.Service); err != nil {
		return errors.New("Compose could not validate the temporary image override")
	}
	return nil
}

func runImageComposeDeployment(ctx context.Context, system config.System, plan imageupdates.Plan, spec composeUpdateConfig, image, operation string, running bool) error {
	args := []string{"up", "--detach", "--force-recreate", "--no-deps", "--remove-orphans=false", "--no-build", "--pull", "never", "--scale", fmt.Sprintf("%s=%d", plan.Service, len(plan.Members))}
	if !running {
		args = append(args, "--no-start")
	}
	args = append(args, "--", plan.Service)
	if _, err := imageComposeOutput(ctx, system, plan.Project, spec, imageComposeOverride(plan, spec, image, operation), args...); err != nil {
		return errors.New("Compose could not recreate the selected service")
	}
	return nil
}

var imageComposeOutput = runImageComposeOutput

func runImageComposeOutput(ctx context.Context, system config.System, project string, spec composeUpdateConfig, input string, args ...string) ([]byte, error) {
	options := []string{"--project-directory", spec.Directory, "--profile", "*"}
	for _, file := range spec.EnvFiles {
		options = append(options, "--env-file", file)
	}
	files := append([]string(nil), spec.Files...)
	if input != "" {
		files = append(files, "-")
	}
	return runDockerComposeInput(ctx, system, project, files, options, input, args...)
}

func (b imageDeploymentBackend) RecoverInterruptedUpdate(ctx context.Context, record imageupdates.Record) error {
	plan := record.Plan
	if plan.Project == "" || b.system.Kind == "demo" {
		if provider, ok := b.Backend.(interface {
			RecoverInterruptedUpdate(context.Context, imageupdates.Record) error
		}); ok {
			return provider.RecoverInterruptedUpdate(ctx, record)
		}
		return errors.New("interrupted replacement could not be recovered")
	}
	var spec composeUpdateConfig
	if !validComposeUpdateNames(plan) || json.Unmarshal(plan.Data, &spec) != nil || len(plan.Members) == 0 {
		return errors.New("invalid Compose recovery record")
	}
	members, err := b.UpdateMembers(ctx, plan)
	if err != nil || len(members) != len(plan.Members) {
		return errors.New("replicas are missing; restore their original volume attachments before retrying")
	}
	oldByName := map[string]imageupdates.Member{}
	for _, member := range plan.Members {
		oldByName[member.Name] = member
	}
	for _, member := range members {
		old, ok := oldByName[member.DisplayName()]
		if !ok || (member.ID != old.ID || member.ImageID != old.Image.String()) &&
			(member.ImageID != record.Target.String() || member.Labels[imageupdates.OperationLabel] != record.ID) {
			return errors.New("Compose workload no longer matches the interrupted deployment")
		}
	}
	if hash, err := b.composeUpdateHash(ctx, plan, spec); err != nil || hash != spec.Hash {
		return errors.New("Compose source changed after the interrupted deployment")
	}
	if err := validateImageComposeDeployment(ctx, b.system, plan, spec, plan.Members[0].Image.String(), record.ID+"-recovery"); err != nil {
		return err
	}
	if err := runImageComposeDeployment(ctx, b.system, plan, spec, plan.Members[0].Image.String(), record.ID+"-recovery", plan.Members[0].Running); err != nil {
		return err
	}
	recovered, err := b.UpdateMembers(ctx, plan)
	if err != nil || len(recovered) != len(plan.Members) {
		return errors.New("recovered Compose workload could not be verified")
	}
	for _, member := range recovered {
		old, ok := oldByName[member.DisplayName()]
		if !ok || member.IsRunning() != old.Running || member.ImageID != old.Image.String() {
			return errors.New("recovered Compose workload has an unexpected image or running state")
		}
	}
	return nil
}
