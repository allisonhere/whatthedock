package imageupdates

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/allisonhere/whatthedock/internal/app"
	"github.com/allisonhere/whatthedock/internal/domain"
	"github.com/allisonhere/whatthedock/internal/registry"
	"github.com/opencontainers/go-digest"
)

const (
	OriginalReferenceLabel = "io.whatthedock.image-update.reference"
	OperationLabel         = "io.whatthedock.image-update.operation"
	RetentionRepository    = "whatthedock/retained-image"
)

type Member struct {
	ID                   domain.ResourceID
	Name                 string
	Image                digest.Digest
	Running, HealthCheck bool
	Mounts               []domain.Mount
}

type Plan struct {
	System            string
	SystemName        string
	Daemon            string
	Name              string
	Project, Service  string
	OriginalReference string
	Members           []Member
	Check             Result
	Data              json.RawMessage `json:",omitempty"`
	Block             string
}

type Phase string

const (
	ManifestVerified  Phase = "Registry manifest verified"
	Downloading       Phase = "Downloading approved image"
	TargetVerified    Phase = "Target image downloaded and verified"
	PreviousPreserved Phase = "Previous image preserved"
	Replacing         Phase = "Recreating workload"
	Verifying         Phase = "Verifying container state and health"
	Recovering        Phase = "Restoring previous workload"
	Finalizing        Phase = "Recording outcome"
)

type Progress struct {
	Phase Phase
	Name  string
	Pull  app.PullProgress
}

type Backend interface {
	Source
	UpdateSystemIdentity(context.Context) (string, error)
	PrepareUpdate(context.Context, Plan) (Plan, error)
	PullUpdate(context.Context, Plan, func(app.PullProgress)) error
	EnsureImage(context.Context, string, digest.Digest) error
	RetainImage(context.Context, digest.Digest, string) error
	ReleaseImage(context.Context, string) error
	ApplyUpdate(context.Context, Plan, string, digest.Digest, string) (Change, error)
	UpdateMembers(context.Context, Plan) ([]domain.Container, error)
}

type interruptedRecovery interface {
	RecoverInterruptedUpdate(context.Context, Record) error
}

type Change struct {
	Undo   func(context.Context) error
	Finish func(context.Context) error
}

type Outcome string

const (
	Pending     Outcome = "In progress"
	Succeeded   Outcome = "Successful"
	Failed      Outcome = "Failed"
	Recovered   Outcome = "Rolled back"
	Skipped     Outcome = "Skipped"
	Unattempted Outcome = "Not attempted"
	// Held is an automatic update that `whatthedock watch` didn't deploy
	// because of the vulnerability policy (Settings > Security). The
	// running workload was left alone; Failure has the reason.
	Held Outcome = "Held"
)

// HoldFinding is a critical finding that held an update.
type HoldFinding struct {
	ID, Package, Installed, Fixed string
	// From is the finding's severity in the running image when it was
	// already there at a lower severity; empty for a new finding.
	From string `json:",omitempty"`
}

// HoldDetail explains a Held record.
type HoldDetail struct {
	// Unavailable is set when the update was held because a required scan
	// couldn't run ("Scan unavailable"), not because of what it found.
	Unavailable bool          `json:",omitempty"`
	Findings    []HoldFinding `json:",omitempty"`
}

// NewHeldRecord records that plan's update was held for reason.
func NewHeldRecord(plan Plan, reason string, hold HoldDetail, now time.Time) Record {
	plan.Data = nil
	return Record{ID: operationID(), Time: now, Result: Held, Failure: reason, Plan: plan, Target: plan.Check.Remote.Configuration, Hold: &hold}
}

type Record struct {
	ID       string
	Time     time.Time
	Duration time.Duration
	Result   Outcome
	Failure  string
	Plan     Plan
	// Target is the daemon's ID for the deployed image once that is known,
	// and the registry configuration digest until then.
	Target        digest.Digest
	Retained      string
	RetainedUntil time.Time
	Verification  string
	Restored      bool
	// Hold is set on Held records.
	Hold *HoldDetail `json:",omitempty"`
}

