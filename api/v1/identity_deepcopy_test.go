package v1

import (
	"reflect"
	"testing"
)

func TestIdentityKindsDeepCopyEveryField(t *testing.T) {
	objs := []interface{}{&OpenObserveIngestionToken{}, &OpenObserveServiceAccount{}, &OpenObserveRole{}, &OpenObserveGroup{}}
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

func TestIdentityKindsKeepAnEmptyUserListApartFromUnset(t *testing.T) {
	empty := []string{}
	r := &OpenObserveRole{Spec: OpenObserveRoleSpec{Users: &empty}}
	if c := r.DeepCopy(); c.Spec.Users == nil || len(*c.Spec.Users) != 0 {
		t.Fatalf("an owned empty user list must stay owned, got %v", c.Spec.Users)
	}
	if c := (&OpenObserveGroup{}).DeepCopy(); c.Spec.Users != nil {
		t.Fatal("an unset user list must stay unset")
	}
}
