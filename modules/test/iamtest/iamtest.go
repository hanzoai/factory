// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

// Package iamtest is a stand-in for Hanzo IAM, for tests that need an issuer.
//
// It serves what a relying party reads of the real thing: an OIDC discovery
// document, the key set, and a token endpoint that redeems an authorization code
// for an ID token. Nothing here is linked into the server; a test points
// setting.IAM at URL and the production verifier and sign-in code run unchanged.
package iamtest

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	user_model "github.com/hanzoai/git/models/user"
)

// ClientID and ClientSecret are what a test configures the server as at the
// token endpoint.
const (
	ClientID     = "hanzo-git"
	ClientSecret = "iamtest-secret"
)

// IDP is a running stand-in issuer.
type IDP struct {
	URL string

	key *rsa.PrivateKey
	kid string
	srv *httptest.Server

	mu    sync.Mutex
	codes map[string]grant
}

// grant is what a code was minted for.
type grant struct {
	sub, email, name, nonce string
}

// New starts an issuer that is stopped when the test ends.
func New(tb testing.TB) *IDP {
	tb.Helper()
	p := Serve()
	tb.Cleanup(p.Close)
	return p
}

// Serve starts an issuer the caller closes, for a TestMain that has no test yet.
func Serve() *IDP {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	p := &IDP{key: key, kid: "test-key", codes: map[string]grant{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 p.URL,
			"jwks_uri":               p.URL + "/jwks",
			"authorization_endpoint": p.URL + "/authorize",
			"token_endpoint":         p.URL + "/token",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		n := base64.RawURLEncoding.EncodeToString(key.N.Bytes())
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": p.kid, "n": n, "e": e},
		}})
	})
	mux.HandleFunc("/token", p.token)
	p.srv = httptest.NewServer(mux)
	p.URL = p.srv.URL
	return p
}

// Close stops the issuer.
func (p *IDP) Close() { p.srv.Close() }

// Sign mints an access token for sub, as issuer iss, living for life.
func (p *IDP) Sign(tb testing.TB, iss, sub string, life time.Duration) string {
	tb.Helper()
	s, err := p.Mint(iss, sub, life)
	require.NoError(tb, err)
	return s
}

// Mint is Sign for a caller that has no test to report to.
func (p *IDP) Mint(iss, sub string, life time.Duration) (string, error) {
	return p.MintWith(iss, sub, life, nil)
}

// MintScoped is Mint for a token whose `scope` claim is scope, as IAM puts the
// granted set (RFC 9068): one space-separated list.
func (p *IDP) MintScoped(iss, sub, scope string, life time.Duration) (string, error) {
	return p.MintWith(iss, sub, life, jwt.MapClaims{"scope": scope})
}

// MintWith is Mint plus extra claims, which win over the standard ones. It lets a
// test sign a claim IAM would never write, such as a `scope` of the wrong type.
func (p *IDP) MintWith(iss, sub string, life time.Duration, extra jwt.MapClaims) (string, error) {
	claims := jwt.MapClaims{
		"iss": iss,
		"sub": sub,
		"aud": jwt.ClaimStrings{"hanzo-cli"},
		"iat": jwt.NewNumericDate(time.Now()),
		"exp": jwt.NewNumericDate(time.Now().Add(life)),
	}
	for k, v := range extra {
		claims[k] = v
	}
	return p.sign(claims)
}

func (p *IDP) sign(claims jwt.MapClaims) (string, error) {
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = p.kid
	return tok.SignedString(p.key)
}

// Approve plays the part of IAM after the person has proved who they are: given
// the authorize URL the server sent the browser to, it mints the one-time code and
// returns the callback address the browser is sent back to.
func (p *IDP) Approve(tb testing.TB, authorizeURL, sub, email, name string) string {
	tb.Helper()
	u, err := url.Parse(authorizeURL)
	require.NoError(tb, err)
	q := u.Query()
	require.Equal(tb, ClientID, q.Get("client_id"))
	require.Equal(tb, "code", q.Get("response_type"))
	require.Equal(tb, "S256", q.Get("code_challenge_method"))
	code := base64.RawURLEncoding.EncodeToString(randomBytes(tb))
	p.mu.Lock()
	p.codes[code] = grant{sub: sub, email: email, name: name, nonce: q.Get("nonce")}
	p.mu.Unlock()
	back, err := url.Parse(q.Get("redirect_uri"))
	require.NoError(tb, err)
	bq := back.Query()
	bq.Set("code", code)
	bq.Set("state", q.Get("state"))
	back.RawQuery = bq.Encode()
	return back.String()
}

func randomBytes(tb testing.TB) []byte {
	b := make([]byte, 24)
	_, err := rand.Read(b)
	require.NoError(tb, err)
	return b
}

// token redeems a code once, for the ID token of the person it was minted for.
func (p *IDP) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	p.mu.Lock()
	g, ok := p.codes[r.Form.Get("code")]
	delete(p.codes, r.Form.Get("code"))
	p.mu.Unlock()
	if !ok || r.Form.Get("client_id") != ClientID || r.Form.Get("client_secret") != ClientSecret || r.Form.Get("code_verifier") == "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
		return
	}
	id := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":   p.URL,
		"sub":   g.sub,
		"aud":   jwt.ClaimStrings{ClientID},
		"iat":   jwt.NewNumericDate(time.Now()),
		"exp":   jwt.NewNumericDate(time.Now().Add(time.Hour)),
		"nonce": g.nonce,
		"email": g.email,
		"name":  g.name,
	})
	id.Header["kid"] = p.kid
	s, err := id.SignedString(p.key)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"id_token": s, "token_type": "Bearer"})
}

// Link records what a sign-in through the source would have recorded: this IAM
// subject is this account.
func Link(tb testing.TB, sub string, u *user_model.User) {
	tb.Helper()
	LinkFrom(tb, 0, sub, u)
}

// LinkFrom records the link as a sign-in through login source `source` wrote it.
func LinkFrom(tb testing.TB, source int64, sub string, u *user_model.User) {
	tb.Helper()
	require.NoError(tb, user_model.LinkExternalToUser(tb.Context(), u, &user_model.ExternalLoginUser{
		ExternalID:    sub,
		UserID:        u.ID,
		LoginSourceID: source,
		Provider:      "openidConnect",
		Email:         u.Email,
	}))
}
