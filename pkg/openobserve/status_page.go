package openobserve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"regexp"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// defaultStatusPageConfirm is the server's confirm_failures and confirm_recovery for a new page.
const defaultStatusPageConfirm = 2

// hintHostnameTaken is the hint of a claim refused because another page of the organization claims the hostname.
const hintHostnameTaken = "another status page of this organization claims the hostname"

// statusPagesFeature classifies the status page routes, which exist only from v1.1.0 and only while synthetics are on.
var statusPagesFeature = enterpriseFeature{
	name:         "Status pages",
	missingRoute: "the server does not serve /status_pages: synthetics are switched off (ZO_SYNTHETICS_ENABLED) or it is older than v1.1.0",
}

// statusPageVisibilities maps the API's visibility numbers to the spec's names.
var statusPageVisibilities = []string{"draft", "public", "password"}

// notK8sName matches a character a Kubernetes object name cannot hold; hyphenRuns then merges the hyphens left.
var notK8sName = regexp.MustCompile(`[^a-z0-9-]`)

// hyphenRuns matches runs of hyphens in a name built by StatusPagePasswordSecretName.
var hyphenRuns = regexp.MustCompile(`-+`)

// serverIDPattern is printable ASCII with no space, as every ID OpenObserve generates is.
var serverIDPattern = regexp.MustCompile(`^[!-~]+$`)

// errAnotherStatusPage is a read answered with a page other than the one requested.
var errAnotherStatusPage = errors.New("OpenObserve returned another page than the one requested")

// statusRefusals are the refusals whose fixed hint is kept; a reply marker selects one, and the reply itself is dropped.
var statusRefusals = []struct {
	code         int
	marker, hint string
}{
	{http.StatusBadRequest, "already claimed", hintHostnameTaken},
	{http.StatusBadRequest, "is not in this org", "a component names a check that is not in this organization"},
	{http.StatusBadRequest, "password must be set", "the page has no password, so it cannot be set to visibility password"},
	{http.StatusBadRequest, "page not found", "the status page is gone"},
	{http.StatusForbidden, "folder", "the credentials cannot read the folder of a check a component names"},
}

// StatusPage is a status page as the admin API returns it; the password is never returned, only whether one is set.
type StatusPage struct {
	ID                string
	Name              string
	Slug              string
	Description       string
	Visibility        string
	PasswordSet       bool
	Noindex           bool
	ShowUptimePercent bool
	ShowTimelineBars  bool
	ShowResponseTime  bool
	ConfirmFailures   int
	ConfirmRecovery   int
	ConfirmAfterSecs  *int64
	BrandName         string
	AccentColor       string
	LogoImg           string
	FaviconImg        string
	Components        []StatusPageComponent
}

// StatusPageComponent is one row of a page: an ID is kept on update, and an empty one creates the row.
type StatusPageComponent struct {
	ID          string
	Name        string
	Description string
	CheckIDs    []string
}

// StatusPageSettings is a page update; a nil field is left as it is, and "" clears an optional string.
type StatusPageSettings struct {
	Name              *string
	Description       *string
	Visibility        *string
	Password          *string
	Noindex           *bool
	ShowUptimePercent *bool
	ShowTimelineBars  *bool
	ShowResponseTime  *bool
	ConfirmFailures   *int
	ConfirmRecovery   *int
	ConfirmAfterSecs  *int64
	BrandName         *string
	AccentColor       *string
	LogoImg           *string
	FaviconImg        *string
}

// String never shows the password, so formatting settings with %v or %+v cannot print it.
func (s StatusPageSettings) String() string {
	password := "unset"
	if s.Password != nil {
		password = "(set)"
		if *s.Password == "" {
			password = "(cleared)"
		}
	}
	visibility := "unchanged"
	if s.Visibility != nil {
		visibility = *s.Visibility
	}
	return fmt.Sprintf("StatusPageSettings{visibility: %s, password: %s}", visibility, password)
}

// GoString keeps %#v as redacted as %v.
func (s StatusPageSettings) GoString() string { return s.String() }

