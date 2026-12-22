package openobserve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// statusPageDomainsFeature classifies the custom domain routes, which open source builds refuse with 403.
var statusPageDomainsFeature = enterpriseFeature{
	name:     "Status page custom domains",
	required: []string{"require an enterprise license"},
	badRequest: map[string]string{
		"not enabled on this installation": "ZO_STATUS_PAGE_DOMAIN_TLS is not set",
		"being set up for this region":     "custom domains are not available in this OpenObserve Cloud region yet",
		"need an active subscription":      "the organization needs a paid OpenObserve Cloud plan",
	},
}

// statusDomainVerification maps the API's verification_state numbers to names.
var statusDomainVerification = []string{"pending", "verified", "failed"}

// statusDomainFailures maps the API's verification_failure_reason numbers to names.
var statusDomainFailures = []string{"record_missing", "value_mismatch", "dns_resolution_failed", "held_by_another_organization",
	"proof_lost", "points_at_app_host", "no_cname", "cname_elsewhere"}

// StatusPageDomain is a custom domain claim; TXTName and TXTValue are set in proxy TLS mode, CNAMETarget with built-in TLS.
type StatusPageDomain struct {
	ID                string
	Domain            string
	StatusPageID      string
	TXTName           string
	TXTValue          string
	CNAMETarget       string
	VerificationState string
	FailureReason     string
	ServingState      string
	IsHolder          bool
	VerifiedAt        *time.Time
	LastCheckedAt     *time.Time
	ExpiresAt         *time.Time
	// ReleasedAt is set on a claim the list still shows after it expired.
	ReleasedAt *time.Time
}

// statusDomainWire is a claim as the list and verify routes send it.
type statusDomainWire struct {
	ID                string  `json:"id"`
	Domain            string  `json:"domain"`
	VerificationState *int    `json:"verification_state"`
	FailureReason     *int    `json:"verification_failure_reason"`
	VerifiedAt        *int64  `json:"verified_at"`
	LastCheckedAt     *int64  `json:"last_checked_at"`
	ExpiresAt         *int64  `json:"expires_at"`
	ReleasedAt        *int64  `json:"released_at"`
	TXTName           *string `json:"txt_name"`
	VerificationToken *string `json:"verification_token"`
	CNAMETarget       *string `json:"cname_target"`
	IsHolder          bool    `json:"is_holder"`
	ServingState      string  `json:"serving_state"`
}

// DNSRecord is the record the claim asks to be published: its type, name and value, or three empty strings.
func (d StatusPageDomain) DNSRecord() (string, string, string) {
	switch {
	case d.TXTName != "":
		return "TXT", d.TXTName, d.TXTValue
	case d.CNAMETarget != "":
		return "CNAME", d.Domain, d.CNAMETarget
	}
	return "", "", ""
}

// Live reports whether the claim still holds or waits for its hostname.
func (d StatusPageDomain) Live() bool {
	return d.ReleasedAt == nil
}

// ListStatusPageDomains lists a page's claims, including ones released recently; a page the page list confirms gone is an
// error IsNotFoundError recognizes.
func (c *Client) ListStatusPageDomains(ctx context.Context, org, pageID string) ([]StatusPageDomain, error) {
	if !IsValidServerID(pageID) {
		return nil, errors.New("failed to list the domains of a status page: the page id is not a valid OpenObserve id")
	}
	resp, err := c.statusCall(ctx, statusPageDomainsFeature, http.MethodGet, statusPageURL(c.BaseURL, org, pageID)+"/domains", nil, false)
	if err != nil {
		return nil, fmt.Errorf("failed to list the domains of status page %s: %w", pageID, c.domainPageNotFound(ctx, org, pageID, err))
	}
	var out *[]statusDomainWire
	if json.Unmarshal(resp, &out) != nil {
		return nil, fmt.Errorf("failed to list the domains of status page %s: OpenObserve's reply is not a claim list", pageID)
	}
	// A null list read as empty would make a caller forget its claim and claim the hostname again.
	if out == nil {
		return nil, fmt.Errorf("failed to list the domains of status page %s: OpenObserve returned no list", pageID)
	}
	domains := make([]StatusPageDomain, 0, len(*out))
	seen := make(map[string]bool, len(*out))
	for _, d := range *out {
		if err := d.readError(""); err != nil {
			return nil, fmt.Errorf("failed to list the domains of status page %s: %w", pageID, err)
		}
		// A repeated ID can stand in for a claim the reply left out.
		if seen[d.ID] {
			return nil, fmt.Errorf("failed to list the domains of status page %s: OpenObserve listed claim %s twice", pageID, d.ID)
		}
		seen[d.ID] = true
		domains = append(domains, d.domain(pageID))
	}
	return domains, nil
}

