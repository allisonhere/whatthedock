package watch

import (
	"strings"
	"testing"
	"time"

	"github.com/allisonhere/whatthedock/internal/domain"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }
func ev(action string) domain.ContainerEvent {
	e := domain.ContainerEvent{ID: domain.ResourceID{Host: "local", ID: "c1"}, Action: action, Name: "radarr"}
	if action == "die" {
		e.ExitCode = "1"
	}
	return e
}

func die(code string) domain.ContainerEvent {
	e := ev("die")
	e.ExitCode = code
	return e
}

func newTestDetector() (*detector, *clock) {
	c := &clock{t: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)}
	return newDetector("local", c.now), c
}

func TestUserStopIsNotAProblem(t *testing.T) {
	d, _ := newTestDetector()
	for _, action := range []string{"kill", "die", "stop"} {
		if alerts, verify := d.Observe(ev(action)); len(alerts) != 0 || verify {
			t.Fatalf("%s: alerts=%v verify=%v, want none", action, alerts, verify)
		}
	}
}

func TestUnexpectedDieIsVerifiedThenAlerted(t *testing.T) {
	d, _ := newTestDetector()
	alerts, verify := d.Observe(ev("die"))
	if len(alerts) != 0 || !verify {
		t.Fatalf("die: alerts=%v verify=%v, want a deferred verification", alerts, verify)
	}
	// Restart policy brought it back: no alert.
	if got := d.DieVerified(ev("die"), domain.Container{State: domain.StateRunning}, nil); len(got) != 0 {
		t.Fatalf("recovered container alerted: %v", got)
	}
	got := d.DieVerified(ev("die"), domain.Container{State: domain.StateExited, Status: "exited"}, nil)
	if len(got) != 1 || !strings.Contains(got[0].Title, "radarr") || !strings.Contains(got[0].Body, "exit code 1") {
		t.Fatalf("alerts = %+v, want one stopped-unexpectedly alert", got)
	}
}

// Podman's `podman stop` sends die with exit 137/143 and no kill or stop
// event, so stop-like exit codes are treated as requested stops; exit 0 is
// a clean exit.
func TestStopLikeAndCleanExitCodesAreNotProblems(t *testing.T) {
	for _, code := range []string{"0", "130", "137", "143"} {
		d, _ := newTestDetector()
		if alerts, verify := d.Observe(die(code)); len(alerts) != 0 || verify {
			t.Fatalf("exit %s: alerts=%v verify=%v, want none", code, alerts, verify)
		}
	}
}

func TestOOMIsMentioned(t *testing.T) {
	d, _ := newTestDetector()
	d.Observe(ev("oom"))
	_, verify := d.Observe(die("137"))
	if !verify {
		t.Fatal("die after oom should be verified")
	}
	got := d.DieVerified(die("137"), domain.Container{State: domain.StateExited}, nil)
	if len(got) != 1 || !strings.Contains(got[0].Body, "out of memory") {
		t.Fatalf("alerts = %+v, want an out-of-memory note", got)
	}
}

func TestRestartLoopAlertsOnceWithinCooldown(t *testing.T) {
	d, c := newTestDetector()
	var loops int
	for i := 0; i < 6; i++ {
		alerts, _ := d.Observe(ev("die"))
		for _, a := range alerts {
			if strings.Contains(a.Title, "restart") {
				loops++
			}
		}
		d.Observe(ev("start"))
		c.advance(time.Minute)
	}
	if loops != 1 {
		t.Fatalf("restart-loop alerts = %d, want exactly 1 within the cooldown", loops)
	}
	c.advance(2 * time.Hour)
	for i := 0; i < 3; i++ {
		alerts, _ := d.Observe(ev("die"))
		loops += len(alerts)
		c.advance(time.Minute)
	}
	if loops != 2 {
		t.Fatalf("after cooldown: alerts = %d, want a second one", loops)
	}
}

func TestSlowRestartsAreNotALoop(t *testing.T) {
	d, c := newTestDetector()
	for i := 0; i < 5; i++ {
		if alerts, _ := d.Observe(ev("die")); len(alerts) != 0 {
			t.Fatalf("die %d alerted a loop: %v", i, alerts)
		}
		c.advance(20 * time.Minute)
	}
}

func TestUnhealthyAlertsWithCooldown(t *testing.T) {
	d, c := newTestDetector()
	if alerts, _ := d.Observe(ev("health_status: unhealthy")); len(alerts) != 1 || !strings.Contains(alerts[0].Title, "unhealthy") {
		t.Fatalf("alerts = %+v", alerts)
	}
	c.advance(10 * time.Minute)
	if alerts, _ := d.Observe(ev("health_status: unhealthy")); len(alerts) != 0 {
		t.Fatal("repeated unhealthy alert inside the cooldown")
	}
	if alerts, _ := d.Observe(ev("health_status: healthy")); len(alerts) != 0 {
		t.Fatal("healthy is not a problem")
	}
}

func TestOOMFlagDoesNotSurviveARestart(t *testing.T) {
	d, _ := newTestDetector()
	d.Observe(ev("oom"))
	if _, verify := d.Observe(die("137")); !verify {
		t.Fatal("an OOM die should be verified")
	}
	// The restart policy brought it back, so DieVerified returns early.
	if got := d.DieVerified(die("137"), domain.Container{State: domain.StateRunning}, nil); len(got) != 0 {
		t.Fatalf("recovered container alerted: %v", got)
	}
	// Later, a Podman stop sends only a die with a stop-signal code.
	alerts, verify := d.Observe(die("143"))
	if len(alerts) != 0 || verify {
		t.Fatalf("stop-like die after an earlier OOM: alerts=%v verify=%v, want none", alerts, verify)
	}
}