func (s StatusPageSettings) wire() (statusSettingsWire, error) {
	w := statusSettingsWire{
		Name: s.Name, Description: s.Description, Password: s.Password, Noindex: s.Noindex, ShowUptimePercent: s.ShowUptimePercent,
		ShowTimelineBars: s.ShowTimelineBars, ShowResponseTime: s.ShowResponseTime, ConfirmFailures: s.ConfirmFailures,
		ConfirmRecovery: s.ConfirmRecovery, ConfirmAfterSecs: s.ConfirmAfterSecs, BrandName: s.BrandName, AccentColor: s.AccentColor,
		LogoImg: s.LogoImg, FaviconImg: s.FaviconImg,
	}
	if s.Visibility != nil {
		n, err := statusPageVisibilityNumber(*s.Visibility)
		if err != nil {
			return w, err
		}
		w.Visibility = &n
	}
	return w, nil
}

// carriesPassword reports whether the settings send a page password, whose reply is then never read.
func (s StatusPageSettings) carriesPassword() bool {
	return s.Password != nil && *s.Password != ""
}

// StatusPageAPIError is a failed status page or domain call: the HTTP status and fixed text, never OpenObserve's reply.
type StatusPageAPIError struct {
	Code int
	// Missing is set only for a 404 that a list from the same server confirmed.
	Missing bool
	// Hint is fixed text for a refusal the client recognizes.
	Hint string
}

func (e *StatusPageAPIError) Error() string {
	msg := statusCodeText(e.Code)
	if e.Missing {
		msg = "not found"
	}
	if e.Hint != "" {
		msg += ": " + e.Hint
	}
	return fmt.Sprintf("API error (status %d): %s", e.Code, msg)
}

// statusPageWire is a page as the API sends it.
type statusPageWire struct {
	ID                string                `json:"id"`
	Name              string                `json:"name"`
	Slug              string                `json:"slug"`
	Description       *string               `json:"description"`
	Visibility        *int                  `json:"visibility"`
	PasswordSet       *bool                 `json:"password_set"`
	Noindex           bool                  `json:"noindex"`
	ShowUptimePercent bool                  `json:"show_uptime_percent"`
	ShowTimelineBars  bool                  `json:"show_timeline_bars"`
	ShowResponseTime  bool                  `json:"show_response_time"`
	ConfirmFailures   int                   `json:"confirm_failures"`
	ConfirmRecovery   int                   `json:"confirm_recovery"`
	ConfirmAfterSecs  *int64                `json:"confirm_after_secs"`
	BrandName         *string               `json:"brand_name"`
	AccentColor       *string               `json:"accent_color"`
	LogoImg           *string               `json:"logo_img"`
	FaviconImg        *string               `json:"favicon_img"`
	Components        []statusComponentWire `json:"components"`
}

func (w statusPageWire) page() StatusPage {
	p := StatusPage{
		ID: w.ID, Name: w.Name, Slug: w.Slug, Description: deref(w.Description), PasswordSet: w.PasswordSet != nil && *w.PasswordSet,
		Noindex: w.Noindex, ShowUptimePercent: w.ShowUptimePercent, ShowTimelineBars: w.ShowTimelineBars,
		ShowResponseTime: w.ShowResponseTime, ConfirmFailures: w.ConfirmFailures, ConfirmRecovery: w.ConfirmRecovery,
		ConfirmAfterSecs: w.ConfirmAfterSecs, BrandName: deref(w.BrandName), AccentColor: deref(w.AccentColor),
		LogoImg: deref(w.LogoImg), FaviconImg: deref(w.FaviconImg), Visibility: statusPageVisibilities[0],
	}
	if w.Visibility != nil && *w.Visibility >= 0 && *w.Visibility < len(statusPageVisibilities) {
		p.Visibility = statusPageVisibilities[*w.Visibility]
	}
	for _, c := range w.Components {
		p.Components = append(p.Components, StatusPageComponent{ID: c.ID, Name: c.Name, Description: deref(c.Description), CheckIDs: c.CheckIDs})
	}
	return p
}

