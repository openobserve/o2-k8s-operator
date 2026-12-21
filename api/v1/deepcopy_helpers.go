package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// copyPtr returns a new pointer to a copy of *p, or nil; only for pointers to scalars.
func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// copySlice returns a copy of s that keeps the nil and empty cases apart; only for slices of scalars.
func copySlice[T any](s []T) []T {
	if s == nil {
		return nil
	}
	out := make([]T, len(s))
	copy(out, s)
	return out
}

// copySlicePtr deep-copies a pointer to a slice of scalars, keeping nil, empty and set apart.
func copySlicePtr[T any](p *[]T) *[]T {
	if p == nil {
		return nil
	}
	out := copySlice(*p)
	return &out
}

// copyConditions deep-copies a condition list, keeping nil and empty apart.
func copyConditions(in []metav1.Condition) []metav1.Condition {
	if in == nil {
		return nil
	}
	out := make([]metav1.Condition, len(in))
	for i := range in {
		in[i].DeepCopyInto(&out[i])
	}
	return out
}

// copyStringMap copies a map of strings, keeping nil and empty apart.
func copyStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