// CreateStatusPageDomain claims a hostname for a page and returns the DNS record that proves ownership.
func (c *Client) CreateStatusPageDomain(ctx context.Context, org, pageID, domain string) (*StatusPageDomain, error) {
	if !IsValidServerID(pageID) {
		return nil, errors.New("failed to claim a domain: the page id is not a valid OpenObserve id")
	}
	resp, err := c.statusCall(ctx, statusPageDomainsFeature, http.MethodPost, statusPageURL(c.BaseURL, org, pageID)+"/domains",
		map[string]string{"domain": domain}, false)
	if err != nil {
		return nil, fmt.Errorf("failed to claim %s for status page %s: %w", domain, pageID, c.domainPageNotFound(ctx, org, pageID, err))
	}
	var out struct {
		ID          string  `json:"id"`
		Domain      string  `json:"domain"`
		TXTName     *string `json:"txt_name"`
		TXTValue    *string `json:"txt_value"`
		CNAMETarget *string `json:"cname_target"`
	}
	if json.Unmarshal(resp, &out) != nil || !IsValidServerID(out.ID) {
		return nil, fmt.Errorf("OpenObserve's reply to the claim of %s has no valid claim id", domain)
	}
	if !strings.EqualFold(out.Domain, domain) {
		return nil, fmt.Errorf("OpenObserve was asked to claim %s but returned a claim for another hostname", domain)
	}
	return &StatusPageDomain{ID: out.ID, Domain: domain, StatusPageID: pageID, TXTName: deref(out.TXTName), TXTValue: deref(out.TXTValue),
		CNAMETarget: deref(out.CNAMETarget), VerificationState: "pending", ServingState: "pending"}, nil
}

// VerifyStatusPageDomain checks the claim's record now and moves an unverified claim's expiry out by 7 days.
func (c *Client) VerifyStatusPageDomain(ctx context.Context, org, domainID string) (*StatusPageDomain, error) {
	return c.claimAction(ctx, org, domainID, "verify")
}

// CheckStatusPageDomain reads one claim by ID without extending its expiry; a released claim is returned with ReleasedAt set.
func (c *Client) CheckStatusPageDomain(ctx context.Context, org, domainID string) (*StatusPageDomain, error) {
	return c.claimAction(ctx, org, domainID, "check")
}

// DeleteStatusPageDomain releases a claim and frees its hostname; a 404 while the server serves status pages counts as deleted.
func (c *Client) DeleteStatusPageDomain(ctx context.Context, org, domainID string) error {
	if !IsValidServerID(domainID) {
		return errors.New("failed to delete a domain: the id is not a valid OpenObserve id")
	}
	_, err := c.statusCall(ctx, statusPageDomainsFeature, http.MethodDelete, statusPageDomainURL(c.BaseURL, org, domainID), nil, false)
	var apiErr *StatusPageAPIError
	if errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound && !apiErr.Missing {
		// A bare 404 can come from anything in between; the page list answering shows the route was OpenObserve's.
		if _, listErr := c.ListStatusPages(ctx, org); listErr != nil {
			return fmt.Errorf("failed to delete domain %s: %w", domainID, listErr)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to delete domain %s: %w", domainID, err)
	}
	return nil
}

// DeleteStatusPageDomainOfPage releases claim domainID of page pageID; a 404 counts as deleted only when the page's claim
// list then leaves the claim out or shows it released, or a page list confirms the page gone.
func (c *Client) DeleteStatusPageDomainOfPage(ctx context.Context, org, pageID, domainID string) error {
	if !IsValidServerID(domainID) || !IsValidServerID(pageID) {
		return errors.New("failed to delete a domain: the id is not a valid OpenObserve id")
	}
	_, err := c.statusCall(ctx, statusPageDomainsFeature, http.MethodDelete, statusPageDomainURL(c.BaseURL, org, domainID), nil, false)
	var apiErr *StatusPageAPIError
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
		if err != nil {
			return fmt.Errorf("failed to delete domain %s: %w", domainID, err)
		}
		return nil
	}
	claims, listErr := c.ListStatusPageDomains(ctx, org, pageID)
	switch {
	case IsNotFoundError(listErr):
		return nil
	case listErr != nil:
		return fmt.Errorf("failed to delete domain %s: %w", domainID, listErr)
	}
	for _, d := range claims {
		if d.ID == domainID && d.Live() {
			return fmt.Errorf("failed to delete domain %s: OpenObserve answered not found, but the page still lists the claim", domainID)
		}
	}
	return nil
}

// StatusPageDomainSpecFromServer maps a claim to a StatusPageDomain spec that names its page by ID.
func StatusPageDomainSpecFromServer(d StatusPageDomain) o2operator.OpenObserveStatusPageDomainSpec {
	return o2operator.OpenObserveStatusPageDomainSpec{StatusPageID: d.StatusPageID, Domain: d.Domain}
}