// Deployed reports whether a container's image ID is the one this record
// deployed. Records saved by older versions have the configuration digest as
// their Target whatever ID the daemon uses, so the approved image counts too.
func (r Record) Deployed(id string) bool {
	return id != "" && id == r.Target.String() || r.Plan.Check.Remote.Matches(digest.Digest(id))
}

// ForCandidate reports whether this record deployed or held the registry image
// with this configuration, whichever digest its Target uses.
func (r Record) ForCandidate(configuration digest.Digest) bool {
	remote := r.Plan.Check.Remote
	return configuration != "" && (r.Target == configuration || remote.Configuration == configuration && remote.Matches(r.Target))
}

func (r Record) CanRollback(now time.Time) bool {
	return r.Retained != "" && !r.Restored && now.Before(r.RetainedUntil) && r.Result != Recovered
}

type DeploymentOptions struct {
	RegistryTimeout, HealthTimeout, Retention time.Duration
	AutoRollback, ContinueOnError             bool
}

type Engine struct {
	Backend  Backend
	Store    Store
	Options  DeploymentOptions
	Progress func(Progress)
}

func (e Engine) report(plan Plan, phase Phase, pull app.PullProgress) {
	if e.Progress != nil {
		e.Progress(Progress{Name: plan.Name, Phase: phase, Pull: pull})
	}
}

func (e Engine) Batch(ctx context.Context, plans []Plan) []Record {
	results := make([]Record, 0, len(plans))
	downloaded := make(map[string]bool)
	stopped := false
	for _, plan := range plans {
		result := Record{Plan: plan, Time: time.Now(), Target: plan.Check.Remote.Configuration}
		switch {
		case plan.Block != "":
			result.Result, result.Failure = Skipped, plan.Block
		case stopped || ctx.Err() != nil:
			result.Result = Unattempted
		default:
			result = e.deploy(ctx, plan, downloaded)
			stopped = result.Result == Failed && !e.Options.ContinueOnError
		}
		// Callers only need public review fields.
		result.Plan.Data = nil
		results = append(results, result)
	}
	return results
}

