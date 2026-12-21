package controller

import (
	"context"
	"encoding/json"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const orgSettingsFinalizer = "openobserve.ai/orgsettings-finalizer"

// orgSettingsFieldNames maps the server's setting names to the spec's.
var orgSettingsFieldNames = [][2]string{
	{"scrape_interval", "scrapeInterval"}, {"trace_id_field_name", "traceIdFieldName"}, {"span_id_field_name", "spanIdFieldName"},
	{"toggle_ingestion_logs", "toggleIngestionLogs"}, {"enable_streaming_search", "enableStreamingSearch"},
	{"light_mode_theme_color", "lightModeThemeColor"}, {"dark_mode_theme_color", "darkModeThemeColor"},
	{"max_series_per_query", "maxSeriesPerQuery"}, {"usage_stream_enabled", "usageStreamEnabled"},
	{"red_insights_enabled", "redInsightsEnabled"}, {"ai_rca_thread_tool_output", "aiRcaThreadToolOutput"},
	{"claim_parser_function", "claimParserFunction"}, {"cross_links", "crossLinks"},
}

// orgSettingsHandler manages only the settings the spec sets; the server merges a write into what it holds.
type orgSettingsHandler struct{}

// NewOrgSettingsReconciler returns the OrgSettings controller.
func NewOrgSettingsReconciler(c client.Client, scheme *runtime.Scheme, resync time.Duration, observeOnly bool) *OrgSingletonReconciler {
	return &OrgSingletonReconciler{Client: c, Scheme: scheme, ResyncInterval: resync, ObserveOnly: observeOnly, handler: orgSettingsHandler{}}
}

func (orgSettingsHandler) kind() string            { return "OrgSettings" }
func (orgSettingsHandler) finalizer() string       { return orgSettingsFinalizer }
func (orgSettingsHandler) newObject() orgSingleton { return &o2operator.OpenObserveOrgSettings{} }
func (orgSettingsHandler) newList() client.ObjectList {
	return &o2operator.OpenObserveOrgSettingsList{}
}

func (orgSettingsHandler) read(ctx context.Context, _ client.Client, o2 *openobserve.Client, org string, obj orgSingleton) (map[string]interface{}, map[string]interface{}, error) {
	got, err := o2.GetOrgSettings(ctx, org)
	if err != nil {
		return nil, nil, err
	}
	want := orgSettingsByName(orgSettingsBody(&obj.(*o2operator.OpenObserveOrgSettings).Spec))
	all := orgSettingsByName(*got)
	have := map[string]interface{}{}
	for k := range want {
		have[k] = all[k]
	}
	return want, have, nil
}

func (orgSettingsHandler) write(ctx context.Context, _ client.Client, o2 *openobserve.Client, org string, obj orgSingleton) error {
	body := orgSettingsBody(&obj.(*o2operator.OpenObserveOrgSettings).Spec)
	if len(openobserve.OrgSettingsFields(body)) == 0 {
		// The server refuses a write with nothing in it.
		return nil
	}
	return o2.UpdateOrgSettings(ctx, org, body)
}

// release changes nothing: the server cannot reset settings and several defaults come from its environment.
func (orgSettingsHandler) release(context.Context, *openobserve.Client, string, orgSingleton) error {
	return nil
}

// orgSettingsBody is the write of the fields the spec sets; a field it leaves out stays nil and so is kept.
func orgSettingsBody(s *o2operator.OpenObserveOrgSettingsSpec) openobserve.OrgSettings {
	out := openobserve.OrgSettings{
		ScrapeInterval: s.ScrapeInterval, TraceIDFieldName: s.TraceIDFieldName, SpanIDFieldName: s.SpanIDFieldName,
		ToggleIngestionLogs: s.ToggleIngestionLogs, EnableStreamingSearch: s.EnableStreamingSearch,
		LightModeThemeColor: s.LightModeThemeColor, DarkModeThemeColor: s.DarkModeThemeColor, MaxSeriesPerQuery: s.MaxSeriesPerQuery,
		UsageStreamEnabled: s.UsageStreamEnabled, RedInsightsEnabled: s.RedInsightsEnabled, AIRCAThreadToolOutput: s.AIRCAThreadToolOutput,
		ClaimParserFunction: s.ClaimParserFunction,
	}
	if s.CrossLinks != nil {
		links := make([]openobserve.OrgSettingsCrossLink, 0, len(*s.CrossLinks))
		for _, l := range *s.CrossLinks {
			fields := []openobserve.OrgSettingsCrossLinkField{}
			for _, f := range l.Fields {
				fields = append(fields, openobserve.OrgSettingsCrossLinkField{Name: f})
			}
			links = append(links, openobserve.OrgSettingsCrossLink{Name: l.Name, URL: l.URL, Fields: fields})
		}
		out.CrossLinks = &links
	}
	return out
}

// orgSettingsByName keys the set settings by spec field name, with cross links in the spec's shape.
func orgSettingsByName(s openobserve.OrgSettings) map[string]interface{} {
	fields := openobserve.OrgSettingsFields(s)
	out := map[string]interface{}{}
	for _, n := range orgSettingsFieldNames {
		raw, ok := fields[n[0]]
		if !ok {
			continue
		}
		if n[0] == "cross_links" {
			links := []o2operator.OrgCrossLink{}
			for _, l := range *s.CrossLinks {
				link := o2operator.OrgCrossLink{Name: l.Name, URL: l.URL}
				for _, f := range l.Fields {
					link.Fields = append(link.Fields, f.Name)
				}
				links = append(links, link)
			}
			out[n[1]] = links
			continue
		}
		var v interface{}
		if json.Unmarshal(raw, &v) == nil {
			out[n[1]] = v
		}
	}
	return out
}