// readError says why a page read cannot be acted on: no page, another page, or a field a write or publish depends on missing.
func (w *statusPageWire) readError(id string, withComponents bool) error {
	switch {
	case w == nil:
		return errors.New("OpenObserve returned no page")
	case w.ID != id:
		return errAnotherStatusPage
	case w.Name == "" || w.Slug == "":
		return errors.New("OpenObserve returned the page without its name or slug")
	case w.Visibility == nil || w.PasswordSet == nil:
		return errors.New("OpenObserve returned the page without its visibility or password state")
	case *w.Visibility < 0 || *w.Visibility >= len(statusPageVisibilities):
		return errors.New("OpenObserve returned a visibility that is not draft, public or password")
	case !withComponents:
		return nil
	case w.Components == nil:
		return errors.New("OpenObserve returned the page without its components")
	}
	for i, comp := range w.Components {
		// A missing list reads as no checks, which would hide checks the spec removed.
		if !IsValidServerID(comp.ID) || comp.Name == "" || comp.CheckIDs == nil {
			return fmt.Errorf("OpenObserve returned component %d without a valid id, its name or its check ids", i)
		}
	}
	return nil
}

// statusComponentWire is a component as the API sends and takes it.
type statusComponentWire struct {
	ID          string   `json:"id,omitempty"`
	Name        string   `json:"name"`
	Description *string  `json:"description,omitempty"`
	CheckIDs    []string `json:"check_ids"`
}

// statusSettingsWire is the PUT body; omitted fields are kept by the server.
type statusSettingsWire struct {
	Name              *string `json:"name,omitempty"`
	Description       *string `json:"description,omitempty"`
	Visibility        *int    `json:"visibility,omitempty"`
	Password          *string `json:"password,omitempty"`
	Noindex           *bool   `json:"noindex,omitempty"`
	ShowUptimePercent *bool   `json:"show_uptime_percent,omitempty"`
	ShowTimelineBars  *bool   `json:"show_timeline_bars,omitempty"`
	ShowResponseTime  *bool   `json:"show_response_time,omitempty"`
	ConfirmFailures   *int    `json:"confirm_failures,omitempty"`
	ConfirmRecovery   *int    `json:"confirm_recovery,omitempty"`
	ConfirmAfterSecs  *int64  `json:"confirm_after_secs,omitempty"`
	BrandName         *string `json:"brand_name,omitempty"`
	AccentColor       *string `json:"accent_color,omitempty"`
	LogoImg           *string `json:"logo_img,omitempty"`
	FaviconImg        *string `json:"favicon_img,omitempty"`
}

// ListStatusPages lists the organization's pages without their components.
func (c *Client) ListStatusPages(ctx context.Context, org string) ([]StatusPage, error) {
	resp, err := c.statusCall(ctx, statusPagesFeature, http.MethodGet, statusPagesURL(c.BaseURL, org), nil, false)
	if err != nil {
		return nil, fmt.Errorf("failed to list status pages: %w", c.routeNotFound(ctx, statusPagesFeature, err))
	}
	var out *struct {
		Pages *[]statusPageWire `json:"pages"`
		Total *int              `json:"total"`
	}
	if json.Unmarshal(resp, &out) != nil {
		return nil, errors.New("failed to list status pages: OpenObserve's reply is not a page list")
	}
	// OpenObserve never paginates this list (total is its length), so a short one is a broken reply that could hide a taken name.
	switch {
	case out == nil || out.Pages == nil:
		return nil, errors.New("failed to list status pages: OpenObserve returned no pages array")
	case out.Total != nil && *out.Total != len(*out.Pages):
		return nil, fmt.Errorf("failed to list status pages: OpenObserve returned %d of %d pages", len(*out.Pages), *out.Total)
	}
	pages := make([]StatusPage, 0, len(*out.Pages))
	seen := make(map[string]bool, len(*out.Pages))
	for _, p := range *out.Pages {
		// A page without its name would miss a name lookup, and a repeated ID can hide a page the reply left out.
		if !IsValidServerID(p.ID) || p.Name == "" || seen[p.ID] {
			return nil, errors.New("failed to list status pages: OpenObserve returned a page without a valid, unique id or without its name")
		}
		seen[p.ID] = true
		pages = append(pages, p.page())
	}
	return pages, nil
}

