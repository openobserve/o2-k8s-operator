package webhook

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
)

// SLOValidator validates OpenObserveSLO resources
type SLOValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates an SLO on create and spec update; deletion is handled by the controller's finalizer.
func (v *SLOValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}
	if req.Operation != "CREATE" && req.Operation != "UPDATE" {
		return admission.Allowed("")
	}
	slo := &o2operator.OpenObserveSLO{}
	if err := v.decoder.Decode(req, slo); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !slo.DeletionTimestamp.IsZero() {
		return admission.Allowed("")
	}
	var old *o2operator.OpenObserveSLO
	if req.Operation == "UPDATE" {
		old = &o2operator.OpenObserveSLO{}
		if err := v.decoder.DecodeRaw(req.OldObject, old); err != nil {
			old = nil
		} else if equality.Semantic.DeepEqual(old.Spec, slo.Spec) {
			return admission.Allowed("")
		}
	}
	if errs := sloSpecErrors(slo); len(errs) > 0 {
		return admission.Denied("Validation failed:\n" + strings.Join(errs, "\n"))
	}
	config, err := configref.Get(ctx, v.Client, slo.Spec.ConfigRef, slo.Namespace)
	if err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if _, err := configref.ReadCredentials(ctx, v.Client, config); err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	errs, warnings := v.queryIssues(ctx, slo, old, config)
	if len(errs) > 0 {
		return admission.Denied("Validation failed:\n" + strings.Join(errs, "\n")).WithWarnings(warnings...)
	}
	return admission.Allowed("").WithWarnings(warnings...)
}

// queryIssues checks the SLO's new or changed queries with the server; a client or organization failure only warns.
func (v *SLOValidator) queryIssues(ctx context.Context, slo, old *o2operator.OpenObserveSLO, config *o2operator.OpenObserveConfig) ([]string, []string) {
	var baseline, queries []serverQuery
	if old != nil {
		baseline = queryBaseline(sloQueries(old), old.Spec.ConfigRef, slo.Spec.ConfigRef, old.Spec.Org, slo.Spec.Org)
	}
	for _, q := range sloQueries(slo) {
		if !containsQuery(baseline, q) {
			queries = append(queries, q)
		}
	}
	if len(queries) == 0 || !queryValidationOn() {
		return nil, nil
	}
	c, err := configref.NewClient(ctx, v.Client, config)
	if err != nil {
		return nil, []string{"the SLO's queries were not checked with OpenObserve and are accepted as is: " + err.Error()}
	}
	// The organization lookup shares the query checks' budget, so the whole validation ends within it.
	ctx, cancel := context.WithTimeout(ctx, queryValidationBudget)
	defer cancel()
	orgName := slo.Spec.Org
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	org, err := c.ResolveOrgIdentifier(ctx, orgName)
	if err != nil {
		return nil, []string{"the SLO's queries were not checked with OpenObserve and are accepted as is: " + err.Error()}
	}
	return checkQueries(ctx, c, org, queries, nil)
}

// sloSpecErrors returns what OpenObserve refuses in an SLO spec, checked the way the server's validate_slo does.
func sloSpecErrors(slo *o2operator.OpenObserveSLO) []string {
	var errs []string
	s := slo.Spec
	if strings.TrimSpace(s.Name) == "" || len(s.Name) > 256 {
		errs = append(errs, "spec.name: must be 1 to 256 characters")
	}
	if math.IsNaN(s.Target) || s.Target <= 0 || s.Target >= 100 {
		errs = append(errs, fmt.Sprintf("spec.target: %v must be above 0 and below 100; a 100%% target leaves no error budget", s.Target))
	} else if math.Round(s.Target*1000)/1000 != s.Target {
		errs = append(errs, fmt.Sprintf("spec.target: %v has more than three decimals", s.Target))
	}
	switch s.WindowSecs {
	case 604800, 2592000, 7776000:
	default:
		errs = append(errs, fmt.Sprintf("spec.windowSecs: %d is not 604800 (7 days), 2592000 (30 days) or 7776000 (90 days)", s.WindowSecs))
	}
	slice := s.SliceIntervalSecs
	if slice == 0 {
		slice = 300
	}
	grouped := len(s.GroupBy) > 0
	switch {
	case slice != 60 && slice != 300:
		errs = append(errs, fmt.Sprintf("spec.sliceIntervalSecs: %d must be 60 or 300", slice))
	case grouped && slice != 300:
		errs = append(errs, "spec.sliceIntervalSecs: a grouped SLO (spec.groupBy) is measured in 300-second slices")
	}
	return append(errs, sliErrors(s.SLI, grouped)...)
}