func (e Engine) deploy(ctx context.Context, plan Plan, downloaded map[string]bool) (result Record) {
	result = Record{Plan: plan, Time: time.Now(), Target: plan.Check.Remote.Configuration, Result: Failed}
	result.ID = operationID()
	unlock, lockErr := e.Store.Lock(plan.Daemon)
	if lockErr != nil {
		result.Failure = "another image update is active or rollback storage is unavailable"
		return
	}
	defer unlock()
	defer func() {
		result.Duration = time.Since(result.Time)
		if result.Retained == "" || result.Restored {
			result.Plan.Data = nil
		}
		if err := e.Store.Save(result); err != nil {
			result.Failure = joinFailure(result.Failure, "history could not be saved")
		}
	}()
	if result.ID == "" || len(plan.Members) == 0 || !plan.Check.Eligible() || plan.Daemon == "" {
		result.Failure = "invalid update plan"
		return
	}
	approved := plan.Check.Remote
	ref := plan.Check.Reference
	ref.Digest = approved.PlatformManifest
	timeout := e.Options.RegistryTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	registryCtx, cancel := context.WithTimeout(ctx, timeout)
	exact, err := e.Backend.ResolveUpdate(registryCtx, ref, plan.Check.Platform)
	cancel()
	if err != nil || exact.PlatformManifest != approved.PlatformManifest || exact.Configuration != approved.Configuration {
		if ctx.Err() != nil {
			result.Result, result.Failure = Skipped, "cancelled before replacement"
			return
		}
		result.Failure = "approved registry manifest could not be verified"
		return
	}
	e.report(plan, ManifestVerified, app.PullProgress{})
	key := ref.String()
	image, found := localImage(ctx, e.Backend, approved, "")
	if !found && !downloaded[key] {
		e.report(plan, Downloading, app.PullProgress{})
		pullCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		err = e.Backend.PullUpdate(pullCtx, plan, func(p app.PullProgress) { e.report(plan, Downloading, p) })
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				result.Result, result.Failure = Skipped, "cancelled during download"
				return
			}
			result.Failure = "approved image download failed"
			return
		}
		if image, found = localImage(ctx, e.Backend, approved, key); !found {
			result.Failure = "download did not match the approved manifest"
			return
		}
		downloaded[key] = true
	}
	if !found || e.Backend.EnsureImage(ctx, image.String(), image) != nil {
		result.Failure = "download did not match the approved image"
		return
	}
	result.Target = image
	e.report(plan, TargetVerified, app.PullProgress{})
	// Inspect again after the download. A stale plan cannot begin replacement.
	validation, cancel := context.WithTimeout(ctx, 30*time.Second)
	fresh, err := e.Backend.PrepareUpdate(validation, plan)
	daemon, daemonErr := e.Backend.UpdateSystemIdentity(validation)
	cancel()
	if err != nil || daemonErr != nil || daemon != plan.Daemon || fresh.Block != "" || !samePlan(plan, fresh) {
		result.Failure = "workload changed after review"
		return
	}
	if ctx.Err() != nil {
		result.Result, result.Failure = Skipped, "cancelled before replacement"
		return
	}
	result.RetainedUntil = time.Now().Add(e.retention())
	result.Retained = RetentionRepository + ":" + result.ID
	result.Result = Pending
	if err := e.Store.Save(result); err != nil {
		result.Retained = ""
		result.Result, result.Failure = Failed, "could not save rollback record"
		return
	}
	// The cancellable boundary is immediately before the retention and
	// replacement transaction. Recovery uses a separate bounded deadline.
	if ctx.Err() != nil {
		result.Retained = ""
		result.Result, result.Failure = Skipped, "cancelled before replacement"
		return
	}
	critical, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.criticalTimeout())
	defer cancel()
	if err := e.Backend.RetainImage(critical, plan.Members[0].Image, result.Retained); err != nil {
		result.Retained = ""
		result.Result, result.Failure = Failed, "previous image could not be retained"
		return
	}
	e.report(plan, PreviousPreserved, app.PullProgress{})
	e.report(plan, Replacing, app.PullProgress{})
	change, err := e.Backend.ApplyUpdate(critical, plan, image.String(), image, result.ID)
	if err != nil {
		result.Result, result.Failure = Failed, err.Error()
		e.recover(plan, change, &result)
		return
	}
	e.report(plan, Verifying, app.PullProgress{})
	verification, err := e.verify(critical, plan, image)
	if err != nil {
		result.Result, result.Failure = Failed, err.Error()
		if e.Options.AutoRollback {
			e.recover(plan, change, &result)
			return
		}
	} else {
		result.Verification = verification
		result.Result = Succeeded
	}
	e.report(plan, Finalizing, app.PullProgress{})
	if change.Finish != nil && change.Finish(critical) != nil {
		result.Failure = joinFailure(result.Failure, "replacement is in place; old container cleanup failed")
		result.Result = Failed
	}
	return
}

func (e Engine) recover(plan Plan, change Change, record *Record) {
	if change.Undo == nil {
		return
	}
	e.report(plan, Recovering, app.PullProgress{})
	ctx, cancel := context.WithTimeout(context.Background(), e.criticalTimeout())
	defer cancel()
	if change.Undo(ctx) == nil {
		record.Result, record.Restored = Recovered, true
	} else {
		record.Failure = joinFailure(record.Failure, "automatic recovery failed")
	}
}

func (e Engine) criticalTimeout() time.Duration { return 4*time.Minute + e.Options.HealthTimeout }

func (e Engine) retention() time.Duration {
	if e.Options.Retention <= 0 {
		return 7 * 24 * time.Hour
	}
	return e.Options.Retention
}

// rollbackPlan describes a rollback as an update of the workload running now
// back to image, so that an interrupted rollback can be undone like an
// interrupted update.
func rollbackPlan(plan Plan, current []domain.Container, image digest.Digest) Plan {
	plan.Members = make([]Member, 0, len(current))
	for _, ctr := range current {
		plan.Members = append(plan.Members, Member{
			ID: ctr.ID, Name: ctr.DisplayName(), Image: digest.Digest(ctr.ImageID), Running: ctr.State == domain.StateRunning,
			HealthCheck: hasHealthCheck(ctr), Mounts: ctr.Mounts,
		})
	}
	plan.Check.RunningID = plan.Members[0].Image
	plan.Check.Remote = registry.Manifest{Configuration: image}
	return plan
}