// GetStatusPage reads a page with its components; a page the list confirms gone is an error IsNotFoundError recognizes,
// and a reply for another page or without its components is an error too.
func (c *Client) GetStatusPage(ctx context.Context, org, id string) (*StatusPage, error) {
	return c.readStatusPage(ctx, org, id, true)
}

// GetStatusPageState reads a page's identity, visibility and password state, accepting a reply without its components.
func (c *Client) GetStatusPageState(ctx context.Context, org, id string) (*StatusPage, error) {
	return c.readStatusPage(ctx, org, id, false)
}

// CreateStatusPage creates a draft page; the server assigns its ID and slug, and names are not unique.
func (c *Client) CreateStatusPage(ctx context.Context, org, name, description string) (*StatusPage, error) {
	body := map[string]string{"name": name}
	if description != "" {
		body["description"] = description
	}
	resp, err := c.statusCall(ctx, statusPagesFeature, http.MethodPost, statusPagesURL(c.BaseURL, org), body, false)
	if err != nil {
		return nil, fmt.Errorf("failed to create status page %q: %w", name, c.routeNotFound(ctx, statusPagesFeature, err))
	}
	var out *statusPageWire
	// The reply must be a new draft page of the requested name; anything else is not this create's page.
	if json.Unmarshal(resp, &out) != nil || out == nil || !IsValidServerID(out.ID) || out.Name != name ||
		(out.Visibility != nil && *out.Visibility != 0) {
		return nil, fmt.Errorf("OpenObserve's reply to the create of status page %q is not a new draft page of that name", name)
	}
	p := out.page()
	return &p, nil
}

// UpdateStatusPage applies the settings that are set and returns the page without its components; when a password is
// sent, the reply is never read: only its status counts, and the page returned is read again without the password.
func (c *Client) UpdateStatusPage(ctx context.Context, org, id string, s StatusPageSettings) (*StatusPage, error) {
	if !IsValidServerID(id) {
		return nil, errors.New("failed to update status page: the id is not a valid OpenObserve id")
	}
	body, err := s.wire()
	if err != nil {
		return nil, err
	}
	resp, err := c.statusCall(ctx, statusPagesFeature, http.MethodPut, statusPageURL(c.BaseURL, org, id), body, s.carriesPassword())
	if err != nil {
		return nil, fmt.Errorf("failed to update status page %s: %w", id, c.pageNotFound(ctx, org, id, err))
	}
	if s.carriesPassword() {
		p, err := c.GetStatusPageState(ctx, org, id)
		if err != nil {
			return nil, fmt.Errorf("status page %s was sent its settings, but reading it back failed: %w", id, err)
		}
		return p, nil
	}
	var out *statusPageWire
	if json.Unmarshal(resp, &out) != nil {
		return nil, fmt.Errorf("failed to update status page %s: OpenObserve's reply is not a page", id)
	}
	if err := out.readError(id, false); err != nil {
		return nil, fmt.Errorf("failed to update status page %s: %w", id, err)
	}
	p := out.page()
	return &p, nil
}

// PutStatusPageComponents replaces the page's components in display order; omitted ones are deleted with their history.
func (c *Client) PutStatusPageComponents(ctx context.Context, org, id string, comps []StatusPageComponent) error {
	if !IsValidServerID(id) {
		return errors.New("failed to set the components of a status page: the id is not a valid OpenObserve id")
	}
	wire := make([]statusComponentWire, 0, len(comps))
	for _, comp := range comps {
		w := statusComponentWire{ID: comp.ID, Name: comp.Name, CheckIDs: nonNilStrings(comp.CheckIDs)}
		if comp.Description != "" {
			w.Description = &comp.Description
		}
		wire = append(wire, w)
	}
	body := map[string]interface{}{"components": wire}
	if _, err := c.statusCall(ctx, statusPagesFeature, http.MethodPut, statusPageURL(c.BaseURL, org, id)+"/components", body, false); err != nil {
		return fmt.Errorf("failed to set the components of status page %s: %w", id, c.pageNotFound(ctx, org, id, err))
	}
	return nil
}

