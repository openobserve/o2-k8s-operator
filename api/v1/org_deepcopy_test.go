package v1

import (
	"reflect"
	"testing"
)

func TestOrgKindsDeepCopyCopiesEveryField(t *testing.T) {
	objs := []interface{}{&OpenObserveOrgSettings{}, &OpenObserveAlertCalibrationConfig{}, &OpenObserveFleetSettings{},
		&OpenObserveOncallRoutingConfig{}, &OpenObserveFleetConfig{}, &OpenObserveFleet{}, &OpenObserveFleetToken{}}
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