// sliErrors checks that exactly one indicator shape is set and complete.
func sliErrors(sli o2operator.SLOIndicator, grouped bool) []string {
	var errs []string
	set := 0
	for _, present := range []bool{sli.Count != nil, sli.TimeSlice != nil, sli.Alert != nil} {
		if present {
			set++
		}
	}
	if set != 1 {
		return []string{"spec.sli: set exactly one of count, timeSlice and alert"}
	}
	switch {
	case sli.Count != nil:
		c := sli.Count
		sources := 0
		for _, present := range []bool{c.SingleQuery != nil, c.DualQuery != nil, c.PromQL != nil} {
			if present {
				sources++
			}
		}
		if sources != 1 {
			errs = append(errs, "spec.sli.count: set exactly one of singleQuery, dualQuery and promql")
		}
		if q := c.SingleQuery; q != nil && (q.Stream == "" || q.StreamType == "" || strings.TrimSpace(q.GoodExpr) == "") {
			errs = append(errs, "spec.sli.count.singleQuery: stream, streamType and goodExpr are required")
		}
		if q := c.DualQuery; q != nil {
			for i, cq := range []o2operator.SLOCountQuery{q.Good, q.Total} {
				if cq.Stream == "" || cq.StreamType == "" || strings.TrimSpace(cq.SQL) == "" {
					errs = append(errs, fmt.Sprintf("spec.sli.count.dualQuery.%s: stream, streamType and sql are required", []string{"good", "total"}[i]))
				}
			}
		}
		if q := c.PromQL; q != nil && (strings.TrimSpace(q.Good) == "" || strings.TrimSpace(q.Total) == "") {
			errs = append(errs, "spec.sli.count.promql: good and total are required")
		}
	case sli.TimeSlice != nil:
		ts := sli.TimeSlice
		if strings.TrimSpace(ts.Query) == "" {
			errs = append(errs, "spec.sli.timeSlice.query: an empty aggregate would freeze the SLO")
		}
		switch ts.Comparator {
		case ">", ">=", "<", "<=":
		default:
			errs = append(errs, "spec.sli.timeSlice.comparator: use >, >=, < or <=; a slice with no value is a gap, so equality has no meaning")
		}
		if math.IsNaN(ts.Threshold) || math.IsInf(ts.Threshold, 0) {
			errs = append(errs, "spec.sli.timeSlice.threshold: must be a finite number")
		}
		if ts.QueryLanguage == "prom_ql" && ts.StreamType != "metrics" {
			errs = append(errs, "spec.sli.timeSlice: prom_ql queries read metrics streams only")
		}
		if ts.QueryLanguage == "prom_ql" && strings.TrimSpace(ts.Scope) != "" {
			errs = append(errs, "spec.sli.timeSlice.scope: only applies to sql queries")
		}
		if ts.AbsentIsBad && grouped {
			errs = append(errs, "spec.sli.timeSlice.absentIsBad: not supported on a grouped SLO; a group absent from a whole pass cannot be filled")
		}
	case sli.Alert != nil:
		if (sli.Alert.AlertRef == "") == (sli.Alert.AlertID == "") {
			errs = append(errs, "spec.sli.alert: set exactly one of alertRef (an Alert resource in this namespace) and alertId")
		}
		if grouped {
			errs = append(errs, "spec.groupBy: an alert indicator cannot be grouped; the alert's history has one record per run, not per group")
		}
	}
	return errs
}

// InjectDecoder injects the decoder
func (v *SLOValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}
