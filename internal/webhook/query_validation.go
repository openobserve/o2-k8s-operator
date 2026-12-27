package webhook

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// EnvValidateQueries set to "false" turns off the server checks of Alert and SLO queries at admission.
const EnvValidateQueries = "VALIDATE_QUERIES"

// queryValidationBudget bounds every server call of one review's query validation together, well under the webhooks'
// 10s timeoutSeconds, so a server that does not answer still leaves the review time to allow the change.
var queryValidationBudget = 4 * time.Second

// serverQuery is one query a webhook checks with OpenObserve's parse-only endpoints.
type serverQuery struct {
	// path is the spec field a refusal is quoted under
	path   string
	promql bool
	text   string
	// streamType is the type SQL resolves its streams under
	streamType string
	// stream is the stream the spec names for the query, the only one allowed to have no schema yet
	stream string
}

// queryValidationOn reports whether VALIDATE_QUERIES allows the checks; unset or unreadable means on.
func queryValidationOn() bool {
	on, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(EnvValidateQueries)))
	return err != nil || on
}

// checkQueries checks each query that is new or changed since old, within queryValidationBudget; only the server's 400
// refuses, anything else warns. After a check the server did not answer, the rest are not sent.
func checkQueries(ctx context.Context, c *openobserve.Client, org string, queries, old []serverQuery) (errs, warnings []string) {
	if !queryValidationOn() || c == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, queryValidationBudget)
	defer cancel()
	unanswered := false
	for _, q := range queries {
		if strings.TrimSpace(q.text) == "" || containsQuery(old, q) {
			continue
		}
		if unanswered {
			warnings = append(warnings, q.path+" was not checked with OpenObserve and is accepted as is: the server did not answer an earlier check")
			continue
		}
		var err error
		if q.promql {
			err = c.CheckPromQL(ctx, org, q.text)
		} else {
			err = c.CheckSQL(ctx, org, q.streamType, q.text)
		}
		var rejected *openobserve.QueryRejectedError
		switch {
		case err == nil:
		case errors.As(err, &rejected) && !q.promql && rejected.Code == openobserve.ErrorCodeStreamNotFound && strings.EqualFold(rejected.Inner, q.stream):
			// The spec's own stream gets its schema on first ingest; any other stream the SQL names is a mistake.
			warnings = append(warnings, q.path+" was not checked: OpenObserve has no schema for its stream yet")
		case errors.As(err, &rejected):
			errs = append(errs, q.path+": "+rejected.Message)
		default:
			unanswered = openobserve.HTTPStatus(err) == 0
			warnings = append(warnings, fmt.Sprintf("%s was not checked with OpenObserve and is accepted as is: %s", q.path, checkFailure(err)))
		}
	}
	return errs, warnings
}

// queryBaseline is the stored object's queries an update is compared with, or none when the update moves the queries
// to another Config or organization, whose schemas may differ.
func queryBaseline(old []serverQuery, oldRef, newRef o2operator.ConfigReference, oldOrg, newOrg string) []serverQuery {
	if oldRef != newRef || oldOrg != newOrg {
		return nil
	}
	return old
}

// containsQuery reports whether qs holds q unchanged, so an update that keeps a query does not check it again.
func containsQuery(qs []serverQuery, q serverQuery) bool {
	for _, o := range qs {
		if o == q {
			return true
		}
	}
	return false
}

// checkFailure says briefly why a check gave no verdict, without the server's reply body.
func checkFailure(err error) string {
	switch code := openobserve.HTTPStatus(err); {
	case code == 404:
		return "the server has no such check (status 404), so it is probably older than it"
	case code == 401 || code == 403:
		return fmt.Sprintf("the server refused the check (status %d)", code)
	case code != 0:
		return fmt.Sprintf("the server answered status %d", code)
	case errors.Is(err, context.DeadlineExceeded):
		return "the server did not answer in time"
	}
	return "the server could not be reached: " + err.Error()
}

// alertQueries are the SQL or PromQL an alert's server-side evaluation runs.
func alertQueries(a *o2operator.OpenObserveAlert) []serverQuery {
	if a == nil {
		return nil
	}
	qc := a.Spec.QueryCondition
	switch qc.Type {
	case "sql":
		return []serverQuery{{path: "spec.queryCondition.sql", text: qc.SQL, streamType: a.Spec.StreamType, stream: a.Spec.StreamName}}
	case "promql":
		return []serverQuery{{path: "spec.queryCondition.promql", promql: true, text: qc.PromQL}}
	}
	return nil
}

// sloQueries are the dual-query SQL and the PromQL expressions of an SLO's count indicator.
func sloQueries(s *o2operator.OpenObserveSLO) []serverQuery {
	if s == nil || s.Spec.SLI.Count == nil {
		return nil
	}
	var out []serverQuery
	if q := s.Spec.SLI.Count.DualQuery; q != nil {
		out = append(out,
			serverQuery{path: "spec.sli.count.dualQuery.good.sql", text: q.Good.SQL, streamType: q.Good.StreamType, stream: q.Good.Stream},
			serverQuery{path: "spec.sli.count.dualQuery.total.sql", text: q.Total.SQL, streamType: q.Total.StreamType, stream: q.Total.Stream})
	}
	if q := s.Spec.SLI.Count.PromQL; q != nil {
		out = append(out,
			serverQuery{path: "spec.sli.count.promql.good", promql: true, text: q.Good},
			serverQuery{path: "spec.sli.count.promql.total", promql: true, text: q.Total})
	}
	return out
}
