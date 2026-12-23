package auth

import "crypto/sha256"

// DevCredentialPrefix starts the ID of the credential seeded from
// PREAMP_DEV_PASSWORD, the only one whose secret preamp does not generate and
// so the only one that may be guessable.
const DevCredentialPrefix = "dev-"

// KeyDigest is the lookup key for a generated secret used as an API key. The
// secrets carry ~190 random bits, so a fast unsalted hash is enough.
func KeyDigest(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}
