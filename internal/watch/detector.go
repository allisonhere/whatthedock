package watch

import (
	"fmt"
	"strings"
	"time"

	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/notify"
)

const (
	alertCooldown  = time.Hour
	loopWindow     = 10 * time.Minute
	loopThreshold  = 3
	userStopWindow = 30 * time.Second
)

// dieVerifyDelay is how long the watcher waits after a die before checking
// whether a restart policy already brought the container back.
var dieVerifyDelay = 5 * time.Second

// Alert is one notification about a container problem.
type Alert struct {
	Container domain.ResourceID
	Title     string
	Body      string
	Priority  notify.Priority
}

// detector turns a container event stream into problem alerts. It is pure
// state, so the rules are unit-testable without a daemon:
//
//   - die after kill/stop (a user or Compose stopping it), or with a
//     stop-signal exit code, is not a problem; exit 0 counts only toward
//     restart-loop detection;
//   - any other die is verified after dieVerifyDelay and alerted only if the
//     container stayed down (a restart policy recovering it is fine);
//   - loopThreshold dies within loopWindow is a restart loop;
//   - health_status: unhealthy is alerted;
//   - each kind of alert per container is sent at most once per cooldown.
type detector struct {
	system    string
	now       func() time.Time
	dies      map[domain.ResourceID][]time.Time
	userStop  map[domain.ResourceID]time.Time
	oom       map[domain.ResourceID]bool
	lastAlert map[string]time.Time
}

func newDetector(system string, now func() time.Time) *detector {
	return &detector{system: system, now: now, dies: map[domain.ResourceID][]time.Time{}, userStop: map[domain.ResourceID]time.Time{},
		oom: map[domain.ResourceID]bool{}, lastAlert: map[string]time.Time{}}
}

// Observe handles one event. verifyDie asks the caller to inspect the
// container after dieVerifyDelay and pass the result to DieVerified.
func (d *detector) Observe(e domain.ContainerEvent) (alerts []Alert, verifyDie bool) {
	now := d.now()
	switch {
	case e.Action == "kill" || e.Action == "stop":
		d.userStop[e.ID] = now
	case e.Action == "oom":
		d.oom[e.ID] = true
	case e.Action == "destroy":
		delete(d.dies, e.ID)
		delete(d.userStop, e.ID)
		delete(d.oom, e.ID)
	case e.Action == "die":
		if stopped, ok := d.userStop[e.ID]; ok && now.Sub(stopped) <= userStopWindow {
			return nil, false
		}
		if !d.oom[e.ID] && stopSignalExit(e.ExitCode) {
			return nil, false
		}
		recent := d.dies[e.ID][:0]
		for _, at := range d.dies[e.ID] {
			if now.Sub(at) <= loopWindow {
				recent = append(recent, at)
			}
		}
		recent = append(recent, now)
		d.dies[e.ID] = recent
		if len(recent) >= loopThreshold {
			delete(d.oom, e.ID)
			if alert, ok := d.alert("loop", e, name(e)+" is restart-looping",
				fmt.Sprintf("%d crashes in the last %s on %s", len(recent), loopWindow, d.system), notify.High); ok {
				return []Alert{alert}, false
			}
			return nil, false
		}
		return nil, e.ExitCode != "0"
	case strings.HasPrefix(e.Action, "health_status") && strings.Contains(e.Action, "unhealthy"):
		if alert, ok := d.alert("health", e, name(e)+" is unhealthy", "health check failing on "+d.system, notify.High); ok {
			return []Alert{alert}, false
		}
	}
	return nil, false
}

// DieVerified finishes a deferred die check with the container's current
// state (or the inspect error, e.g. it was removed).
func (d *detector) DieVerified(e domain.ContainerEvent, ctr domain.Container, inspectErr error) []Alert {
	oom := d.oom[e.ID]
	delete(d.oom, e.ID)
	if inspectErr != nil || ctr.IsRunning() {
		return nil
	}
	body := "on " + d.system
	if e.ExitCode != "" {
		body = "exit code " + e.ExitCode + " " + body
	}
	if oom {
		body = "killed: out of memory. " + body
	}
	if alert, ok := d.alert("die", e, name(e)+" stopped unexpectedly", body, notify.High); ok {
		return []Alert{alert}
	}
	return nil
}

func (d *detector) alert(kind string, e domain.ContainerEvent, title, body string, priority notify.Priority) (Alert, bool) {
	key := kind + "\x00" + e.ID.ID
	now := d.now()
	if last, ok := d.lastAlert[key]; ok && now.Sub(last) < alertCooldown {
		return Alert{}, false
	}
	d.lastAlert[key] = now
	return Alert{Container: e.ID, Title: title, Body: body, Priority: priority}, true
}

// stopSignalExit reports exit codes that mean the container was asked to
// stop: SIGINT (130), SIGKILL after a stop timeout (137), SIGTERM (143).
// Podman's stop sends only die, with no kill or stop event, so the exit code
// is the only signal. An out-of-memory kill also exits 137 but is preceded
// by an oom event, which the caller checks first.
func stopSignalExit(code string) bool {
	return code == "130" || code == "137" || code == "143"
}

func name(e domain.ContainerEvent) string {
	if e.Name != "" {
		return e.Name
	}
	if len(e.ID.ID) > 12 {
		return e.ID.ID[:12]
	}
	return e.ID.ID
}