// DeleteStatusPage deletes a page, which also releases its custom domains; one a list confirms gone counts as deleted.
func (c *Client) DeleteStatusPage(ctx context.Context, org, id string) error {
	if !IsValidServerID(id) {
		return errors.New("failed to delete status page: the id is not a valid OpenObserve id")
	}
	if _, err := c.statusCall(ctx, statusPagesFeature, http.MethodDelete, statusPageURL(c.BaseURL, org, id), nil, false); err != nil {
		err = c.pageNotFound(ctx, org, id, err)
		if IsNotFoundError(err) {
			return nil
		}
		return fmt.Errorf("failed to delete status page %s: %w", id, err)
	}
	return nil
}

// StatusPageSpecFromServer maps a page read with its components to a StatusPage spec; components name their checks by ID.
func StatusPageSpecFromServer(p *StatusPage) (o2operator.OpenObserveStatusPageSpec, []ExportNote) {
	display := func(v bool) *bool { return &v }
	spec := o2operator.OpenObserveStatusPageSpec{
		Name: p.Name, Description: p.Description, Visibility: p.Visibility, ConfirmFailures: int32(p.ConfirmFailures),
		ConfirmRecovery: int32(p.ConfirmRecovery), ConfirmAfterSecs: p.ConfirmAfterSecs,
		Display: &o2operator.StatusPageDisplay{Noindex: display(p.Noindex), ShowUptimePercent: display(p.ShowUptimePercent),
			ShowTimelineBars: display(p.ShowTimelineBars), ShowResponseTime: display(p.ShowResponseTime)},
	}
	if p.BrandName != "" || p.AccentColor != "" || p.LogoImg != "" || p.FaviconImg != "" {
		spec.Branding = &o2operator.StatusPageBranding{BrandName: p.BrandName, AccentColor: p.AccentColor, LogoImage: p.LogoImg, FaviconImage: p.FaviconImg}
	}
	for _, c := range p.Components {
		comp := o2operator.StatusPageComponent{Name: c.Name, Description: c.Description}
		if len(c.CheckIDs) > 0 {
			comp.SyntheticIDs = append([]string(nil), c.CheckIDs...)
		}
		spec.Components = append(spec.Components, comp)
	}
	var notes []ExportNote
	if p.Visibility == "password" {
		secret := StatusPagePasswordSecretName(p.Name, p.ID)
		spec.PasswordSecretRef = &o2operator.StatusPageSecretKeyRef{Name: secret, Key: "password"}
		notes = append(notes, ExportNote{Path: []string{"passwordSecretRef"},
			Comment: "OpenObserve never returns the password: create Secret " + secret + " with key password and label " +
				o2operator.StatusPagePasswordLabel + "=true before applying; its name carries a hash of the page ID"})
	}
	return spec, notes
}

// StatusPageSettingsFromSpec is every setting of a spec with its defaults, "" for a removed optional string, and no password.
func StatusPageSettingsFromSpec(spec o2operator.OpenObserveStatusPageSpec) StatusPageSettings {
	str := func(v string) *string { return &v }
	flag := func(v *bool, def bool) *bool {
		if v != nil {
			def = *v
		}
		return &def
	}
	count := func(v int32) *int {
		n := int(v)
		if n == 0 {
			n = defaultStatusPageConfirm
		}
		return &n
	}
	visibility := orDefault(spec.Visibility, "draft")
	b := o2operator.StatusPageBranding{}
	if spec.Branding != nil {
		b = *spec.Branding
	}
	d := o2operator.StatusPageDisplay{}
	if spec.Display != nil {
		d = *spec.Display
	}
	var after *int64
	if spec.ConfirmAfterSecs != nil {
		v := *spec.ConfirmAfterSecs
		after = &v
	}
	return StatusPageSettings{
		Name: str(spec.Name), Description: str(spec.Description), Visibility: &visibility,
		Noindex: flag(d.Noindex, true), ShowUptimePercent: flag(d.ShowUptimePercent, true), ShowTimelineBars: flag(d.ShowTimelineBars, true),
		ShowResponseTime: flag(d.ShowResponseTime, false), ConfirmFailures: count(spec.ConfirmFailures), ConfirmRecovery: count(spec.ConfirmRecovery),
		ConfirmAfterSecs: after, BrandName: str(b.BrandName), AccentColor: str(b.AccentColor),
		LogoImg: str(b.LogoImage), FaviconImg: str(b.FaviconImage),
	}
}

