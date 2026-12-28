// Package credentials keeps the sign-in that ur uses, and knows what its token
// says about itself.
package credentials

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	apiKeyPrefix = "urn_"
	// Tokens last 30 days. Renewing in the second half means that using ur
	// every couple of weeks keeps a person signed in.
	renewalWindow = 15 * 24 * time.Hour
)

// ErrNotAToken means that a text is neither a sign-in token nor an API key.
var ErrNotAToken = errors.New("that isn't a URnetwork sign-in token or API key")

// Token is what identifies the user to URnetwork: a sign-in token, which
// expires, or an API key, which doesn't.
type Token struct {
	Secret string
	// NetworkName is the account's name. It is empty for an API key.
	NetworkName string
	// NetworkID is the account's ID. It is empty for an API key, and for a token
	// that doesn't say.
	NetworkID string
	// Expires is zero for an API key.
	Expires time.Time
}

// Clean removes all white space from a sign-in token, an API key or an auth code,
// none of which has any. Copying a long one out of a page can break it over several
// lines.
func Clean(secret string) string { return strings.Join(strings.Fields(secret), "") }

// ParseToken reads what a token says about itself. It does not verify the
// signature: only URnetwork can, and it does so on every request.
func ParseToken(secret string) (Token, error) {
	secret = strings.TrimSpace(secret)
	if IsAPIKey(secret) {
		return Token{Secret: secret}, nil
	}
	parts := strings.Split(secret, ".")
	if len(parts) != 3 {
		return Token{}, ErrNotAToken
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Token{}, ErrNotAToken
	}
	var claims struct {
		NetworkName string  `json:"network_name"`
		NetworkID   any     `json:"network_id"`
		Expires     float64 `json:"exp"`
	}
	// Every sign-in token expires. One that doesn't say when isn't one.
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Expires <= 0 {
		return Token{}, ErrNotAToken
	}
	networkID, _ := claims.NetworkID.(string)
	return Token{
		Secret:      secret,
		NetworkName: claims.NetworkName,
		NetworkID:   networkID,
		Expires:     time.Unix(int64(claims.Expires), 0),
	}, nil
}

// IsAPIKey reports whether a text looks like a URnetwork API key.
func IsAPIKey(secret string) bool { return strings.HasPrefix(secret, apiKeyPrefix) }

// NeedsRenewal reports whether the token should be exchanged for a newer one.
func (token Token) NeedsRenewal(now time.Time) bool {
	return !token.Expires.IsZero() && token.Expires.Sub(now) < renewalWindow
}

// Expired reports whether the token has stopped working.
func (token Token) Expired(now time.Time) bool {
	return !token.Expires.IsZero() && !now.Before(token.Expires)
}
