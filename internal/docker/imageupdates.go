package docker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
	containertypes "github.com/docker/docker/api/types/container"
	imagetypes "github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	registrytypes "github.com/docker/docker/api/types/registry"
	"github.com/docker/docker/api/types/versions"
	"github.com/docker/docker/errdefs"
	"github.com/docker/go-connections/nat"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/opencontainers/go-digest"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

func (p *LocalProvider) UpdateInventory(ctx context.Context, id domain.ResourceID) (imageupdates.Inventory, error) {
	if id.Host != p.host.ID {
		return imageupdates.Inventory{}, registry.ErrReference
	}
	ctr, err := p.cli.ContainerInspect(ctx, id.ID)
	if err != nil {
		return imageupdates.Inventory{}, err
	}
	image, err := p.cli.ImageInspect(ctx, ctr.Image)
	if err != nil {
		return imageupdates.Inventory{}, err
	}
	result := imageupdates.Inventory{
		RunningID:   digest.Digest(ctr.Image),
		RepoDigests: image.RepoDigests,
		Platform:    oci.Platform{OS: image.Os, Architecture: image.Architecture, Variant: image.Variant, OSVersion: image.OsVersion},
	}
	if ctr.ImageManifestDescriptor != nil {
		result.RunningManifest = ctr.ImageManifestDescriptor.Digest
	}
	result.OriginalReference = originalImageReference(ctr)
	if image.Config != nil {
		result.RunningVersion = registry.SanitizeMetadata(image.Config.Labels["org.opencontainers.image.version"])
	}
	if ref, err := registry.ParseReference(result.OriginalReference); err == nil && ref.Digest == "" {
		if local, err := p.cli.ImageInspect(ctx, ref.String()); err == nil {
			result.LocalID = digest.Digest(local.ID)
			result.LocallyBuilt = len(result.RepoDigests) == 0 && result.LocalID == result.RunningID
		}
	}
	return result, nil
}

func (p *LocalProvider) ResolveUpdate(ctx context.Context, ref registry.Reference, platform oci.Platform) (registry.Manifest, error) {
	var client registry.Client
	if p.UpdateLogin != nil {
		client.Login = func(host string) (string, string, bool) {
			return p.UpdateLogin(ctx, host)
		}
	}
	return client.Resolve(ctx, ref, platform)
}

func originalImageReference(ctr containertypes.InspectResponse) string {
	if ctr.Config == nil {
		return ""
	}
	if ref := ctr.Config.Labels[imageupdates.OriginalReferenceLabel]; ref != "" &&
		(ctr.Config.Image == ctr.Image || strings.HasPrefix(ctr.Config.Image, imageupdates.RetentionRepository+":")) {
		return ref
	}
	return ctr.Config.Image
}

func (p *LocalProvider) PullUpdate(ctx context.Context, plan imageupdates.Plan, progress func(app.PullProgress)) error {
	ref := imageupdates.ApprovedReference(plan)
	opts := imagetypes.PullOptions{Platform: plan.Check.Platform.OS + "/" + plan.Check.Platform.Architecture}
	if plan.Check.Platform.Variant != "" {
		opts.Platform += "/" + plan.Check.Platform.Variant
	}
	opts.RegistryAuth = p.updateRegistryAuth(ctx, ref.Host)
	return p.pullImage(ctx, ref.String(), opts, progress)
}

func (p *LocalProvider) updateRegistryAuth(ctx context.Context, host string) string {
	if p.UpdateLogin == nil {
		return ""
	}
	user, pass, ok := p.UpdateLogin(ctx, host)
	if !ok {
		return ""
	}
	server := host
	if server == "docker.io" {
		server = "https://index.docker.io/v1/"
	}
	value, err := json.Marshal(registrytypes.AuthConfig{Username: user, Password: pass, ServerAddress: server})
	if err != nil {
		return ""
	}
	return base64.URLEncoding.EncodeToString(value)
}

func (p *LocalProvider) EnsureImage(ctx context.Context, ref string, id digest.Digest) error {
	image, err := p.cli.ImageInspect(ctx, ref)
	if err != nil || image.ID != id.String() {
		return errors.New("image identity could not be verified")
	}
	return nil
}