// StatusPagePasswordSecretName is the Secret an export names for a password page: the page name as a Kubernetes name, the
// first 8 hex digits of the SHA-256 of the page ID, and -password, so a Secret made for one page never unlocks another.
func StatusPagePasswordSecretName(name, id string) string {
	base := strings.Trim(hyphenRuns.ReplaceAllString(notK8sName.ReplaceAllString(strings.ToLower(name), "-"), "-"), "-")
	if len(base) > 63 {
		base = strings.TrimRight(base[:63], "-")
	}
	if base == "" {
		sum := sha256.Sum256([]byte(name))
		base = "status-page-" + hex.EncodeToString(sum[:4])
	}
	sum := sha256.Sum256([]byte(id))
	suffix := "-" + hex.EncodeToString(sum[:4])
	return strings.TrimRight(base[:min(len(base), 63-len(suffix))], "-") + suffix + "-password"
}

// StatusPageVisibility returns the spec name of an API visibility number.
func StatusPageVisibility(n int) string {
	if n >= 0 && n < len(statusPageVisibilities) {
		return statusPageVisibilities[n]
	}
	return fmt.Sprintf("unknown(%d)", n)
}

// IsAnotherStatusPage reports a read that OpenObserve answered with another page than the one requested.
func IsAnotherStatusPage(err error) bool {
	return errors.Is(err, errAnotherStatusPage)
}

// IsValidServerID reports whether id can name an OpenObserve object in a URL path: printable ASCII, no space, no dot segment.
func IsValidServerID(id string) bool {
	return serverIDPattern.MatchString(id) && id != "." && id != ".."
}

// readStatusPage reads page id; withComponents also requires every component, as a write or publish decision needs.
func (c *Client) readStatusPage(ctx context.Context, org, id string, withComponents bool) (*StatusPage, error) {
	if !IsValidServerID(id) {
		return nil, errors.New("failed to read status page: the id is not a valid OpenObserve id")
	}
	resp, err := c.statusCall(ctx, statusPagesFeature, http.MethodGet, statusPageURL(c.BaseURL, org, id), nil, false)
	if err != nil {
		return nil, fmt.Errorf("failed to read status page %s: %w", id, c.pageNotFound(ctx, org, id, err))
	}
	var out *statusPageWire
	if json.Unmarshal(resp, &out) != nil {
		return nil, fmt.Errorf("failed to read status page %s: OpenObserve's reply is not a page", id)
	}
	if err := out.readError(id, withComponents); err != nil {
		return nil, fmt.Errorf("failed to read status page %s: %w", id, err)
	}
	p := out.page()
	return &p, nil
}

// statusCall sends one status page or domain request and returns the reply; an error keeps only the HTTP status, the
// classification and fixed text, and a request that carries a password returns no reply at all.
func (c *Client) statusCall(ctx context.Context, f enterpriseFeature, method, url string, body interface{}, secret bool) ([]byte, error) {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, errors.New("failed to encode the request")
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, payload)
	if err != nil {
		return nil, errors.New("failed to build the request")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, transportError(err, secret)
	}
	defer resp.Body.Close()
	raw, err := readReply(resp)
	if err != nil {
		return nil, transportError(err, true)
	}
	if resp.StatusCode >= 400 {
		return nil, c.statusFailure(ctx, f, resp.StatusCode, string(raw))
	}
	if secret {
		return nil, nil
	}
	return raw, nil
}

// statusFailure turns a refusal into a StatusPageAPIError, classified as a missing feature where the reply says so; a 404
// is left for the caller, which alone knows whether a list can confirm it.
func (c *Client) statusFailure(ctx context.Context, f enterpriseFeature, code int, reply string) error {
	apiErr := &StatusPageAPIError{Code: code}
	lower := strings.ToLower(reply)
	for _, r := range statusRefusals {
		if r.code == code && strings.Contains(lower, r.marker) {
			apiErr.Hint = r.hint
			break
		}
	}
	if code == http.StatusNotFound {
		return apiErr
	}
	return withClassification(c.classify(ctx, f, fmt.Errorf("API error (status %d): %s", code, reply)), apiErr)
}

