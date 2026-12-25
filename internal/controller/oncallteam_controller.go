package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const oncallTeamFinalizer = "openobserve.ai/oncallteam-finalizer"

// oncallWeekdays numbers restriction days the way the server does, Monday first.
var oncallWeekdays = map[string]int64{"mon": 0, "tue": 1, "wed": 2, "thu": 3, "fri": 4, "sat": 5, "sun": 6}

// OncallTeamReconciler reconciles an OpenObserveOncallTeam object
type OncallTeamReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=oncallteams,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=oncallteams/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=oncallteams/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Reconcile creates, updates and deletes the on-call team an OncallTeam resource declares, with its members, schedule, policy and channel.
func (r *OncallTeamReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	t := &o2operator.OpenObserveOncallTeam{}
	if err := r.Get(ctx, req.NamespacedName, t); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, t, oncallTeamFinalizer, r.dryRunKind(t)); handled {
		return result, err
	}
	if !t.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, t)
	}
	if !controllerutil.ContainsFinalizer(t, oncallTeamFinalizer) {
		controllerutil.AddFinalizer(t, oncallTeamFinalizer)
		if err := r.Update(ctx, t); err != nil {
			return ctrl.Result{}, err
		}
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, t.Spec.ConfigRef, t.Namespace, t.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, t, reason, err)
	}
	if t.Status.TeamID != "" && t.Status.ObservedGeneration == t.Generation && !resyncDue(t.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	people := &personResolver{ctx: ctx, r: r.Client, ns: t.Namespace, cache: map[string]string{}}
	members, err := people.emails("spec.members", t.Spec.Members)
	if err == nil {
		err = people.check(t)
	}
	if err != nil {
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, t, o2operator.ReasonSecretError, err)
	}
	// Every person is resolved by now, so a Secret holding an export placeholder stops the sync before the first write.
	if b := unresolvedOutbound(members, people.sources); b != nil {
		readyCondition(&t.Status.Conditions, t.Generation, metav1.ConditionFalse, b.reason, b.msg)
		if err := r.Status().Update(ctx, t); err != nil && !errors.IsConflict(err) {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: enterpriseRetry}, nil
	}

	id, action, err := r.write(ctx, t, o2, org, members, people)
	if id != "" && t.Status.TeamID == "" {
		// Record a created team at once, so a later step that fails does not leave it untracked.
		t.Status.TeamID, t.Status.Organization = id, org
	}
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		readyCondition(&t.Status.Conditions, t.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, t)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, t, o2operator.ReasonSyncFailed, err)
	}
	t.Status.TeamID, t.Status.Organization, t.Status.Members = id, org, len(members)
	if n, err := o2.GetOncallScheduleRotations(ctx, org, id); err == nil {
		t.Status.Rotations = n
	}
	t.Status.ObservedGeneration = t.Generation
	t.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&t.Status.Conditions, t.Generation, metav1.ConditionTrue, action, fmt.Sprintf("on-call team %q synced as %s", t.Spec.Name, id))
	if err := r.Status().Update(ctx, t); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("On-call team synced", "name", t.Spec.Name, "teamID", id, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// write creates, adopts or updates the team, then its members, schedule, policy and channel, in that order.
func (r *OncallTeamReconciler) write(ctx context.Context, t *o2operator.OpenObserveOncallTeam, o2 *openobserve.Client, org string, members []string, people *personResolver) (string, string, error) {
	s := t.Spec
	tz := orDefault(s.Timezone, "UTC")
	id, action := t.Status.TeamID, o2operator.ReasonUpdated
	var current *openobserve.OncallTeam
	var err error
	if id == "" {
		if current, err = o2.FindOncallTeam(ctx, org, s.Name); err != nil {
			return "", "", err
		}
		if current != nil && !s.Adopt {
			return "", "", &blocked{o2operator.ReasonOncallTeamExists, fmt.Sprintf("an on-call team named %q already exists; set spec.adopt: true to manage it", s.Name)}
		}
		if current != nil {
			action = o2operator.ReasonAdopted
		}
	} else if current, err = o2.GetOncallTeam(ctx, org, id); err != nil {
		return "", "", err
	}
	if current == nil {
		created, err := o2.CreateOncallTeam(ctx, org, s.Name, tz, s.Description, members)
		if err != nil {
			return "", "", oncallRefusal(err)
		}
		id, action = created.ID, o2operator.ReasonCreated
	} else {
		id = current.ID
		if current.Name != s.Name || current.Timezone != tz || derefString(current.Description) != s.Description {
			if err := o2.UpdateOncallTeam(ctx, org, id, s.Name, tz, s.Description); err != nil {
				return id, "", err
			}
		}
	}
	if err := syncOncallMembers(ctx, o2, org, id, members); err != nil {
		return id, "", err
	}
	if s.Schedule != nil {
		sched, err := oncallSchedule(s.Schedule, people)
		if err != nil {
			return id, "", &blocked{o2operator.ReasonInvalidSpec, err.Error()}
		}
		if err := o2.SetOncallSchedule(ctx, org, id, sched); err != nil {
			return id, "", oncallRefusal(err)
		}
	}
	if s.EscalationPolicy != nil {
		policy, err := oncallPolicy(s.EscalationPolicy, people)
		if err != nil {
			return id, "", err
		}
		if err := o2.SetOncallPolicy(ctx, org, id, policy); err != nil {
			return id, "", oncallRefusal(err)
		}
	}
	if c := s.Channel; c != nil {
		dest := nonNil(c.Destinations)
		ch := &openobserve.OncallChannel{Destinations: &dest}
		if c.SlackSameRoomDestination != "" {
			room := c.SlackSameRoomDestination
			ch.SlackSameRoomDestination = &room
		}
		if err := o2.SetOncallChannel(ctx, org, id, ch); err != nil {
			return id, "", oncallRefusal(err)
		}
	}
	return id, action, nil
}

// syncOncallMembers adds the members the team lacks and removes the ones the spec does not list; emails match ignoring case.
func syncOncallMembers(ctx context.Context, o2 *openobserve.Client, org, teamID string, want []string) error {
	have, err := o2.ListOncallMembers(ctx, org, teamID)
	if err != nil {
		return err
	}
	haveSet, wantSet := map[string]bool{}, map[string]bool{}
	for _, e := range have {
		haveSet[strings.ToLower(e)] = true
	}
	for _, e := range want {
		wantSet[strings.ToLower(e)] = true
		if !haveSet[strings.ToLower(e)] {
			if err := o2.AddOncallMember(ctx, org, teamID, e); err != nil {
				return oncallRefusal(err)
			}
		}
	}
	for _, e := range have {
		if !wantSet[strings.ToLower(e)] {
			if err := o2.RemoveOncallMember(ctx, org, teamID, e); err != nil {
				return oncallRefusal(err)
			}
		}
	}
	return nil
}

// oncallRefusal reports a 400 or 409 as the server's message, so a condition does not carry a whole response body.
func oncallRefusal(err error) error {
	if code, _ := openobserve.APIStatus(err); code == 400 || code == 409 {
		return &blocked{o2operator.ReasonRefused, "OpenObserve refused it: " + openobserve.OncallMessage(err)}
	}
	return err
}

// oncallSchedule converts a schedule spec, reading members from Secrets where they are kept.
func oncallSchedule(s *o2operator.OncallSchedule, people *personResolver) (*openobserve.OncallSchedule, error) {
	out := &openobserve.OncallSchedule{Rotations: []openobserve.OncallRotation{}}
	if s.Timezone != "" {
		tz := s.Timezone
		out.Timezone = &tz
	}
	for i, rot := range s.Rotations {
		r := openobserve.OncallRotation{ID: rot.ID, Name: rot.Name, ShiftRules: []openobserve.OncallShiftRule{}}
		for j, sr := range rot.ShiftRules {
			at := fmt.Sprintf("spec.schedule.rotations[%d].shiftRules[%d]", i, j)
			members, err := people.emails(at+".members", sr.Members)
			if err != nil {
				return nil, err
			}
			length, err := time.ParseDuration(sr.ShiftLength)
			if err != nil || length <= 0 {
				return nil, fmt.Errorf("%s.shiftLength: %q is not a positive Go duration such as 168h", at, sr.ShiftLength)
			}
			anchor, err := time.Parse(time.RFC3339, sr.Anchor)
			if err != nil {
				return nil, fmt.Errorf("%s.anchor: %w", at, err)
			}
			rule := openobserve.OncallShiftRule{Name: orDefault(sr.Name, "Base"), Members: members, ShiftMicros: length.Microseconds(),
				AnchorMicros: anchor.UnixMicro(), Priority: sr.Priority, Restrictions: []openobserve.OncallTimeWindow{}}
			if rule.StartsAt, err = optionalMicros(at+".startsAt", sr.StartsAt); err != nil {
				return nil, err
			}
			if rule.EndsAt, err = optionalMicros(at+".endsAt", sr.EndsAt); err != nil {
				return nil, err
			}
			for _, w := range sr.Restrictions {
				days := []int64{}
				for _, d := range w.Days {
					days = append(days, oncallWeekdays[d])
				}
				rule.Restrictions = append(rule.Restrictions, openobserve.OncallTimeWindow{Days: days,
					StartMinute: clockMinutes(w.StartTime), EndMinute: clockMinutes(w.EndTime)})
			}
			r.ShiftRules = append(r.ShiftRules, rule)
		}
		out.Rotations = append(out.Rotations, r)
	}
	return out, nil
}

// oncallPolicy converts an escalation policy spec; unset L0 settings take the server's defaults.
func oncallPolicy(p *o2operator.OncallEscalationPolicy, people *personResolver) (*openobserve.OncallPolicy, error) {
	out := &openobserve.OncallPolicy{Rungs: []openobserve.OncallPolicyRung{}, Destinations: nonNil(p.Destinations), L0: openobserve.OncallL0Defaults()}
	if l0 := p.L0; l0 != nil {
		if m := l0.Mode; m != nil {
			out.L0.Mode.P1, out.L0.Mode.P2 = orDefault(m.P1, out.L0.Mode.P1), orDefault(m.P2, out.L0.Mode.P2)
			out.L0.Mode.P3, out.L0.Mode.P4 = orDefault(m.P3, out.L0.Mode.P3), orDefault(m.P4, out.L0.Mode.P4)
		}
		if l0.TriageBudgetSeconds != nil {
			out.L0.TriageBudgetSeconds = *l0.TriageBudgetSeconds
		}
		if l0.MaxPromotionSteps != nil {
			out.L0.MaxPromotionSteps = *l0.MaxPromotionSteps
		}
		for _, b := range []struct {
			src *bool
			dst *bool
		}{{l0.AllowPromotion, &out.L0.AllowPromotion}, {l0.AllowDowngrade, &out.L0.AllowDowngrade}, {l0.AllowSuppress, &out.L0.AllowSuppress}} {
			if b.src != nil {
				*b.dst = *b.src
			}
		}
	}
	for i, rung := range p.Rungs {
		out.Rungs = append(out.Rungs, openobserve.OncallPolicyRung{Priority: rung.Priority, Channels: nonNil(rung.Channels), Steps: []openobserve.OncallPolicyStep{}})
		for j, st := range rung.Steps {
			targets := []openobserve.OncallPolicyTarget{}
			for _, id := range st.RotationIDs {
				targets = append(targets, openobserve.OncallPolicyTarget{Kind: "rotation", RotationID: id})
			}
			for _, id := range st.EveryoneInRotationIDs {
				targets = append(targets, openobserve.OncallPolicyTarget{Kind: "rotation", RotationID: id, Mode: "all"})
			}
			users, err := people.emails(fmt.Sprintf("spec.escalationPolicy.rungs[%d].steps[%d].users", i, j), st.Users)
			if err != nil {
				return nil, err
			}
			for _, e := range users {
				targets = append(targets, openobserve.OncallPolicyTarget{Kind: "user", Email: e})
			}
			if st.WholeTeam {
				targets = append(targets, openobserve.OncallPolicyTarget{Kind: "whole_team"})
			}
			out.Rungs[i].Steps = append(out.Rungs[i].Steps, openobserve.OncallPolicyStep{AfterMicros: st.AfterSeconds * 1_000_000, Targets: targets})
		}
	}
	return out, nil
}

// personResolver reads people's emails from the spec or from Secrets in the resource's namespace.
type personResolver struct {
	ctx     context.Context
	r       client.Client
	ns      string
	cache   map[string]string
	sources secretSources
}

// emails resolves every person of a list; a Secret that is missing or lacks the key is a reference not ready yet.
func (p *personResolver) emails(field string, people []o2operator.OncallPerson) ([]string, error) {
	out := make([]string, 0, len(people))
	for i, person := range people {
		if person.EmailFrom == nil {
			out = append(out, strings.TrimSpace(person.Email))
			continue
		}
		key := person.EmailFrom.Name + "/" + person.EmailFrom.Key
		v, ok := p.cache[key]
		if !ok {
			var err error
			at := fmt.Sprintf("%s[%d].emailFrom", field, i)
			if v, err = secretValue(p.ctx, p.r, p.ns, at, person.EmailFrom.Name, person.EmailFrom.Key); err != nil {
				return nil, err
			}
			v = strings.TrimSpace(v)
			p.cache[key] = v
			p.sources.add(at, person.EmailFrom.Name, person.EmailFrom.Key, v)
		}
		out = append(out, v)
	}
	return out, nil
}

// check resolves every person the schedule and policy name, so a missing Secret stops the sync before anything is written.
func (p *personResolver) check(t *o2operator.OpenObserveOncallTeam) error {
	if s := t.Spec.Schedule; s != nil {
		for _, rot := range s.Rotations {
			for _, sr := range rot.ShiftRules {
				if _, err := p.emails("spec.schedule.rotations[].shiftRules[].members", sr.Members); err != nil {
					return err
				}
			}
		}
	}
	if pol := t.Spec.EscalationPolicy; pol != nil {
		for _, rung := range pol.Rungs {
			for _, st := range rung.Steps {
				if _, err := p.emails("spec.escalationPolicy.rungs[].steps[].users", st.Users); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func optionalMicros(field, v string) (*int64, error) {
	if v == "" {
		return nil, nil
	}
	ts, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	micros := ts.UnixMicro()
	return &micros, nil
}

// clockMinutes converts HH:MM to minutes after midnight; 24:00 is 1440.
func clockMinutes(hhmm string) int64 {
	var h, m int64
	_, _ = fmt.Sscanf(hhmm, "%d:%d", &h, &m)
	return h*60 + m
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// finalize deletes the team, which takes its members, schedule, policy and ownership rules along.
func (r *OncallTeamReconciler) finalize(ctx context.Context, t *o2operator.OpenObserveOncallTeam) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(t, oncallTeamFinalizer) {
		return ctrl.Result{}, nil
	}
	if t.Status.TeamID != "" {
		reason, err := remoteDelete(ctx, r.Client, t.Spec.ConfigRef, t, t.Spec.Org, "on-call team", func(o2 *openobserve.Client) error {
			return o2.DeleteOncallTeam(ctx, t.Status.Organization, t.Status.TeamID)
		})
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), r.fail(ctx, t, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(t, oncallTeamFinalizer)
	return ctrl.Result{}, r.Update(ctx, t)
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func (r *OncallTeamReconciler) fail(ctx context.Context, t *o2operator.OpenObserveOncallTeam, reason string, err error) error {
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&t.Status.Conditions, t.Generation, metav1.ConditionFalse, reason, err.Error()) || t.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, t); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if isRefNotReady(err) || deleteKept(reason) {
		return nil
	}
	return err
}

// SetupWithManager sets up the controller with the Manager
func (r *OncallTeamReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveOncallTeam{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}
