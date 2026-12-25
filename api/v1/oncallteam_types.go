package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// OpenObserveOncallTeamSpec defines the desired state of an OpenObserve on-call team
type OpenObserveOncallTeamSpec struct {
	// ConfigRef references the OpenObserveConfig containing connection details
	// +kubebuilder:validation:Required
	ConfigRef ConfigReference `json:"configRef"`

	// Org is the organization to create the team in; defaults to the Config's organization
	// +optional
	Org string `json:"org,omitempty"`

	// Name is the team's name, unique in the organization
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=200
	Name string `json:"name"`

	// Timezone is the IANA timezone the team's schedule and restrictions are read in
	// +kubebuilder:default=UTC
	// +optional
	Timezone string `json:"timezone,omitempty"`

	// Description is free text about the team
	// +optional
	Description string `json:"description,omitempty"`

	// Members are the team's people, users of the organization; members not listed are removed
	// +optional
	Members []OncallPerson `json:"members,omitempty"`

	// Schedule replaces the team's rotations when set; unset leaves the schedule to OpenObserve
	// +optional
	Schedule *OncallSchedule `json:"schedule,omitempty"`

	// EscalationPolicy replaces the team's escalation policy when set; unset leaves the server's
	// +optional
	EscalationPolicy *OncallEscalationPolicy `json:"escalationPolicy,omitempty"`

	// Channel gives the team a channel of its own when set; unset leaves the server's
	// +optional
	Channel *OncallChannel `json:"channel,omitempty"`

	// Adopt takes over an existing team with the same name instead of reporting OncallTeamExists
	// +kubebuilder:default=false
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ManagementPolicy is Enforce, the default, which writes to OpenObserve, or DryRun, which writes nothing and records status.plannedChanges
	// +kubebuilder:validation:Enum=Enforce;DryRun
	// +optional
	ManagementPolicy string `json:"managementPolicy,omitempty"`
}

// OncallPerson is a user of the organization, by email or by an email kept in a Secret
type OncallPerson struct {
	// Email is the user's email
	// +optional
	Email string `json:"email,omitempty"`

	// EmailFrom reads the email from a Secret key in the same namespace
	// +optional
	EmailFrom *OncallSecretKeyRef `json:"emailFrom,omitempty"`
}

// OncallSecretKeyRef selects a key of a Secret in the resource's namespace
type OncallSecretKeyRef struct {
	// Name is the Secret's name
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Key is the key in the Secret
	// +kubebuilder:validation:MinLength=1
	Key string `json:"key"`
}

// OncallSchedule is a team's rotations
type OncallSchedule struct {
	// Timezone is the IANA timezone the shift rules are read in; unset follows the team's
	// +optional
	Timezone string `json:"timezone,omitempty"`

	// Rotations are the positions that each resolve to one person at any instant
	// +optional
	Rotations []OncallRotation `json:"rotations,omitempty"`
}

// OncallRotation is one position of a schedule
type OncallRotation struct {
	// ID is a stable identifier escalation steps name the rotation by
	// +kubebuilder:validation:MinLength=1
	ID string `json:"id"`

	// Name is shown on pages and in the UI
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	Name string `json:"name"`

	// ShiftRules say who is on the position and when; the highest priority that applies wins
	// +kubebuilder:validation:MinItems=1
	ShiftRules []OncallShiftRule `json:"shiftRules"`
}

// OncallShiftRule is one layer of a rotation
type OncallShiftRule struct {
	// Name is shown on the calendar
	// +kubebuilder:default=Base
	// +optional
	Name string `json:"name,omitempty"`

	// Members are the people in handover order; each must be a member of the team
	// +kubebuilder:validation:MinItems=1
	Members []OncallPerson `json:"members"`

	// ShiftLength is how long one shift lasts, as a Go duration such as 168h or 12h30m
	ShiftLength string `json:"shiftLength"`

	// Anchor is the RFC 3339 instant the first member's shift begins
	// +kubebuilder:validation:Format=date-time
	Anchor string `json:"anchor"`

	// Priority wins over lower ones when two rules apply at once
	// +optional
	Priority int64 `json:"priority,omitempty"`

	// StartsAt is the instant before which the rule does not apply
	// +kubebuilder:validation:Format=date-time
	// +optional
	StartsAt string `json:"startsAt,omitempty"`

	// EndsAt is the instant from which the rule no longer applies
	// +kubebuilder:validation:Format=date-time
	// +optional
	EndsAt string `json:"endsAt,omitempty"`

	// Restrictions are windows of local time the rule applies in, combined with OR; none means always
	// +optional
	Restrictions []OncallRestriction `json:"restrictions,omitempty"`
}

// OncallRestriction is a window of local time
type OncallRestriction struct {
	// Days are the days the window starts on: mon to sun; unset means every day
	// +optional
	Days []string `json:"days,omitempty"`

	// StartTime is when the window starts, HH:MM from 00:00 to 23:59
	// +kubebuilder:validation:Pattern=`^([01][0-9]|2[0-3]):[0-5][0-9]$`
	StartTime string `json:"startTime"`

	// EndTime is when the window ends, HH:MM up to 24:00; earlier than startTime wraps midnight
	// +kubebuilder:validation:Pattern=`^(([01][0-9]|2[0-3]):[0-5][0-9]|24:00)$`
	EndTime string `json:"endTime"`
}