func hasHealthCheck(ctr domain.Container) bool {
	return ctr.HealthCheck != nil && len(ctr.HealthCheck.Test) > 0 && ctr.HealthCheck.Test[0] != "NONE"
}

// settleRollback drops the journal of a rollback that needs no recovery: the
// configuration may hold secrets, and the image it deployed from isn't needed.
func (e Engine) settleRollback(result *Record) {
	result.Plan.Data = nil
	if result.Retained == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if e.Backend.ReleaseImage(ctx, result.Retained) == nil {
		result.Retained = ""
	} else {
		// There is nothing left to restore; history cleanup retries the tag.
		result.Restored = true
	}
}

func (e Engine) Rollback(ctx context.Context, record Record) (result Record) {
	result = Record{ID: operationID(), Time: time.Now(), Result: Failed, Plan: record.Plan}
	result.Plan.Data = nil
	unlock := func() {}
	// unfinished is set while a failed recovery leaves the workload between
	// the two versions, which only the journal can repair.
	unfinished := false
	defer func() {
		if !unfinished {
			e.settleRollback(&result)
		}
		result.Duration = time.Since(result.Time)
		if result.ID != "" && e.Store.Save(result) != nil {
			result.Failure = joinFailure(result.Failure, "history could not be saved")
		}
		unlock()
		// Callers only need public review fields.
		result.Plan.Data = nil
	}()
	if len(record.Plan.Members) == 0 || result.ID == "" {
		result.Failure = "invalid rollback record"
		return result
	}
	release, lockErr := e.Store.Lock(record.Plan.Daemon)
	if lockErr != nil {
		result.Failure = "another image update is active or rollback storage is unavailable"
		return result
	}
	unlock = release
	if latest, err := e.Store.Load(record.ID); err != nil || latest.Restored || latest.Retained != record.Retained {
		result.Failure = "retained rollback record has changed"
		return result
	}
	result.Target = record.Plan.Members[0].Image
	if !record.CanRollback(time.Now()) || e.Backend.EnsureImage(ctx, record.Retained, result.Target) != nil {
		result.Failure = "retained rollback image is unavailable"
		return result
	}
	plan := record.Plan
	validation, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	daemon, err := e.Backend.UpdateSystemIdentity(validation)
	if err != nil || daemon == "" || daemon != plan.Daemon {
		result.Failure = "connected daemon differs from the rollback record"
		return result
	}
	current, err := e.Backend.UpdateMembers(validation, plan)
	currentMatches := err == nil && len(current) == len(plan.Members)
	for _, ctr := range current {
		currentMatches = currentMatches && record.Deployed(ctr.ImageID) && ctr.Labels[OperationLabel] == record.ID
	}
	if !currentMatches {
		recovery, ok := e.Backend.(interruptedRecovery)
		if !ok || record.Result != Pending && record.Result != Failed || ctx.Err() != nil {
			result.Failure = "current workload differs from the recorded update"
			return result
		}
		critical, stop := context.WithTimeout(context.WithoutCancel(ctx), e.criticalTimeout())
		defer stop()
		e.report(plan, Recovering, app.PullProgress{})
		if err := recovery.RecoverInterruptedUpdate(critical, record); err != nil {
			result.Failure = err.Error()
			return result
		}
		record.Restored = true
		record.Plan.Data = nil
		result.Result = Succeeded
		result.Verification = "Previous image and container state restored"
		if e.Store.Save(record) != nil {
			result.Failure = "workload restored; original history record could not be changed"
		}
		return result
	}
	if ctx.Err() != nil {
		result.Result, result.Failure = Skipped, "cancelled before rollback"
		return result
	}
	critical, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.criticalTimeout())
	defer cancel()
	result.Plan = rollbackPlan(plan, current, result.Target)
	result.Result = Pending
	result.Retained = RetentionRepository + ":" + result.ID
	result.RetainedUntil = time.Now().Add(e.retention())
	if err := e.Store.Save(result); err != nil {
		result.Retained = ""
		result.Result, result.Failure = Failed, "could not save rollback record"
		return result
	}
	if err := e.Backend.RetainImage(critical, result.Plan.Members[0].Image, result.Retained); err != nil {
		result.Result, result.Failure = Failed, "current image could not be retained"
		return result
	}
	e.report(plan, Recovering, app.PullProgress{})
	change, err := e.Backend.ApplyUpdate(critical, plan, record.Retained, result.Target, result.ID)
	if err == nil {
		result.Verification, err = e.verify(critical, plan, result.Target)
	}
	if err != nil {
		result.Result, result.Failure = Failed, err.Error()
		e.recover(plan, change, &result)
		unfinished = change.Undo != nil && !result.Restored
	} else if change.Finish != nil && change.Finish(critical) != nil {
		result.Result, result.Failure = Failed, "previous image restored; replacement cleanup failed"
	} else {
		result.Result = Succeeded
		record.Restored = true
		record.Plan.Data = nil
		if e.Store.Save(record) != nil {
			result.Failure = "workload restored; original history record could not be changed"
		}
	}
	return result
}

