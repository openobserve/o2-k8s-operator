package v1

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
