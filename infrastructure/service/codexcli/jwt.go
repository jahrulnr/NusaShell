package codexcli

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// jwtClaims decodes a JWT's payload segment without verifying the signature.
// The material comes from the codex binary's own login or OpenAI's token
// endpoint, and the claims are display data only — never authority.
func jwtClaims(token string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("codexcli: token is not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		raw, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return nil, fmt.Errorf("codexcli: token claims do not decode")
		}
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, fmt.Errorf("codexcli: token claims are not JSON")
	}
	return claims, nil
}

// jwtExpiry reads the exp claim as a time; absent or unreadable is zero.
func jwtExpiry(token string) time.Time {
	claims, err := jwtClaims(token)
	if err != nil {
		return time.Time{}
	}
	exp, ok := claims["exp"].(float64)
	if !ok {
		return time.Time{}
	}
	return time.Unix(int64(exp), 0).UTC()
}

// accountClaims reads the display identity out of an id_token: email from
// the top level or the OpenAI profile claim, name from "name".
func accountClaims(idToken string) (email, name string) {
	claims, err := jwtClaims(idToken)
	if err != nil {
		return "", ""
	}
	if s, ok := claims["email"].(string); ok {
		email = s
	}
	if email == "" {
		if profile, ok := claims["https://api.openai.com/profile"].(map[string]any); ok {
			if s, ok := profile["email"].(string); ok {
				email = s
			}
		}
	}
	if s, ok := claims["name"].(string); ok {
		name = s
	}
	return email, name
}
