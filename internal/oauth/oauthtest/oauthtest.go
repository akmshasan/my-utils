// Package oauthtest provides a fake OAuth 2.1 / OIDC authorization server for
// tests: it serves discovery + JWKS and mints signed JWT access tokens.
package oauthtest

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type Issuer struct {
	URL     string // issuer URL (also the base for discovery and JWKS)
	JWKSURL string
	key     *rsa.PrivateKey
	kid     string
	t       testing.TB
}

func NewIssuer(t testing.TB) *Issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	iss := &Issuer{key: key, kid: "test-key-1", t: t}

	mux := http.NewServeMux()
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	iss.URL = ts.URL
	iss.JWKSURL = ts.URL + "/jwks"

	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                                iss.URL,
			"jwks_uri":                              iss.JWKSURL,
			"authorization_endpoint":                iss.URL + "/authorize",
			"token_endpoint":                        iss.URL + "/token",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		pub := iss.key.PublicKey
		writeJSON(w, map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": iss.kid,
			"n": b64(pub.N.Bytes()),
			"e": b64(big.NewInt(int64(pub.E)).Bytes()),
		}}})
	})
	return iss
}

// Claims returns valid default claims for audience aud; tests tweak them.
func (i *Issuer) Claims(aud string) jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss":       i.URL,
		"sub":       "user-123",
		"aud":       aud,
		"iat":       now.Unix(),
		"exp":       now.Add(time.Hour).Unix(),
		"scope":     "mcp:tools openid",
		"client_id": "claude-code",
	}
}

// Mint signs claims with the issuer's key (RS256, kid set).
func (i *Issuer) Mint(claims jwt.MapClaims) string {
	return i.MintWith(i.key, i.kid, claims)
}

// MintWith signs with an arbitrary key/kid, e.g. to simulate a forged token.
func (i *Issuer) MintWith(key *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
	i.t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	tok.Header["typ"] = "at+jwt" // RFC 9068 access token
	s, err := tok.SignedString(key)
	if err != nil {
		i.t.Fatal(err)
	}
	return s
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
