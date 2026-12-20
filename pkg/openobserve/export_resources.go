package openobserve

import (
	"encoding/json"
	"fmt"
	neturl "net/url"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// plainMetadataKeys are destination metadata keys that hold no secret; every other key may hold one (the server's list).
var plainMetadataKeys = map[string]bool{
	"prebuilt_type": true, "render_format": true, "payload_format": true, "setup_method": true, "slack_team_id": true,
	"slack_team_name": true, "slack_channel_id": true, "slack_app_name": true, "credential_channel": true,
	"credential_username": true, "credential_euRegion": true, "credential_priority": true,
	"credential_assignmentGroup": true, "credential_resolutionCode": true, "severity": true, "source": true,
	"sourcetype": true, "hostname": true, "ddsource": true, "ddtags": true, "service": true, "_index": true,
	"converted_from_custom": true, "conversion_date": true,
}

// secretQueryKeys are URL query parameter names whose values are credentials, compared in lower case.
var secretQueryKeys = []string{"token", "key", "secret", "password", "passwd", "sig", "signature", "auth", "code", "credential"}

// secretPathHosts are webhook hosts whose URL path is itself the credential.
var secretPathHosts = []string{"hooks.slack.com", "discord.com", "discordapp.com", "webhook.office.com", "outlook.office.com", "api.telegram.org"}

// dashboardServerKeys are dashboard fields the server maintains, which an exported spec leaves out.
var dashboardServerKeys = []string{"dashboardId", "dashboard_id", "owner", "created", "updatedAt", "updated_at", "hash", "folder_id", "folderId", "title", "description"}

// TemplateSpecFromServer maps a stored alert template (GET /api/{org}/alerts/templates/{name}).
func TemplateSpecFromServer(t map[string]interface{}) o2operator.OpenObserveAlertTemplateSpec {
	spec := o2operator.OpenObserveAlertTemplateSpec{
		Name:      jsonString(t, "name"),
		Title:     jsonString(t, "title"),
		Body:      jsonString(t, "body"),
		Type:      jsonString(t, "type"),
		IsDefault: jsonBool(t, "isDefault"),
	}
	if spec.Type == "" {
		spec.Type = "http"
	}
	if kind := jsonString(t, "kind"); kind != "" && kind != "custom" {
		spec.Kind = &kind
	}
	return spec
}

// IsSystemTemplate reports whether the server ships or seeds the template (prebuilt_*, o2_default*), so an export
// of every template leaves it out.
func IsSystemTemplate(t map[string]interface{}) bool {
	name := jsonString(t, "name")
	return jsonBool(t, "isPrebuilt") || strings.HasPrefix(name, "prebuilt_") || strings.HasPrefix(name, "o2_default")
}

// FunctionSpecFromServer maps a function from GET /api/{org}/functions.
func FunctionSpecFromServer(f map[string]interface{}) o2operator.OpenObserveFunctionSpec {
	numArgs, _ := jsonInt(f, "numArgs")
	transType, _ := jsonInt(f, "transType")
	return o2operator.OpenObserveFunctionSpec{
		Name:      jsonString(f, "name"),
		Function:  jsonString(f, "function"),
		NumArgs:   int32(numArgs),
		Params:    jsonString(f, "params"),
		TransType: int32(transType),
	}
}

// FolderSpecFromServer maps a folder of folderType.
func FolderSpecFromServer(f FolderResponse, folderType string) o2operator.OpenObserveFolderSpec {
	return o2operator.OpenObserveFolderSpec{Type: folderType, Name: f.Name, Description: f.Description, Icon: f.Icon}
}

// DestinationSpecFromServer maps a stored destination, keeping secrets in clear; the notes name them for
// RedactDestinationSecrets. pipeline is true for a destination of the pipeline module.
func DestinationSpecFromServer(dest map[string]interface{}, pipeline bool) (o2operator.OpenObserveDestinationSpec, []ExportNote, error) {
	spec := o2operator.OpenObserveDestinationSpec{Name: jsonString(dest, "name"), Type: jsonString(dest, "type")}
	if spec.Type == "" {
		spec.Type = "http"
	}
	if spec.Type != "http" && spec.Type != "email" && spec.Type != "sns" {
		return spec, nil, fmt.Errorf("destination %q of type %q %w", spec.Name, spec.Type, ErrNotExportable)
	}
	var notes []ExportNote
	typeName := jsonString(dest, "destination_type_name")
	switch {
	case pipeline:
		spec.DestinationTypeName = typeName
		if typeName == "" {
			spec.DestinationTypeName = "custom"
			notes = append(notes, ExportNote{Path: []string{"destinationTypeName"}, Comment: "the server has no type name for this pipeline destination; the CRD needs one"})
		}
	default:
		spec.Template = jsonString(dest, "template")
		if typeName != "" {
			notes = append(notes, ExportNote{Path: []string{"name"}, Comment: fmt.Sprintf("prebuilt type %q: updates keep it, a new destination is created as a plain webhook", typeName)})
		}
	}
	switch spec.Type {
	case "email":
		spec.Emails = jsonStrings(dest, "emails")
	case "sns":
		spec.SNSTopicArn, spec.AWSRegion = jsonString(dest, "sns_topic_arn"), jsonString(dest, "aws_region")
	default:
		spec.URL = jsonString(dest, "url")
		spec.Method = strings.ToLower(jsonString(dest, "method"))
		spec.SkipTLSVerify = jsonBool(dest, "skip_tls_verify")
		spec.OutputFormat = dest["output_format"]
		if headers := jsonObject(dest, "headers"); len(headers) > 0 {
			spec.Headers = map[string]string{}
			for _, k := range sortedKeys(headers) {
				spec.Headers[k] = jsonString(headers, k)
				notes = append(notes, ExportNote{Path: []string{"headers", k}, Secret: true,
					Comment: "secret not exported: put the real header value here; an update keeps the server's value while this placeholder is left"})
			}
		}
		if _, changed := redactURL(spec.URL); changed {
			notes = append(notes, ExportNote{Path: []string{"url"}, Secret: true,
				Comment: "the URL carries a credential that is not exported: put the real URL here; an update keeps the server's URL while the placeholder is left"})
		}
	}
	if meta := jsonObject(dest, "metadata"); len(meta) > 0 {
		spec.Metadata = map[string]string{}
		for _, k := range sortedKeys(meta) {
			spec.Metadata[k] = jsonString(meta, k)
			if !plainMetadataKeys[k] {
				notes = append(notes, ExportNote{Path: []string{"metadata", k}, Secret: true,
					Comment: "may be a credential, not exported: put the real value here; an update keeps the server's value while this placeholder is left"})
			}
		}
	}
	return spec, notes, nil
}

// RedactDestinationSecrets replaces every value a secret note names with SecretPlaceholder.
func RedactDestinationSecrets(spec *o2operator.OpenObserveDestinationSpec, notes []ExportNote) {
	for _, n := range notes {
		if !n.Secret || len(n.Path) == 0 {
			continue
		}
		switch n.Path[0] {
		case "headers":
			spec.Headers[n.Path[1]] = SecretPlaceholder
		case "metadata":
			spec.Metadata[n.Path[1]] = SecretPlaceholder
		case "url":
			spec.URL, _ = redactURL(spec.URL)
		}
	}
}

// redactURL replaces the password, credential query values and secret webhook paths of raw with the placeholder.
func redactURL(raw string) (string, bool) {
	u, err := neturl.Parse(raw)
	if err != nil || u.Host == "" {
		return raw, false
	}
	changed := false
	if u.User != nil {
		// A user name alone can be a token, as in https://TOKEN@host.
		if _, hasPassword := u.User.Password(); hasPassword {
			u.User = neturl.UserPassword(u.User.Username(), SecretPlaceholder)
		} else {
			u.User = neturl.User(SecretPlaceholder)
		}
		changed = true
	}
	q := u.Query()
	for key := range q {
		if isSecretQueryKey(key) {
			q.Set(key, SecretPlaceholder)
			changed = true
		}
	}
	if changed {
		u.RawQuery = q.Encode()
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range secretPathHosts {
		if (host == h || strings.HasSuffix(host, "."+h)) && strings.Trim(u.Path, "/") != "" {
			u.Path, u.RawPath = "/"+SecretPlaceholder, ""
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	return u.String(), true
}

// isSecretQueryKey reports whether a query parameter name looks like a credential.
func isSecretQueryKey(key string) bool {
	k := strings.ToLower(key)
	for _, s := range secretQueryKeys {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

// DashboardFromEnvelope returns the dashboard object and hash from GET /api/{org}/dashboards/{id}.
func DashboardFromEnvelope(body []byte) (map[string]interface{}, string, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, "", fmt.Errorf("failed to decode dashboard: %w", err)
	}
	var version int
	var hash string
	_ = json.Unmarshal(envelope["version"], &version)
	_ = json.Unmarshal(envelope["hash"], &hash)
	inner := body
	if raw, ok := envelope[fmt.Sprintf("v%d", version)]; ok && version > 0 && string(raw) != "null" {
		inner = raw
	}
	var dash map[string]interface{}
	if err := json.Unmarshal(inner, &dash); err != nil {
		return nil, "", fmt.Errorf("failed to decode dashboard: %w", err)
	}
	return dash, hash, nil
}

// DashboardSpecFromServer maps a dashboard object (see DashboardFromEnvelope) in folderName.
func DashboardSpecFromServer(dash map[string]interface{}, folderName string) (o2operator.OpenObserveDashboardSpec, error) {
	spec := o2operator.OpenObserveDashboardSpec{Title: jsonString(dash, "title"), Description: jsonString(dash, "description")}
	if !isDefaultFolder(folderName) {
		spec.FolderName = folderName
	}
	body := make(map[string]interface{}, len(dash))
	for k, v := range dash {
		body[k] = v
	}
	for _, k := range dashboardServerKeys {
		delete(body, k)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return spec, fmt.Errorf("failed to encode dashboard %q: %w", spec.Title, err)
	}
	spec.Dashboard.Raw = raw
	return spec, nil
}

// DashboardServerKeys returns the dashboard fields the server maintains, which comparisons ignore.
func DashboardServerKeys() []string {
	return append([]string(nil), dashboardServerKeys...)
}