// IsStatusPageDomainGone reports a claim, or the page holding it, that a list from the same server confirmed gone.
func IsStatusPageDomainGone(err error) bool {
	if IsEnterpriseRequired(err) || IsFeatureDisabled(err) {
		return false
	}
	// Only the typed status counts: IsNotFoundError also matches "(status 404)" in the text of untyped errors.
	var apiErr *StatusPageAPIError
	return errors.As(err, &apiErr) && apiErr.Missing
}

// IsStatusPageDomainTaken reports a claim refused because another page of the organization claims the hostname.
func IsStatusPageDomainTaken(err error) bool {
	var apiErr *StatusPageAPIError
	return errors.As(err, &apiErr) && apiErr.Hint == hintHostnameTaken
}

// claimAction runs verify or check on domainID and returns the claim, which must be that claim with its state.
func (c *Client) claimAction(ctx context.Context, org, domainID, action string) (*StatusPageDomain, error) {
	if !IsValidServerID(domainID) {
		return nil, fmt.Errorf("failed to %s a domain: the id is not a valid OpenObserve id", action)
	}
	resp, err := c.statusCall(ctx, statusPageDomainsFeature, http.MethodPost, statusPageDomainURL(c.BaseURL, org, domainID)+"/"+action, nil, false)
	if err != nil {
		return nil, fmt.Errorf("failed to %s domain %s: %w", action, domainID, c.routeNotFound(ctx, statusPageDomainsFeature, err))
	}
	var out *statusDomainWire
	if json.Unmarshal(resp, &out) != nil {
		return nil, fmt.Errorf("failed to %s domain %s: OpenObserve's reply is not a claim", action, domainID)
	}
	if err := out.readError(domainID); err != nil {
		return nil, fmt.Errorf("the %s of domain %s: %w", action, domainID, err)
	}
	d := out.domain("")
	return &d, nil
}

// domainPageNotFound sorts a 404 on page pageID's domain routes: the page gone, or a server without the domain routes.
func (c *Client) domainPageNotFound(ctx context.Context, org, pageID string, err error) error {
	confirmed := c.pageNotFound(ctx, org, pageID, err)
	var apiErr *StatusPageAPIError
	// A page list already classified, such as synthetics switched off, explains the domain route's 404 too.
	if IsNotFoundError(confirmed) || IsEnterpriseRequired(confirmed) || IsFeatureDisabled(confirmed) || !errors.As(confirmed, &apiErr) ||
		apiErr.Code != http.StatusNotFound {
		return confirmed
	}
	return c.routeNotFound(ctx, statusPageDomainsFeature, err)
}

// readError says why a claim read cannot be acted on: no claim, another claim than id (when set), or no hostname or state.
func (w *statusDomainWire) readError(id string) error {
	switch {
	case w == nil || !IsValidServerID(w.ID):
		return errors.New("OpenObserve returned no claim with a valid id")
	case id != "" && w.ID != id:
		return errors.New("OpenObserve returned another claim than the one requested")
	case w.Domain == "" || w.VerificationState == nil:
		return fmt.Errorf("OpenObserve returned claim %s without its hostname or verification state", w.ID)
	}
	return nil
}

func (w statusDomainWire) domain(pageID string) StatusPageDomain {
	state := -1
	if w.VerificationState != nil {
		state = *w.VerificationState
	}
	d := StatusPageDomain{
		ID: w.ID, Domain: w.Domain, StatusPageID: pageID, TXTName: deref(w.TXTName), TXTValue: deref(w.VerificationToken),
		CNAMETarget: deref(w.CNAMETarget), IsHolder: w.IsHolder, ServingState: w.ServingState,
		VerifiedAt: microsTime(w.VerifiedAt), LastCheckedAt: microsTime(w.LastCheckedAt), ExpiresAt: microsTime(w.ExpiresAt),
		ReleasedAt: microsTime(w.ReleasedAt), VerificationState: fmt.Sprintf("unknown(%d)", state),
	}
	if state >= 0 && state < len(statusDomainVerification) {
		d.VerificationState = statusDomainVerification[state]
	}
	if r := w.FailureReason; r != nil {
		d.FailureReason = fmt.Sprintf("unknown(%d)", *r)
		if *r >= 0 && *r < len(statusDomainFailures) {
			d.FailureReason = statusDomainFailures[*r]
		}
	}
	return d
}

// microsTime converts the API's microsecond timestamps.
func microsTime(us *int64) *time.Time {
	if us == nil {
		return nil
	}
	t := time.UnixMicro(*us).UTC()
	return &t
}

func statusPageDomainURL(base, org, id string) string {
	return orgURL(base, org, false, "/status_pages/domains/"+neturl.PathEscape(id))
}