// OncallEscalationPolicy is who a team's pages reach, per priority
type OncallEscalationPolicy struct {
	// Destinations are alert destinations every page of the team is also posted to
	// +optional
	Destinations []string `json:"destinations,omitempty"`

	// L0 is how the AI SRE agent relates to the team's paging; unset keeps the server's defaults
	// +optional
	L0 *OncallL0 `json:"l0,omitempty"`

	// Rungs are the ladders per priority, at most one per priority 1 to 5
	// +kubebuilder:validation:MaxItems=5
	// +optional
	Rungs []OncallRung `json:"rungs,omitempty"`
}

// OncallL0 is the AI SRE agent's part in a team's paging
type OncallL0 struct {
	// Mode is the agent's mode per priority
	// +optional
	Mode *OncallL0Mode `json:"mode,omitempty"`

	// TriageBudgetSeconds is how long the agent may triage before people are paged, 30 to 600
	// +kubebuilder:validation:Minimum=30
	// +kubebuilder:validation:Maximum=600
	// +optional
	TriageBudgetSeconds *int64 `json:"triageBudgetSeconds,omitempty"`

	// AllowPromotion lets the agent raise a page's priority
	// +optional
	AllowPromotion *bool `json:"allowPromotion,omitempty"`

	// MaxPromotionSteps is how many levels one verdict may raise a page by
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=255
	// +optional
	MaxPromotionSteps *int64 `json:"maxPromotionSteps,omitempty"`

	// AllowDowngrade lets the agent lower a page's priority
	// +optional
	AllowDowngrade *bool `json:"allowDowngrade,omitempty"`

	// AllowSuppress lets a high confidence verdict silence the page
	// +optional
	AllowSuppress *bool `json:"allowSuppress,omitempty"`
}

// OncallL0Mode is the agent's mode per priority; p4 also covers P5
type OncallL0Mode struct {
	// P1 is parallel or off
	// +kubebuilder:validation:Enum=parallel;off
	// +optional
	P1 string `json:"p1,omitempty"`

	// P2 is parallel, gate or off
	// +kubebuilder:validation:Enum=parallel;gate;off
	// +optional
	P2 string `json:"p2,omitempty"`

	// P3 is parallel, gate or off
	// +kubebuilder:validation:Enum=parallel;gate;off
	// +optional
	P3 string `json:"p3,omitempty"`

	// P4 is only or off
	// +kubebuilder:validation:Enum=only;off
	// +optional
	P4 string `json:"p4,omitempty"`
}

// OncallRung is one priority's ladder
type OncallRung struct {
	// Priority is 1 (most urgent) to 5
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=5
	Priority int64 `json:"priority"`

	// Channels are how people are paged: email, sms, voice, slack and webhook
	// +optional
	Channels []string `json:"channels,omitempty"`

	// Steps fire in order of afterSeconds, each paging its targets at once
	// +optional
	Steps []OncallStep `json:"steps,omitempty"`
}

// OncallStep is one step of a ladder
type OncallStep struct {
	// AfterSeconds is when the step fires, counted from when the page opened
	// +kubebuilder:validation:Minimum=0
	// +optional
	AfterSeconds int64 `json:"afterSeconds,omitempty"`

	// RotationIDs page whoever is on call in these rotations
	// +optional
	RotationIDs []string `json:"rotationIds,omitempty"`

	// EveryoneInRotationIDs page everyone on these rotations
	// +optional
	EveryoneInRotationIDs []string `json:"everyoneInRotationIds,omitempty"`

	// Users page these team members
	// +optional
	Users []OncallPerson `json:"users,omitempty"`

	// WholeTeam pages every member of the team
	// +optional
	WholeTeam bool `json:"wholeTeam,omitempty"`
}

// OncallChannel is the alert destinations a team's pages are posted to
type OncallChannel struct {
	// Destinations are alert destination names; empty means the team deliberately has no channel
	// +optional
	Destinations []string `json:"destinations,omitempty"`

	// SlackSameRoomDestination is one of destinations: the webhook that posts to the team's Slack room
	// +optional
	SlackSameRoomDestination string `json:"slackSameRoomDestination,omitempty"`
}

