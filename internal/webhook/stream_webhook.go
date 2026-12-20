package webhook

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
)

// streamNameChars are the characters OpenObserve keeps in a stream name; it replaces every other one with _.
var streamNameChars = regexp.MustCompile(`^[a-zA-Z0-9_:]+$`)

// streamNameOther matches the characters OpenObserve would replace.
var streamNameOther = regexp.MustCompile(`[^a-zA-Z0-9_:]`)

// StreamValidator validates OpenObserveStream resources
type StreamValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates a Stream on create and spec update; deletion is handled by the controller's finalizer.
func (v *StreamValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}
	if req.Operation != "CREATE" && req.Operation != "UPDATE" {
		return admission.Allowed("")
	}
	stream := &o2operator.OpenObserveStream{}
	if err := v.decoder.Decode(req, stream); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !stream.DeletionTimestamp.IsZero() {
		return admission.Allowed("")
	}
	if req.Operation == "UPDATE" {
		old := &o2operator.OpenObserveStream{}
		if err := v.decoder.DecodeRaw(req.OldObject, old); err == nil && equality.Semantic.DeepEqual(old.Spec, stream.Spec) {
			return admission.Allowed("")
		}
	}
	if errs := streamSpecErrors(stream); len(errs) > 0 {
		return admission.Denied("Validation failed:\n" + strings.Join(errs, "\n"))
	}
	config, err := configref.Get(ctx, v.Client, stream.Spec.ConfigRef, stream.Namespace)
	if err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if _, err := configref.ReadCredentials(ctx, v.Client, config); err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	return admission.Allowed("")
}

// streamSpecErrors returns what OpenObserve or the operator refuses in a stream spec.
func streamSpecErrors(stream *o2operator.OpenObserveStream) []string {
	var errs []string
	s := stream.Spec
	if !streamNameChars.MatchString(s.Name) {
		errs = append(errs, fmt.Sprintf("spec.name: %q would be stored as %q; use only letters, digits, _ and :",
			s.Name, streamNameOther.ReplaceAllString(s.Name, "_")))
	}
	for _, f := range []struct {
		path string
		v    *int64
	}{{"spec.dataRetentionDays", s.DataRetentionDays}, {"spec.maxQueryRange", s.MaxQueryRange}, {"spec.flattenLevel", s.FlattenLevel}} {
		if f.v != nil && *f.v < 0 {
			errs = append(errs, fmt.Sprintf("%s: %d is negative", f.path, *f.v))
		}
	}
	if s.PartitionKeys != nil {
		seen := map[string]bool{}
		for i, k := range *s.PartitionKeys {
			path := fmt.Sprintf("spec.partitionKeys[%d]", i)
			switch {
			case strings.TrimSpace(k.Field) == "":
				errs = append(errs, path+".field: a partition key needs a field")
			case seen[k.Field]:
				errs = append(errs, fmt.Sprintf("%s.field: %q is listed twice", path, k.Field))
			}
			seen[k.Field] = true
			if k.HashBuckets != nil && k.Type != "hash" {
				errs = append(errs, path+".hashBuckets: only a hash partition key has buckets")
			}
			if k.HashBuckets != nil && *k.HashBuckets < 1 {
				errs = append(errs, fmt.Sprintf("%s.hashBuckets: %d must be at least 1", path, *k.HashBuckets))
			}
		}
	}
	for _, l := range []struct {
		path string
		v    *[]string
	}{{"spec.fullTextSearchKeys", s.FullTextSearchKeys}, {"spec.indexFields", s.IndexFields},
		{"spec.bloomFilterFields", s.BloomFilterFields}, {"spec.distinctValueFields", s.DistinctValueFields},
		{"spec.definedSchemaFields", s.DefinedSchemaFields}} {
		if l.v != nil {
			errs = append(errs, fieldListErrors(l.path, *l.v)...)
		}
	}
	return errs
}

// fieldListErrors refuses blank and repeated field names in a settings list.
func fieldListErrors(path string, fields []string) []string {
	var errs []string
	seen := map[string]bool{}
	for i, f := range fields {
		switch {
		case strings.TrimSpace(f) == "":
			errs = append(errs, fmt.Sprintf("%s[%d]: a field name is required", path, i))
		case seen[f]:
			errs = append(errs, fmt.Sprintf("%s[%d]: %q is listed twice", path, i, f))
		}
		seen[f] = true
	}
	return errs
}

// InjectDecoder injects the decoder
func (v *StreamValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}
