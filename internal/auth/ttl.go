package auth

import (
	"fmt"
	"time"
)

// ParseTTL reads the lifetime asked for a credential, such as "24h". An empty one means
// the default, and "0" no expiry.
func ParseTTL(ttl string, byDefault time.Duration) (time.Duration, error) {
	if ttl == "" {
		return byDefault, nil
	}
	d, err := time.ParseDuration(ttl)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid ttl %q: want a duration such as 24h, or 0 for no expiry", ttl)
	}
	return d, nil
}
