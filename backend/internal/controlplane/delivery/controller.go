package delivery

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

type Lease struct {
	MessageID, Token uuid.UUID
	Deployment       Deployment
	Events           []Event
}

type Store interface {
	ClaimDeployment(context.Context, time.Time) (Lease, error)
	DeploymentTarget(context.Context, Deployment, Plan) (credential.KubeConfig, []byte, error)
	RecheckImages(context.Context, Deployment) error
	RecordDeployment(context.Context, Lease, Event, bool, time.Time) error
}

type Controller struct{ Store Store }

func (c Controller) Run(ctx context.Context) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		for i := 0; i < 10; i++ {
			if c.Once(ctx) != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func progress(status, code string) Event { return Event{Status: status, Code: code} }

// Reconcile at most one external mutation per lease. An intent without an
// observed result is never dispatched again, even after a worker restart.
func (c Controller) Once(ctx context.Context) error {
	l, err := c.Store.ClaimDeployment(ctx, time.Now().UTC())
	if err != nil {
		return err
	}
	work, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	d := l.Deployment
	finish := func(e Event) error { return c.Store.RecordDeployment(ctx, l, e, true, time.Now().UTC()) }
	p, err := d.FrozenPlan()
	if err != nil {
		return finish(progress("uncertain", "INVALID_SNAPSHOT"))
	}
	failure := "failed"
	if d.Status != "queued" {
		failure = "uncertain"
	}
	if !p.AllowDirect() && !p.ApprovedStaging() {
		return finish(progress(failure, "AUTHORITY_CHANGED"))
	}
	cfg, token, err := c.Store.DeploymentTarget(work, d, p)
	defer clear(token)
	if err != nil {
		return finish(progress(failure, "AUTHORITY_CHANGED"))
	}
	live := p
	live.Components = append([]PlannedComponent(nil), p.Components...)
	if err = live.Inspect(work, cfg, token); err != nil {
		return finish(progress(failure, "TARGET_UNAVAILABLE"))
	}
	component, change, outcome := nextChange(l, p, live, time.Now().UTC())
	if outcome.Status != "" {
		// A no-op recovery never reached the pre-write digest check. Running
		// replicas alone cannot prove that the original image is still pullable.
		if outcome.Status == "succeeded" && p.RestoreFrom != nil && !slices.ContainsFunc(l.Events, func(e Event) bool { return e.Code == "WRITE_INTENT" }) {
			if err = c.Store.RecheckImages(work, d); err != nil {
				return finish(progress("failed", "IMAGE_UNAVAILABLE"))
			}
		}
		return finish(outcome)
	}
	if err = c.Store.RecheckImages(work, d); err != nil {
		return finish(progress(failure, "IMAGE_UNAVAILABLE"))
	}
	client, err := cfg.Client()
	if err != nil {
		return finish(progress(failure, "TARGET_UNAVAILABLE"))
	}
	defer client.CloseIdleConnections()
	if err = live.checkAutoscalers(work, client, cfg, token); err != nil {
		if err == ErrReplicaManaged {
			return finish(progress(failure, "REPLICA_MANAGED"))
		}
		return finish(progress(failure, "TARGET_UNAVAILABLE"))
	}
	intent := Event{Status: "applying", Code: "WRITE_INTENT", Component: component.Name, Kind: change.Kind}
	if !time.Now().Before(p.ExpiresAt) {
		return finish(progress(failure, "PLAN_EXPIRED"))
	}
	if err = c.Store.RecordDeployment(work, l, intent, false, time.Now().UTC()); err != nil {
		return err
	}
	intent.Code = p.write(work, client, cfg, token, d.ID, component, change)
	if intent.Code == "REJECTED" {
		intent.Status = "failed"
	}
	return finish(intent)
}

func nextChange(l Lease, p, live Plan, now time.Time) (PlannedComponent, Change, Event) {
	d := l.Deployment
	intents := map[[2]string]bool{}
	for _, e := range l.Events {
		if e.Code == "WRITE_INTENT" {
			intents[[2]string{e.Component, e.Kind}] = true
		}
	}
	result := func(status, code string) (PlannedComponent, Change, Event) {
		return PlannedComponent{}, Change{}, progress(status, code)
	}
	var waitingFor string
	var next PlannedComponent
	var change Change
	if len(p.Components) != len(live.Components) {
		return result("uncertain", "INVALID_SNAPSHOT")
	}
	for i, c := range p.Components {
		if len(c.Changes) != 2 || len(live.Components[i].Changes) != 2 {
			return result("uncertain", "INVALID_SNAPSHOT")
		}
		for j, want := range c.Changes {
			fail := func(status, code string) (PlannedComponent, Change, Event) {
				return PlannedComponent{}, Change{}, Event{Status: status, Code: code, Component: c.Name, Kind: want.Kind}
			}
			got := live.Components[i].Changes[j]
			if got.Kind != want.Kind || got.Action == "conflict" {
				return fail("uncertain", "OWNERSHIP_CONFLICT")
			}
			sent := intents[[2]string{c.Name, want.Kind}]
			if p.Maintenance != nil {
				if want.Kind == "Service" {
					if sent || want.Action != "unchanged" || Hash(got) != Hash(want) {
						return fail("failed", "RESOURCE_CHANGED")
					}
					continue
				}
				field := p.maintenanceField()
				if field == "" || want.Action != "update" || !slices.Equal(want.Fields, []string{field}) {
					return fail("uncertain", "INVALID_SNAPSHOT")
				}
				if sent {
					template := want.TemplateDeployment
					if field == "restart" {
						template = d.ID.String()
					}
					if got.replicaManaged || got.TemplateDeployment != template || got.replicas != p.Resources.Replicas {
						return fail("uncertain", "WRITE_NOT_CONFIRMED")
					}
				} else {
					before, err := p.maintenanceUpdate(got)
					if err == ErrReplicaManaged {
						return fail("failed", "REPLICA_MANAGED")
					}
					if err != nil || got.LastDeployment == d.ID.String() || got.TemplateDeployment == d.ID.String() {
						return fail("failed", "RESOURCE_CHANGED")
					}
					got = before
				}
			}
			if sent {
				if got.Action != "unchanged" || got.LastDeployment != d.ID.String() || want.UID != "" && want.UID != got.UID {
					return fail("uncertain", "WRITE_NOT_CONFIRMED")
				}
			} else if want.Action == "unchanged" {
				if got.Action != "unchanged" || want.UID != got.UID {
					return fail("failed", "RESOURCE_CHANGED")
				}
			} else {
				if Hash(got) != Hash(want) || (want.Action != "create" && want.Action != "update") {
					return fail("failed", "RESOURCE_CHANGED")
				}
				if next.Name == "" {
					next, change = c, want
				}
				continue
			}
			if got.Kind == "Deployment" && !got.Ready && waitingFor == "" {
				waitingFor = c.Name
			}
		}
	}
	if next.Name != "" && !(waitingFor != "" && p.Maintenance != nil) {
		if !now.Before(p.ExpiresAt) {
			return result("failed", "PLAN_EXPIRED")
		}
		return next, change, Event{}
	}
	if waitingFor != "" {
		e := Event{Status: "observing", Code: "WAITING_FOR_REPLICAS", Component: waitingFor, Kind: "Deployment"}
		if !now.Before(d.CreatedAt.Add(15 * time.Minute)) {
			e.Status, e.Code = "failed", "ROLLOUT_TIMEOUT"
		}
		return PlannedComponent{}, Change{}, e
	}
	return result("succeeded", "ROLLOUT_READY")
}
