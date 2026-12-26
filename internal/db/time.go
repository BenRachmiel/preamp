package db

import "time"

// TimeLayout is how times are stored: UTC, with no zone, so that they compare as text with
// strftime('%Y-%m-%dT%H:%M:%S', 'now').
const TimeLayout = "2006-01-02T15:04:05"

// Timestamp formats t for storage.
func Timestamp(t time.Time) string {
	return t.UTC().Format(TimeLayout)
}

// WithZone marks a stored time as UTC, because clients read one without a zone as local.
func WithZone(stored string) string {
	if stored == "" {
		return ""
	}
	return stored + "Z"
}

// Expiry is the stored expiry time of a credential that lasts for ttl from now, or nil
// for one that does not expire.
func Expiry(ttl time.Duration) any {
	if ttl <= 0 {
		return nil
	}
	return Timestamp(time.Now().Add(ttl))
}
