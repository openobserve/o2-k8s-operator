package promrule

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"time"
)

var durationRe = regexp.MustCompile(`^(?:(\d+)y)?(?:(\d+)w)?(?:(\d+)d)?(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?(?:(\d+)ms)?$`)

// ParseDuration parses a Prometheus duration such as 30s, 5m or 1h30m. An empty
// string is zero.
func ParseDuration(s string) (time.Duration, error) {
	if s == "" || s == "0" {
		return 0, nil
	}
	m := durationRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("invalid duration %q", s)
	}
	units := []time.Duration{
		365 * 24 * time.Hour,
		7 * 24 * time.Hour,
		24 * time.Hour,
		time.Hour,
		time.Minute,
		time.Second,
		time.Millisecond,
	}
	var total time.Duration
	matched := false
	for i, u := range units {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.ParseInt(m[i+1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q: %w", s, err)
		}
		if n > int64(math.MaxInt64-total)/int64(u) {
			return 0, fmt.Errorf("duration %q is too large", s)
		}
		total += time.Duration(n) * u
		matched = true
	}
	if !matched {
		return 0, fmt.Errorf("invalid duration %q", s)
	}
	return total, nil
}

// wholeMinutesUp rounds a duration up to whole minutes, with a floor of min.
func wholeMinutesUp(d time.Duration, min int64) int64 {
	mins := int64((d + time.Minute - 1) / time.Minute)
	if mins < min {
		return min
	}
	return mins
}

// wholeSecondsUp rounds a duration up to whole seconds.
func wholeSecondsUp(d time.Duration) int64 {
	return int64((d + time.Second - 1) / time.Second)
}