func (e Engine) verify(ctx context.Context, plan Plan, image digest.Digest) (string, error) {
	timeout := e.Options.HealthTimeout
	if timeout <= 0 {
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	started := time.Now()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		members, err := e.Backend.UpdateMembers(ctx, plan)
		if err != nil || len(members) != len(plan.Members) {
			return "", errors.New("workload is missing after recreation")
		}
		ready, healthy, active := true, true, false
		for _, ctr := range members {
			if !matchesMounts(ctr, plan.Members) {
				return "", errors.New("recreated workload has unexpected persistent mounts")
			}
			if ctr.ImageID != image.String() {
				return "", errors.New("recreated workload has an unexpected image")
			}
			if !plan.Members[0].Running {
				if ctr.State != domain.StateStopped && ctr.State != domain.StateExited {
					return "", errors.New("stopped workload unexpectedly started")
				}
				continue
			}
			active = true
			if !ctr.IsRunning() || ctr.Restarting || ctr.RestartCount > 0 || ctr.Health == domain.HealthUnhealthy {
				return "", errors.New("recreated workload exited, restarted or is unhealthy")
			}
			hasHealth := hasHealthCheck(ctr)
			if hasHealth && ctr.Health != domain.HealthHealthy {
				ready = false
			}
			if !hasHealth {
				healthy = false
			}
		}
		if !active {
			return "Stopped as requested", nil
		}
		if ready && healthy {
			return "Healthy", nil
		}
		if ready && time.Since(started) >= 3*time.Second {
			return "Running · no health check for one or more containers", nil
		}
		select {
		case <-ctx.Done():
			return "", errors.New("health verification timed out")
		case <-tick.C:
		}
	}
}

func samePlan(a, b Plan) bool {
	if a.System != b.System || a.Project != b.Project || a.Service != b.Service || a.OriginalReference != b.OriginalReference || len(a.Members) != len(b.Members) {
		return false
	}
	for i, member := range a.Members {
		if member.ID != b.Members[i].ID || member.Image != b.Members[i].Image || member.Running != b.Members[i].Running {
			return false
		}
	}
	return string(a.Data) == string(b.Data)
}

func operationID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(id[:])
}

func joinFailure(a, b string) string {
	if a == "" {
		return b
	}
	return fmt.Sprintf("%s. %s", a, b)
}

func ApprovedReference(plan Plan) registry.Reference {
	ref := plan.Check.Reference
	ref.Digest = plan.Check.Remote.PlatformManifest
	return ref
}

// Compare by replica name so each anonymous volume stays attached to its
// original replica. Image-declared new volumes are allowed.
func matchesMounts(ctr domain.Container, members []Member) bool {
	for _, member := range members {
		if member.Name != ctr.DisplayName() {
			continue
		}
		for _, old := range member.Mounts {
			if old.Type != "volume" && old.Type != "bind" {
				continue
			}
			matched := false
			for _, mount := range ctr.Mounts {
				if mount.Type == old.Type && mount.Destination == old.Destination && mount.ReadWrite == old.ReadWrite &&
					(old.Type == "volume" && mount.Name == old.Name || old.Type == "bind" && mount.Source == old.Source) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
		return true
	}
	return false
}