func (p *LocalProvider) RetainImage(ctx context.Context, id digest.Digest, ref string) error {
	if id.Validate() != nil {
		return errors.New("invalid image identity")
	}
	if image, err := p.cli.ImageInspect(ctx, ref); err == nil {
		if image.ID == id.String() {
			return nil
		}
		return errors.New("image retention tag already exists")
	} else if !errdefs.IsNotFound(err) {
		return errors.New("could not check the retention tag")
	}
	if err := p.cli.ImageTag(ctx, id.String(), ref); err != nil {
		return errors.New("could not create image retention tag")
	}
	return p.EnsureImage(ctx, ref, id)
}

func (p *LocalProvider) ReleaseImage(ctx context.Context, ref string) error {
	if !strings.HasPrefix(ref, imageupdates.RetentionRepository+":") {
		return errors.New("invalid update image tag")
	}
	_, err := p.cli.ImageRemove(ctx, ref, imagetypes.RemoveOptions{PruneChildren: false})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

type standaloneUpdateConfig struct {
	Config   *containertypes.Config
	Host     *containertypes.HostConfig
	Networks map[string]*network.EndpointSettings
}

func (p *LocalProvider) PrepareUpdate(ctx context.Context, plan imageupdates.Plan) (imageupdates.Plan, error) {
	plan.Data = nil
	if len(plan.Members) != 1 || plan.Members[0].ID.Host != p.host.ID {
		return plan, errors.New("workload does not belong to the connected system")
	}
	ctr, raw, err := p.cli.ContainerInspectWithRaw(ctx, plan.Members[0].ID.ID, false)
	if err != nil || ctr.Config == nil || ctr.HostConfig == nil || ctr.State == nil {
		return plan, errors.New("container configuration could not be inspected")
	}
	c := FromInspect(p.host.ID, ctr)
	plan.Name = c.DisplayName()
	plan.OriginalReference = originalImageReference(ctr)
	plan.Members = []imageupdates.Member{{
		ID: c.ID, Name: plan.Name, Image: digest.Digest(c.ImageID), Running: c.State == domain.StateRunning,
		Mounts: c.Mounts, HealthCheck: updateHasHealth(ctr.Config.Healthcheck),
	}}
	switch {
	case c.Compose.Project != "":
		plan.Block = "Compose container requires a service update"
	case c.State != domain.StateRunning && c.State != domain.StateExited && c.State != domain.StateStopped && ctr.State.Status != "created":
		plan.Block = "container must be running, stopped, or created"
	case ctr.HostConfig.AutoRemove:
		plan.Block = "auto-removing containers cannot be recovered safely"
	case len(ctr.HostConfig.VolumesFrom) > 0:
		plan.Block = "volumes inherited from another container cannot be recreated safely"
	case len(ctr.HostConfig.Links) > 0 || ctr.HostConfig.NetworkMode.IsContainer() ||
		strings.HasPrefix(string(ctr.HostConfig.PidMode), "container:") || strings.HasPrefix(string(ctr.HostConfig.IpcMode), "container:"):
		plan.Block = "container links or shared namespaces cannot be recreated safely"
	case ctr.HostConfig.ContainerIDFile != "":
		plan.Block = "container ID file requires manual replacement"
	}
	if plan.Block != "" {
		return plan, nil
	}
	var fields struct{ Config, HostConfig json.RawMessage }
	if json.Unmarshal(raw, &fields) != nil {
		return plan, errors.New("container configuration could not be read")
	}
	for _, field := range []struct {
		raw   json.RawMessage
		value any
	}{{fields.Config, ctr.Config}, {fields.HostConfig, ctr.HostConfig}} {
		decoder := json.NewDecoder(bytes.NewReader(field.raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(field.value); err != nil {
			plan.Block = "container has Docker configuration fields this client cannot preserve"
			return plan, nil
		}
	}
	networks := map[string]*network.EndpointSettings{}
	if ctr.NetworkSettings != nil && !ctr.HostConfig.NetworkMode.IsHost() && !ctr.HostConfig.NetworkMode.IsNone() {
		for name, ep := range ctr.NetworkSettings.Networks {
			if ep == nil {
				continue
			}
			if hasStaticAddress(ep.IPAMConfig) || len(ep.Links) > 0 {
				plan.Block = "a static network address or link requires manual replacement"
				return plan, nil
			}
			mac, err := p.preservedMAC(ctx, ctr, name, ep)
			if errors.Is(err, errManualMAC) {
				plan.Block = err.Error()
				return plan, nil
			}
			if err != nil {
				return plan, err
			}
			networks[name] = &network.EndpointSettings{Aliases: ep.Aliases, DriverOpts: ep.DriverOpts, GwPriority: ep.GwPriority, MacAddress: mac}
		}
	}
	if ctr.Config.MacAddress != "" {
		// The per-network address above replaces this deprecated field.
		if ep := networks[mainNetwork(ctr.HostConfig.NetworkMode)]; ep == nil || ep.MacAddress == "" {
			plan.Block = errManualMAC.Error()
			return plan, nil
		}
		ctr.Config.MacAddress = ""
	}
	if ctr.State.Running && ctr.NetworkSettings != nil {
		preservePublishedPorts(ctr.HostConfig, ctr.NetworkSettings.Ports)
	}
	if err := preserveVolumeMounts(ctr.HostConfig, ctr.Mounts); err != nil {
		plan.Block = err.Error()
		return plan, nil
	}
	plan.Data, err = json.Marshal(standaloneUpdateConfig{ctr.Config, ctr.HostConfig, networks})
	return plan, err
}

// hasStaticAddress reports whether an endpoint asks for specific addresses.
// `docker network connect` leaves an empty config on an ordinary endpoint.
func hasStaticAddress(config *network.EndpointIPAMConfig) bool {
	return config != nil && (config.IPv4Address != "" || config.IPv6Address != "" || len(config.LinkLocalIPs) > 0)
}

var errManualMAC = errors.New("explicit container MAC address requires manual replacement")

// mainNetwork is the network a container-wide MAC address applies to.
func mainNetwork(mode containertypes.NetworkMode) string {
	if mode.IsDefault() {
		return network.NetworkBridge
	}
	return mode.NetworkName()
}

// preservedMAC returns the MAC address the replacement must ask for on a
// network, or "" to let the daemon generate one.
//
// Docker reports a configured address for the container's main network in
// Config.MacAddress, also while it is stopped. For other networks it only
// reports the address in use, configured or generated alike. There, one that
// can't be ruled out as configured is kept: the original has left the network
// before the replacement starts, so the two never hold it together. A stopped
// container reports nothing for those networks, so nothing can be kept.
func (p *LocalProvider) preservedMAC(ctx context.Context, ctr containertypes.InspectResponse, name string, ep *network.EndpointSettings) (string, error) {
	mac := ""
	if name == mainNetwork(ctr.HostConfig.NetworkMode) {
		mac = ctr.Config.MacAddress
	} else if hw, err := net.ParseMAC(ep.MacAddress); err == nil && !generatedFromIP(hw, ep.IPAddress) {
		// Address bit 0x02 marks a locally administered MAC, the only kind
		// daemons generate. Without it the address was configured.
		configured := hw[0]&0x02 == 0
		if !configured && versions.LessThan(p.cli.ClientVersion(), "1.44") {
			return "", nil
		}
		info, err := p.cli.NetworkInspect(ctx, ep.NetworkID, network.InspectOptions{})
		if err != nil {
			return "", errors.New("container network could not be inspected")
		}
		// Other drivers assign the address themselves and may refuse one.
		if info.Driver == "bridge" || info.Driver == "macvlan" || info.Driver == "overlay" {
			mac = ep.MacAddress
		}
	}
	if mac != "" && versions.LessThan(p.cli.ClientVersion(), "1.44") {
		return "", errManualMAC // older APIs can't set an address per network
	}
	return mac, nil
}

// generatedFromIP recognizes the address older daemons and the overlay driver
// derive from the endpoint's IPv4 address. Keeping one would clash with the
// next container that gets that IP.
func generatedFromIP(mac net.HardwareAddr, ip string) bool {
	v4 := net.ParseIP(ip).To4()
	return v4 != nil && len(mac) == 6 && mac[0] == 0x02 && mac[1] == 0x42 && bytes.Equal(mac[2:], v4)
}

func updateHasHealth(config *containertypes.HealthConfig) bool {
	return config != nil && len(config.Test) > 0 && config.Test[0] != "NONE"
}

// Reuse a running container's allocated host ports when Docker originally
// chose them dynamically. A stopped container has no active allocation.
func preservePublishedPorts(host *containertypes.HostConfig, actual nat.PortMap) {
	if host.PortBindings == nil {
		host.PortBindings = nat.PortMap{}
	}
	for port, bindings := range actual {
		configured := host.PortBindings[port]
		if len(configured) == 0 && host.PublishAllPorts && len(bindings) > 0 {
			host.PortBindings[port] = bindings
			continue
		}
		var resolved []nat.PortBinding
		for _, binding := range configured {
			if binding.HostPort != "" && binding.HostPort != "0" {
				resolved = append(resolved, binding)
				continue
			}
			var matched []nat.PortBinding
			for _, live := range bindings {
				if live.HostPort != "" && (binding.HostIP == "" || binding.HostIP == live.HostIP) {
					matched = append(matched, live)
				}
			}
			if len(matched) == 0 {
				resolved = append(resolved, binding)
				continue
			}
			resolved = append(resolved, matched...)
		}
		if len(resolved) > 0 {
			host.PortBindings[port] = resolved
		}
	}
}

func preserveVolumeMounts(host *containertypes.HostConfig, actual []containertypes.MountPoint) error {
	for _, mounted := range actual {
		if mounted.Type != mount.TypeVolume {
			continue
		}
		if mounted.Name == "" || mounted.Destination == "" {
			return errors.New("volume identity could not be determined")
		}
		matched := false
		for index := range host.Mounts {
			item := &host.Mounts[index]
			if item.Target == mounted.Destination {
				item.Source = mounted.Name
				if item.VolumeOptions == nil {
					item.VolumeOptions = &mount.VolumeOptions{}
				}
				item.VolumeOptions.NoCopy = true
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		// -v /data[:options] is an anonymous volume. Docker accepts its
		// resulting name as the source for the next container.
		for index, bind := range host.Binds {
			if bind == mounted.Destination || strings.HasPrefix(bind, mounted.Destination+":") {
				host.Binds[index] = volumeBindWithoutCopy(mounted.Name+":"+bind, mounted.Name+":"+mounted.Destination)
				matched = true
				break
			}
			if strings.HasPrefix(bind, mounted.Name+":"+mounted.Destination+":") || bind == mounted.Name+":"+mounted.Destination {
				host.Binds[index] = volumeBindWithoutCopy(bind, mounted.Name+":"+mounted.Destination)
				matched = true
				break
			}
		}
		if !matched {
			host.Mounts = append(host.Mounts, mount.Mount{Type: mount.TypeVolume, Source: mounted.Name, Target: mounted.Destination, ReadOnly: !mounted.RW, VolumeOptions: &mount.VolumeOptions{NoCopy: true}})
		}
	}
	return nil
}

func volumeBindWithoutCopy(bind, target string) string {
	options := strings.TrimPrefix(strings.TrimPrefix(bind, target), ":")
	for _, option := range strings.Split(options, ",") {
		if option == "nocopy" {
			return bind
		}
	}
	if options == "" {
		return target + ":nocopy"
	}
	return target + ":" + options + ",nocopy"
}

func (p *LocalProvider) UpdateMembers(ctx context.Context, plan imageupdates.Plan) ([]domain.Container, error) {
	ctr, err := p.cli.ContainerInspect(ctx, plan.Name)
	if err != nil {
		return nil, errors.New("container could not be found")
	}
	return []domain.Container{FromInspect(p.host.ID, ctr)}, nil
}

func (p *LocalProvider) ApplyUpdate(ctx context.Context, plan imageupdates.Plan, reference string, target digest.Digest, operation string) (imageupdates.Change, error) {
	var spec standaloneUpdateConfig
	if json.Unmarshal(plan.Data, &spec) != nil || spec.Config == nil || spec.Host == nil || len(plan.Members) != 1 {
		return imageupdates.Change{}, errors.New("saved container configuration is invalid")
	}
	current, err := p.cli.ContainerInspect(ctx, plan.Name)
	if err != nil || current.Config == nil || current.HostConfig == nil || current.State == nil || current.HostConfig.AutoRemove {
		return imageupdates.Change{}, errors.New("original container configuration changed")
	}
	member := plan.Members[0]
	if current.ID != member.ID.ID && (!plan.Check.Remote.Matches(digest.Digest(current.Image)) || current.Config.Labels[imageupdates.OperationLabel] == "") {
		return imageupdates.Change{}, errors.New("original container was replaced outside this update")
	}
	if current.State.Status != "running" && current.State.Status != "created" && current.State.Status != "exited" {
		return imageupdates.Change{}, errors.New("current container state prevents safe replacement")
	}
	if current.ID == member.ID.ID && (current.Image != member.Image.String() || current.State.Running != member.Running) {
		return imageupdates.Change{}, errors.New("original image or running state changed")
	}
	if p.EnsureImage(ctx, reference, target) != nil {
		return imageupdates.Change{}, errors.New("approved local image is unavailable")
	}
	spec.Config.Image = target.String()
	if spec.Config.Labels == nil {
		spec.Config.Labels = map[string]string{}
	}
	spec.Config.Labels[imageupdates.OriginalReferenceLabel] = plan.OriginalReference
	spec.Config.Labels[imageupdates.OperationLabel] = operation
	// Preserve the reviewed stopped state even if a policy would start a
	// container automatically; Docker ignores restart policies before its first start.
	spec.Host.AutoRemove = false
	tempName := "whatthedock-replacement-" + operation
	backupName := "whatthedock-original-" + operation
	resp, err := p.cli.ContainerCreate(ctx, spec.Config, spec.Host, &network.NetworkingConfig{EndpointsConfig: spec.Networks}, nil, tempName)
	if err != nil {
		return imageupdates.Change{}, errors.New("replacement container could not be created")
	}
	stopUnconfirmed := false
	change := imageupdates.Change{
		Undo: func(recovery context.Context) error {
			removeErr := p.cli.ContainerRemove(recovery, resp.ID, containertypes.RemoveOptions{Force: true})
			if removeErr != nil {
				if _, err := p.cli.ContainerInspect(recovery, resp.ID); errdefs.IsNotFound(err) {
					removeErr = nil
				}
			}
			if stopUnconfirmed {
				// The daemon may still be stopping it. Wait for that, or it
				// would go down after being found running below.
				_ = p.cli.ContainerStop(recovery, current.ID, containertypes.StopOptions{})
			}
			return errors.Join(removeErr, p.restoreOriginal(recovery, current.ID, plan.Name, current.HostConfig.RestartPolicy, current.State.Running))
		},
		Finish: func(ctx context.Context) error {
			return p.cli.ContainerRemove(ctx, current.ID, containertypes.RemoveOptions{})
		},
	}
	if err := p.cli.ContainerRename(ctx, current.ID, backupName); err != nil {
		return change, errors.New("original container could not be reserved")
	}
	if current.State.Running {
		_, err := p.cli.ContainerUpdate(ctx, current.ID, containertypes.UpdateConfig{RestartPolicy: containertypes.RestartPolicy{Name: "no"}})
		if err != nil {
			return change, errors.New("original restart policy could not be paused")
		}
		if err := p.cli.ContainerStop(ctx, current.ID, containertypes.StopOptions{}); err != nil {
			stopUnconfirmed = true
			return change, errors.New("original container could not be stopped")
		}
	}
	if err := p.cli.ContainerRename(ctx, resp.ID, plan.Name); err != nil {
		return change, errors.New("replacement could not take the original name")
	}
	if member.Running {
		if err := p.cli.ContainerStart(ctx, resp.ID, containertypes.StartOptions{}); err != nil {
			return change, errors.New("replacement container could not be started")
		}
	}
	return change, nil
}

// restoreOriginal gives a container its name, restart policy and running state
// back. It works from what the daemon reports rather than from which requests
// succeeded: one that returned an error may still have been carried out.
func (p *LocalProvider) restoreOriginal(ctx context.Context, id, name string, policy containertypes.RestartPolicy, running bool) error {
	ctr, err := p.cli.ContainerInspect(ctx, id)
	if err != nil || ctr.State == nil || ctr.HostConfig == nil {
		return errors.New("original container could not be inspected")
	}
	var problems []error
	if ctr.Name != "/"+name {
		problems = append(problems, p.cli.ContainerRename(ctx, id, name))
	}
	if !sameRestartPolicy(ctr.HostConfig.RestartPolicy, policy) {
		_, err := p.cli.ContainerUpdate(ctx, id, containertypes.UpdateConfig{RestartPolicy: policy})
		problems = append(problems, err)
	}
	if ctr.State.Running != running {
		if running {
			err = p.cli.ContainerStart(ctx, id, containertypes.StartOptions{})
		} else {
			err = p.cli.ContainerStop(ctx, id, containertypes.StopOptions{})
		}
		problems = append(problems, err)
	}
	ctr, err = p.cli.ContainerInspect(ctx, id)
	switch {
	case err != nil || ctr.State == nil || ctr.HostConfig == nil:
		problems = append(problems, errors.New("original container could not be verified"))
	case ctr.Name != "/"+name:
		problems = append(problems, errors.New("original name could not be restored"))
	case !sameRestartPolicy(ctr.HostConfig.RestartPolicy, policy):
		problems = append(problems, errors.New("original restart policy could not be restored"))
	case ctr.State.Running != running:
		problems = append(problems, errors.New("original running state could not be restored"))
	default:
		return nil
	}
	return errors.Join(problems...)
}

func sameRestartPolicy(a, b containertypes.RestartPolicy) bool {
	return a == b || a.IsNone() && b.IsNone()
}

// UpdateSystemIdentity names the daemon so a deployment never continues on a
// different one. Docker's info ID persists across daemon restarts. Podman
// generates a new ID every time its socket-activated service starts (and it
// exits when idle, even mid-deployment), so Podman is identified by host
// name and storage root instead, which are stable and per-user.
func (p *LocalProvider) UpdateSystemIdentity(ctx context.Context) (string, error) {
	info, err := p.cli.Info(ctx)
	if err != nil {
		return "", err
	}
	version, err := p.cli.ServerVersion(ctx)
	if err != nil {
		return "", err
	}
	if !IsPodmanVersion(engineVersion(version)) {
		return info.ID, nil
	}
	if info.Name == "" || info.DockerRootDir == "" {
		return "", errors.New("podman did not report a host name and storage root")
	}
	sum := sha256.Sum256([]byte(info.Name + "\x00" + info.DockerRootDir))
	return "podman-" + hex.EncodeToString(sum[:16]), nil
}

type pullProgressLayer struct {
	bytes     int64
	completed bool
}

type pullProgressState struct {
	started time.Time
	layers  map[string]pullProgressLayer
}

func (s *pullProgressState) observe(progress app.PullProgress) app.PullProgress {
	// End-of-stream summary lines may have IDs (for example the tag).
	// Count just status lines that Docker emits for individual layers.
	switch progress.Status {
	case "Pulling fs layer", "Waiting", "Downloading", "Verifying Checksum", "Download complete", "Extracting", "Pull complete", "Already exists":
		if progress.ID != "" {
			if s.layers == nil {
				s.layers = map[string]pullProgressLayer{}
			}
			layer := s.layers[progress.ID]
			if progress.Status == "Downloading" && progress.Current > layer.bytes {
				layer.bytes = progress.Current
			}
			if progress.Status == "Pull complete" || progress.Status == "Already exists" {
				layer.completed = true
			}
			s.layers[progress.ID] = layer
		}
	}
	progress.LayersObserved = len(s.layers)
	for _, layer := range s.layers {
		progress.DownloadedBytes += layer.bytes
		if layer.completed {
			progress.LayersCompleted++
		}
	}
	if seconds := time.Since(s.started).Seconds(); seconds >= 1 {
		progress.BytesPerSecond = int64(float64(progress.DownloadedBytes) / seconds)
	}
	return progress
}

// RecoverInterruptedUpdate handles an app exit between the original rename and
// promotion of its replacement. Both Docker IDs and operation labels must agree
// with the journal before it removes anything.
func (p *LocalProvider) RecoverInterruptedUpdate(ctx context.Context, record imageupdates.Record) error {
	plan := record.Plan
	var spec standaloneUpdateConfig
	if len(plan.Members) != 1 || json.Unmarshal(plan.Data, &spec) != nil || spec.Host == nil {
		return errors.New("saved container configuration is unavailable")
	}
	member := plan.Members[0]
	original, err := p.cli.ContainerInspect(ctx, member.ID.ID)
	backup := "whatthedock-original-" + record.ID
	if err != nil || original.State == nil || original.Image != member.Image.String() ||
		original.Name != "/"+backup && original.Name != "/"+plan.Name {
		return errors.New("original container could not be identified for recovery")
	}
	for _, name := range []string{plan.Name, "whatthedock-replacement-" + record.ID} {
		candidate, err := p.cli.ContainerInspect(ctx, name)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return errors.New("interrupted replacement could not be inspected")
		}
		if candidate.ID == original.ID {
			continue
		}
		if candidate.Config == nil || candidate.Config.Labels[imageupdates.OperationLabel] != record.ID || !record.Deployed(candidate.Image) {
			return errors.New("another container is present at the replacement name")
		}
		if err := p.cli.ContainerRemove(ctx, candidate.ID, containertypes.RemoveOptions{Force: true}); err != nil {
			return errors.New("interrupted replacement could not be removed")
		}
	}
	return p.restoreOriginal(ctx, original.ID, plan.Name, spec.Host.RestartPolicy, member.Running)
}