// routeNotFound classifies a 404 from a route every server with the feature serves, such as a list or a create.
func (c *Client) routeNotFound(ctx context.Context, f enterpriseFeature, err error) error {
	var apiErr *StatusPageAPIError
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound || apiErr.Missing {
		return err
	}
	return withClassification(c.classify(ctx, f, apiErr), apiErr)
}

// pageNotFound confirms a 404 on page id's path: the page is gone only when the page list answers without it.
func (c *Client) pageNotFound(ctx context.Context, org, id string, err error) error {
	var apiErr *StatusPageAPIError
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound || apiErr.Missing {
		return err
	}
	pages, listErr := c.ListStatusPages(ctx, org)
	if listErr != nil {
		return listErr
	}
	for _, p := range pages {
		if p.ID == id {
			return &StatusPageAPIError{Code: http.StatusNotFound, Hint: "the page is listed but its route answered not found"}
		}
	}
	return &StatusPageAPIError{Code: http.StatusNotFound, Missing: true}
}

// withClassification keeps classified's kind, a missing Enterprise feature or a feature switched off, around apiErr.
func withClassification(classified error, apiErr *StatusPageAPIError) error {
	var required *EnterpriseRequiredError
	var disabled *FeatureDisabledError
	switch {
	case errors.As(classified, &required):
		return &EnterpriseRequiredError{Feature: required.Feature, Err: apiErr}
	case errors.As(classified, &disabled):
		return &FeatureDisabledError{Feature: disabled.Feature, Hint: disabled.Hint, Err: apiErr}
	}
	return apiErr
}

// transportError keeps whether a request failed before a reply and how, never the request; secret drops even the cause.
func transportError(err error, secret bool) error {
	var netErr net.Error
	var reply *ReplyReadError
	switch {
	case errors.As(err, &reply):
		// It names the method, path and status only, so it is safe even for a request that carried the password.
		return reply
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()):
		return fmt.Errorf("the request to OpenObserve timed out: %w", context.DeadlineExceeded)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("the request to OpenObserve was cancelled: %w", context.Canceled)
	case errors.Is(err, ErrRedirect):
		// The refusal names the Location, which the server chose and which may carry tokens.
		return fmt.Errorf("OpenObserve redirected the request; set the endpoint to the final URL: %w", ErrRedirect)
	case secret:
		return errors.New("the request failed before OpenObserve replied; details are withheld because it carried the page password")
	}
	return fmt.Errorf("failed to send request: %w", err)
}

// statusCodeText is the fixed text of an HTTP status from OpenObserve.
func statusCodeText(code int) string {
	switch {
	case code == http.StatusBadRequest:
		return "OpenObserve refused the request as invalid"
	case code == http.StatusUnauthorized:
		return "OpenObserve refused the credentials"
	case code == http.StatusForbidden:
		return "OpenObserve refused access"
	case code == http.StatusNotFound:
		return "OpenObserve answered not found"
	case code == http.StatusConflict:
		return "OpenObserve reported a conflict"
	case code == http.StatusTooManyRequests:
		return "OpenObserve is limiting the request rate"
	case code >= 500:
		return "OpenObserve failed to handle the request"
	}
	return "OpenObserve refused the request"
}

// statusPageVisibilityNumber returns the API number of a visibility name.
func statusPageVisibilityNumber(name string) (int, error) {
	for i, v := range statusPageVisibilities {
		if v == name {
			return i, nil
		}
	}
	return 0, fmt.Errorf("unknown status page visibility %q: use draft, public or password", name)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func statusPagesURL(base, org string) string {
	return orgURL(base, org, false, "/status_pages")
}

func statusPageURL(base, org, id string) string {
	return orgURL(base, org, false, "/status_pages/"+neturl.PathEscape(id))
}