// OpenObserveOncallTeamStatus defines the observed state of an OpenObserve on-call team
type OpenObserveOncallTeamStatus struct {
	// Conditions represent the latest available observations of the team's state
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// TeamID is the ID OpenObserve assigned to the team
	// +optional
	TeamID string `json:"teamId,omitempty"`

	// Organization is the organization identifier the team lives in
	// +optional
	Organization string `json:"organization,omitempty"`

	// Members is the number of members the team had after the last sync
	// +optional
	Members int `json:"members,omitempty"`

	// Rotations is the number of rotations the team's schedule had after the last sync
	// +optional
	Rotations int `json:"rotations,omitempty"`

	// LastSyncTime is when the team was last written to OpenObserve
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// ObservedGeneration is the generation last synced
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// PlannedChanges is what Enforce would write, set only while managementPolicy is DryRun
	// +optional
	PlannedChanges *PlannedChanges `json:"plannedChanges,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=o2oncallteam

// OpenObserveOncallTeam is an OpenObserve Enterprise on-call team with its members, schedule, escalation policy and channel
type OpenObserveOncallTeam struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OpenObserveOncallTeamSpec   `json:"spec,omitempty"`
	Status OpenObserveOncallTeamStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OpenObserveOncallTeamList contains a list of OpenObserveOncallTeam
type OpenObserveOncallTeamList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OpenObserveOncallTeam `json:"items"`
}

func (in *OpenObserveOncallTeamSpec) DeepCopyInto(out *OpenObserveOncallTeamSpec) {
	*out = *in
	in.ConfigRef.DeepCopyInto(&out.ConfigRef)
	out.Members = copyPeople(in.Members)
	if in.Schedule != nil {
		s := *in.Schedule
		if in.Schedule.Rotations != nil {
			s.Rotations = make([]OncallRotation, len(in.Schedule.Rotations))
			for i, r := range in.Schedule.Rotations {
				s.Rotations[i] = r
				if r.ShiftRules != nil {
					s.Rotations[i].ShiftRules = make([]OncallShiftRule, len(r.ShiftRules))
					for j, sr := range r.ShiftRules {
						sr.Members = copyPeople(sr.Members)
						if sr.Restrictions != nil {
							sr.Restrictions = make([]OncallRestriction, len(r.ShiftRules[j].Restrictions))
							for k, w := range r.ShiftRules[j].Restrictions {
								w.Days = copySlice(w.Days)
								sr.Restrictions[k] = w
							}
						}
						s.Rotations[i].ShiftRules[j] = sr
					}
				}
			}
		}
		out.Schedule = &s
	}
	if in.EscalationPolicy != nil {
		p := *in.EscalationPolicy
		p.Destinations = copySlice(in.EscalationPolicy.Destinations)
		if l0 := in.EscalationPolicy.L0; l0 != nil {
			c := OncallL0{Mode: copyPtr(l0.Mode), TriageBudgetSeconds: copyPtr(l0.TriageBudgetSeconds), AllowPromotion: copyPtr(l0.AllowPromotion),
				MaxPromotionSteps: copyPtr(l0.MaxPromotionSteps), AllowDowngrade: copyPtr(l0.AllowDowngrade), AllowSuppress: copyPtr(l0.AllowSuppress)}
			p.L0 = &c
		}
		if in.EscalationPolicy.Rungs != nil {
			p.Rungs = make([]OncallRung, len(in.EscalationPolicy.Rungs))
			for i, r := range in.EscalationPolicy.Rungs {
				r.Channels = copySlice(r.Channels)
				if r.Steps != nil {
					steps := make([]OncallStep, len(r.Steps))
					for j, st := range r.Steps {
						st.RotationIDs = copySlice(st.RotationIDs)
						st.EveryoneInRotationIDs = copySlice(st.EveryoneInRotationIDs)
						st.Users = copyPeople(st.Users)
						steps[j] = st
					}
					r.Steps = steps
				}
				p.Rungs[i] = r
			}
		}
		out.EscalationPolicy = &p
	}
	if in.Channel != nil {
		c := *in.Channel
		c.Destinations = copySlice(in.Channel.Destinations)
		out.Channel = &c
	}
}

func (in *OpenObserveOncallTeamSpec) DeepCopy() *OpenObserveOncallTeamSpec {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOncallTeamSpec)
	in.DeepCopyInto(out)
	return out
}

// copyPeople deep-copies a list of people, keeping nil and empty apart.
func copyPeople(in []OncallPerson) []OncallPerson {
	if in == nil {
		return nil
	}
	out := make([]OncallPerson, len(in))
	for i, p := range in {
		out[i] = OncallPerson{Email: p.Email, EmailFrom: copyPtr(p.EmailFrom)}
	}
	return out
}

func (in *OpenObserveOncallTeamStatus) DeepCopyInto(out *OpenObserveOncallTeamStatus) {
	*out = *in
	out.PlannedChanges = in.PlannedChanges.DeepCopy()
	out.Conditions = copyConditions(in.Conditions)
	if in.LastSyncTime != nil {
		out.LastSyncTime = in.LastSyncTime.DeepCopy()
	}
}

func (in *OpenObserveOncallTeamStatus) DeepCopy() *OpenObserveOncallTeamStatus {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOncallTeamStatus)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOncallTeam) DeepCopyInto(out *OpenObserveOncallTeam) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

func (in *OpenObserveOncallTeam) DeepCopy() *OpenObserveOncallTeam {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOncallTeam)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOncallTeam) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *OpenObserveOncallTeamList) DeepCopyInto(out *OpenObserveOncallTeamList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]OpenObserveOncallTeam, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *OpenObserveOncallTeamList) DeepCopy() *OpenObserveOncallTeamList {
	if in == nil {
		return nil
	}
	out := new(OpenObserveOncallTeamList)
	in.DeepCopyInto(out)
	return out
}

func (in *OpenObserveOncallTeamList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
