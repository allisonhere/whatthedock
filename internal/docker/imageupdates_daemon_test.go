package docker

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/imageupdates"
	"github.com/allisonhere/whatthedock/internal/registry"
	containertypes "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/opencontainers/go-digest"
)

var (
	oldImage = digest.FromString("old image")
	newImage = digest.FromString("new image")
)

type fakeContainer struct {
	id, name, image string
	running         bool
	policy          containertypes.RestartPolicy
	config          containertypes.Config
	networks        map[string]*network.EndpointSettings
}

// updateDaemon keeps container state across requests. An operation listed in
// failAfter ("stop original") is carried out and then answered with an error;
// one in failBefore is refused.
type updateDaemon struct {
	mu                    sync.Mutex
	containers            []*fakeContainer
	failAfter, failBefore map[string]bool
	apiVersion            string
	drivers               map[string]string // network ID -> driver
	images                map[string]string // reference -> ID
	created               network.NetworkingConfig
}

func (d *updateDaemon) find(ref string) (int, *fakeContainer) {
	for i, c := range d.containers {
		if c.id == ref || c.name == ref {
			return i, c
		}
	}
	return -1, nil
}

func (d *updateDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Api-Version", d.apiVersion)
	fail := func(code int) {
		w.WriteHeader(code)
		_, _ = io.WriteString(w, `{"message":"simulated"}`)
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	path := r.URL.Path
	if strings.HasPrefix(path, "/v1.") {
		path = path[1+strings.Index(path[1:], "/"):]
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if parts[0] == "_ping" {
		return
	}
	if parts[0] == "networks" {
		driver, ok := d.drivers[parts[1]]
		if !ok {
			fail(404)
			return
		}
		reply(map[string]string{"Id": parts[1], "Driver": driver})
		return
	}
	if parts[0] == "images" {
		ref, _ := url.PathUnescape(strings.TrimSuffix(strings.TrimPrefix(path, "/images/"), "/json"))
		id, ok := d.images[ref]
		if !ok {
			fail(404)
			return
		}
		reply(map[string]string{"Id": id, "Os": "linux", "Architecture": "arm64", "Variant": "v8"})
		return
	}
	if parts[1] == "create" {
		var body struct {
			containertypes.Config
			HostConfig       containertypes.HostConfig
			NetworkingConfig network.NetworkingConfig
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		d.created = body.NetworkingConfig
		d.containers = append(d.containers, &fakeContainer{id: "replacement", name: r.URL.Query().Get("name"), image: body.Image, config: body.Config, policy: body.HostConfig.RestartPolicy})
		w.WriteHeader(201)
		reply(map[string]string{"Id": "replacement"})
		return
	}
	i, c := d.find(parts[1])
	if c == nil {
		fail(404)
		return
	}
	op := "remove"
	if len(parts) > 2 {
		op = parts[2]
	}
	key := op + " " + c.id
	if d.failBefore[key] {
		fail(500)
		return
	}
	switch op {
	case "json":
		status := "exited"
		if c.running {
			status = "running"
		}
		reply(map[string]any{
			"Id": c.id, "Name": "/" + c.name, "Image": c.image, "Config": c.config,
			"State":           map[string]any{"Status": status, "Running": c.running},
			"HostConfig":      containertypes.HostConfig{RestartPolicy: c.policy, NetworkMode: "front"},
			"NetworkSettings": map[string]any{"Networks": c.networks},
		})
		return
	case "rename":
		c.name = r.URL.Query().Get("name")
	case "update":
		var body containertypes.UpdateConfig
		_ = json.NewDecoder(r.Body).Decode(&body)
		c.policy = body.RestartPolicy
	case "stop":
		c.running = false
	case "start":
		c.running = true
	case "remove":
		d.containers = append(d.containers[:i], d.containers[i+1:]...)
	}
	if d.failAfter[key] {
		delete(d.failAfter, key)
		fail(500)
		return
	}
	if op == "update" {
		reply(map[string]any{})
		return
	}
	w.WriteHeader(204)
}

func updateFixture(t *testing.T) (*updateDaemon, *LocalProvider, imageupdates.Plan) {
	t.Helper()
	d := &updateDaemon{
		apiVersion: "1.51", failAfter: map[string]bool{}, failBefore: map[string]bool{},
		images: map[string]string{oldImage.String(): oldImage.String(), newImage.String(): newImage.String()},
		containers: []*fakeContainer{{
			id: "original", name: "app", image: oldImage.String(), running: true,
			policy: containertypes.RestartPolicy{Name: "unless-stopped"},
			config: containertypes.Config{Image: "example.com/app:stable"},
		}},
	}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	for _, key := range []string{"DOCKER_HOST", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_API_VERSION"} {
		t.Setenv(key, "")
	}
	p, err := NewProvider("test", "test", "tcp://"+strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	data, _ := json.Marshal(standaloneUpdateConfig{&containertypes.Config{}, &containertypes.HostConfig{RestartPolicy: d.containers[0].policy}, nil})
	return d, p, imageupdates.Plan{
		Name: "app", OriginalReference: "example.com/app:stable", Data: data,
		Members: []imageupdates.Member{{ID: domain.ResourceID{Host: "test", ID: "original"}, Name: "app", Image: oldImage, Running: true}},
		Check:   imageupdates.Result{Remote: registry.Manifest{Configuration: newImage}},
	}
}

// An error from the daemon doesn't mean the request wasn't carried out, so
// undo must look at the original container rather than at what succeeded.
func TestUndoRestoresOriginalAfterAppliedRequestReportsError(t *testing.T) {
	for _, step := range []string{"rename original", "update original", "stop original"} {
		t.Run(step, func(t *testing.T) {
			d, p, plan := updateFixture(t)
			d.failAfter[step] = true
			change, err := p.ApplyUpdate(t.Context(), plan, newImage.String(), newImage, "op")
			if err == nil || change.Undo == nil {
				t.Fatalf("err=%v undo=%v, want a failed step that can be undone", err, change.Undo != nil)
			}
			if err := change.Undo(t.Context()); err != nil {
				t.Fatal(err)
			}
			_, original := d.find("original")
			if len(d.containers) != 1 || original.name != "app" || original.policy.Name != "unless-stopped" || !original.running {
				t.Fatalf("original left as %+v", original)
			}
		})
	}
}

func TestUndoReportsOriginalItCouldNotRestore(t *testing.T) {
	d, p, plan := updateFixture(t)
	d.failAfter["stop original"] = true
	d.failBefore["start original"] = true
	change, err := p.ApplyUpdate(t.Context(), plan, newImage.String(), newImage, "op")
	if err == nil {
		t.Fatal("stop failure was not reported")
	}
	if change.Undo(t.Context()) == nil {
		t.Fatal("undo reported success while the original is stopped")
	}
}

// A crash during a rollback leaves the updated container set aside under the
// rollback's own operation ID; its journal must be enough to put it back.
func TestRecoverInterruptedRollback(t *testing.T) {
	d, p, plan := updateFixture(t)
	d.containers = []*fakeContainer{
		{id: "updated", name: "whatthedock-original-rollback", image: newImage.String()},
		{id: "replacement", name: "app", running: true, image: oldImage.String(), config: containertypes.Config{Labels: map[string]string{imageupdates.OperationLabel: "rollback"}}},
	}
	plan.Members[0].ID.ID, plan.Members[0].Image = "updated", newImage
	plan.Check.Remote = registry.Manifest{Configuration: oldImage}
	record := imageupdates.Record{ID: "rollback", Result: imageupdates.Pending, Plan: plan, Target: oldImage}
	if err := p.RecoverInterruptedUpdate(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	_, updated := d.find("updated")
	if len(d.containers) != 1 || updated.name != "app" || !updated.running || updated.policy.Name != "unless-stopped" {
		t.Fatalf("workload left as %+v", updated)
	}
}

func TestPrepareUpdatePreservesMACAddresses(t *testing.T) {
	const static, generated = "02:42:c0:a8:01:63", "02:42:ac:12:00:05"
	for _, tc := range []struct {
		name, api, main, second, driver string
		wantFront, wantBack, block      string
	}{
		{name: "configured on the main network", api: "1.51", main: static, wantFront: static},
		{name: "in use on another network", api: "1.51", second: static, driver: "bridge", wantBack: static},
		{name: "derived from the IP address", api: "1.51", second: generated, driver: "bridge"},
		{name: "driver assigns its own", api: "1.51", second: static, driver: "plugin"},
		{name: "daemon too old to set it", api: "1.43", main: static, block: errManualMAC.Error()},
		{name: "vendor address on an old daemon", api: "1.41", second: "00:11:22:33:44:55", driver: "macvlan", block: errManualMAC.Error()},
		{name: "random address on an old daemon", api: "1.41", second: static, driver: "bridge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, p, plan := updateFixture(t)
			d.apiVersion = tc.api
			d.drivers = map[string]string{"back-id": tc.driver}
			d.containers[0].config.MacAddress = tc.main
			d.containers[0].networks = map[string]*network.EndpointSettings{
				// The address of the main network is generated unless
				// Config.MacAddress says otherwise.
				"front": {NetworkID: "front-id", MacAddress: "96:00:00:00:00:01"},
				"back":  {NetworkID: "back-id", IPAddress: "172.18.0.5", MacAddress: tc.second},
			}
			prepared, err := p.PrepareUpdate(t.Context(), plan)
			if err != nil || prepared.Block != tc.block {
				t.Fatalf("block=%q err=%v, want block %q", prepared.Block, err, tc.block)
			}
			if tc.block != "" {
				return
			}
			if _, err := p.ApplyUpdate(t.Context(), prepared, newImage.String(), newImage, "op"); err != nil {
				t.Fatal(err)
			}
			front, back := d.created.EndpointsConfig["front"], d.created.EndpointsConfig["back"]
			if front == nil || back == nil || front.MacAddress != tc.wantFront || back.MacAddress != tc.wantBack {
				t.Fatalf("front=%+v back=%+v, want %q and %q", front, back, tc.wantFront, tc.wantBack)
			}
		})
	}
}

func TestPrepareUpdateBlocksOnlyRealStaticAddresses(t *testing.T) {
	for _, tc := range []struct {
		ipam    *network.EndpointIPAMConfig
		blocked bool
	}{
		{ipam: &network.EndpointIPAMConfig{}}, // what `docker network connect` leaves
		{ipam: &network.EndpointIPAMConfig{IPv4Address: "172.18.0.9"}, blocked: true},
	} {
		d, p, plan := updateFixture(t)
		d.drivers = map[string]string{"back-id": "bridge"}
		d.containers[0].networks = map[string]*network.EndpointSettings{"back": {NetworkID: "back-id", IPAMConfig: tc.ipam}}
		prepared, err := p.PrepareUpdate(t.Context(), plan)
		if err != nil || (prepared.Block != "") != tc.blocked {
			t.Fatalf("%+v: block=%q err=%v, want blocked=%v", tc.ipam, prepared.Block, err, tc.blocked)
		}
	}
}

// With the containerd image store a container's image ID is a manifest digest,
// never the configuration digest.
func TestApplyUpdateAcceptsManifestDigestAsCurrentImage(t *testing.T) {
	d, p, plan := updateFixture(t)
	d.containers[0].id = "updated"
	d.containers[0].image = newImage.String()
	d.containers[0].config.Labels = map[string]string{imageupdates.OperationLabel: "update"}
	plan.Check.Remote = registry.Manifest{Configuration: digest.FromString("configuration"), PlatformManifest: newImage}
	if _, err := p.ApplyUpdate(t.Context(), plan, oldImage.String(), oldImage, "op"); err != nil {
		t.Fatal(err)
	}
}
