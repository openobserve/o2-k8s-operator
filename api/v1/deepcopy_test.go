package v1

import (
	"reflect"
	"testing"
)

// fill sets every field reachable from v to a non-zero value, allocating pointers, slices and maps.
func fill(v reflect.Value, depth int) {
	if depth > 8 {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		fill(v.Elem(), depth+1)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if f := v.Field(i); f.CanSet() {
				fill(f, depth+1)
			}
		}
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fill(s.Index(0), depth+1)
		v.Set(s)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(k, depth+1)
		fill(e, depth+1)
		m.SetMapIndex(k, e)
		v.Set(m)
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int32, reflect.Int64:
		v.SetInt(7)
	case reflect.Uint8:
		v.SetUint(7)
	case reflect.Float64:
		v.SetFloat(1.5)
	}
}

// shared returns the path of a pointer, slice or map that a and b have in common.
func shared(a, b reflect.Value, path string) string {
	switch a.Kind() {
	case reflect.Pointer:
		if a.IsNil() {
			return ""
		}
		if a.Pointer() == b.Pointer() {
			return path
		}
		return shared(a.Elem(), b.Elem(), path)
	case reflect.Slice:
		if a.Len() > 0 && a.Pointer() == b.Pointer() {
			return path
		}
		for i := 0; i < a.Len(); i++ {
			if p := shared(a.Index(i), b.Index(i), path+"[]"); p != "" {
				return p
			}
		}
	case reflect.Map:
		if a.Len() > 0 && a.Pointer() == b.Pointer() {
			return path
		}
	case reflect.Struct:
		for i := 0; i < a.NumField(); i++ {
			if a.Type().Field(i).IsExported() {
				if p := shared(a.Field(i), b.Field(i), path+"."+a.Type().Field(i).Name); p != "" {
					return p
				}
			}
		}
	}
	return ""
}

func TestDeepCopyCopiesEveryField(t *testing.T) {
	objs := []interface{}{&OpenObserveAlert{}, &OpenObserveAlertTemplate{}, &OpenObserveFolder{}, &OpenObserveConfig{},
		&OpenObserveDestination{}, &OpenObserveFunction{}, &OpenObservePipeline{}, &OpenObserveDashboard{}, &PrometheusRuleBinding{},
		&OpenObserveStream{}, &OpenObserveSavedView{}, &OpenObserveCompositeAlert{}, &OpenObserveSLO{}, &OpenObserveSynthetic{},
		&OpenObserveAnomalyAlert{}, &OpenObserveDowntime{}, &OpenObserveRegexPattern{}, &OpenObserveStreamPatternAssociation{},
		&OpenObserveOncallTeam{}, &OpenObserveOncallOwnershipRule{}, &OpenObserveIncidentIntegration{}, &OpenObserveStatusPage{},
		&OpenObserveStatusPageDomain{}}
	for _, obj := range objs {
		v := reflect.ValueOf(obj)
		fill(v.Elem().FieldByName("Spec"), 0)
		fill(v.Elem().FieldByName("Status"), 0)
		out := v.MethodByName("DeepCopy").Call(nil)[0]
		if !reflect.DeepEqual(v.Interface(), out.Interface()) {
			t.Errorf("%T: DeepCopy is not equal to the original", obj)
		}
		if p := shared(v.Elem(), out.Elem(), v.Elem().Type().Name()); p != "" {
			t.Errorf("%T: DeepCopy shares %s with the original", obj, p)
		}
	}
}
