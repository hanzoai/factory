// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

// Browser sign-in: this instance is an OIDC relying party of Hanzo IAM, and
// nothing more.
//
// IAM is the authority and the only one. It checks the password, the code or the
// passkey, holds the second factor, runs the social providers, and mints the
// one-time authorization code. What happens here is the relying party's half of
// RFC 6749 + RFC 7636 + OIDC Core: an Attempt is opened (state, PKCE verifier,
// nonce — the verifier never leaves this server), the browser obtains a code for
// it, and Redeem trades the code for an ID token with this instance's client
// secret and verifier, then reads the subject off it. No password is seen, kept or
// checked here, and no credential is minted.
//
// The browser obtains the code one of two ways, and both end at the same callback
// with the same Attempt:
//
//   - EMBEDDED, the ordinary way: the sign-in page posts the credential to IAM's
//     own /v1/iam/login, answered on this origin by the edge (as hanzo.ai's are),
//     with the Attempt's state and S256 challenge. IAM answers with the code.
//   - REDIRECTED, the fallback: AuthorizeURL sends the browser to IAM's authorize
//     endpoint, for what cannot be typed here — a social provider's own page, a
//     second factor, a browser without script.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hanzoai/git/modules/log"
	"github.com/hanzoai/git/modules/setting"
)

// Callback is where IAM returns a browser with its code. The path is registered
// with IAM as this application's redirect URI and matched exactly, so it is an
// address another system holds, not ours to rename.
const Callback = "/user/oauth2/hanzo/callback"

// Scope is what a sign-in asks IAM for: the identity, and the address and name an
// account is registered with.
const Scope = "openid profile email"

// ErrSignIn is every way a code fails to become an identity. The cause is logged;
// the person is told only that the sign-in did not complete.
var ErrSignIn = errors.New("sign-in did not complete")

// Configured reports whether browser sign-in can run: an issuer to sign in at and
// a client to sign in as.
func Configured() bool {
	return setting.IAM.Issuer != "" && setting.IAM.ClientID != "" && setting.IAM.ClientSecret != ""
}

// RedirectURI is the callback as IAM knows it.
func RedirectURI() string {
	return strings.TrimSuffix(setting.AppURL, "/") + Callback
}

// Attempt is one sign-in in flight. State is the browser's to carry; the verifier
// and the nonce stay on this server, in the session that opened the attempt.
type Attempt struct {
	State    string `json:"state"`
	Verifier string `json:"verifier"`
	Nonce    string `json:"nonce"`
	// To is where the sign-in goes on to, a path on this site.
	To string `json:"to"`
}

// NewAttempt opens a sign-in that goes on to to.
func NewAttempt(to string) Attempt {
	return Attempt{State: random(), Verifier: random(), Nonce: random(), To: to}
}

// Challenge is the verifier's S256 challenge (RFC 7636 §4.2), the only form of it
// that leaves this server.
func (a Attempt) Challenge() string {
	sum := sha256.Sum256([]byte(a.Verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// random is 256 bits, base64url: a state, a verifier (43 characters, inside RFC
// 7636's 43..128) or a nonce.
func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// AuthorizeURL is IAM's authorize endpoint for a, with extra (provider,
// login_hint) passed through.
func AuthorizeURL(ctx context.Context, a Attempt, extra url.Values) (string, error) {
	p := current(ctx)
	if p == nil || p.authorize == "" {
		return "", ErrSignIn
	}
	u, err := url.Parse(p.authorize)
	if err != nil {
		return "", ErrSignIn
	}
	q := u.Query()
	for k, v := range extra {
		q[k] = v
	}
	q.Set("client_id", setting.IAM.ClientID)
	q.Set("redirect_uri", RedirectURI())
	q.Set("response_type", "code")
	q.Set("scope", Scope)
	q.Set("state", a.State)
	q.Set("nonce", a.Nonce)
	q.Set("code_challenge", a.Challenge())
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Identity is what an ID token says of the person it names.
type Identity struct {
	Subject           string `json:"sub"`
	Email             string `json:"email"`
	Name              string `json:"name"`
	PreferredUsername string `json:"preferred_username"`
	Nickname          string `json:"nickname"`
	Nonce             string `json:"nonce"`
}

// Redeem trades a's code for the identity it was minted for: the token endpoint
// authenticates this client and checks the verifier, and the ID token it answers
// is read with the issuer's keys, for this client, carrying a's nonce.
func Redeem(ctx context.Context, a Attempt, code string) (*Identity, error) {
	p := current(ctx)
	if p == nil || p.token == "" || code == "" {
		return nil, ErrSignIn
	}
	// client_secret_post, the form IAM reads first (RFC 6749 §2.3.1).
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {RedirectURI()},
		"code_verifier": {a.Verifier},
		"client_id":     {setting.IAM.ClientID},
		"client_secret": {setting.IAM.ClientSecret},
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodPost, p.token, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, ErrSignIn
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Warn("IAM sign-in: token endpoint unreachable: %v", err)
		return nil, ErrSignIn
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err := json.Unmarshal(body, &out); err != nil || resp.StatusCode != http.StatusOK || out.IDToken == "" {
		log.Warn("IAM sign-in: code not redeemed: status %d %s", resp.StatusCode, out.Error)
		return nil, ErrSignIn
	}
	if _, err := p.id.VerifyRaw(out.IDToken); err != nil {
		log.Warn("IAM sign-in: ID token refused: %v", err)
		return nil, ErrSignIn
	}
	// The signature holds, so the payload is IAM's word.
	id, err := payload(out.IDToken)
	if err != nil || id.Subject == "" || id.Nonce != a.Nonce {
		log.Warn("IAM sign-in: ID token does not answer this attempt")
		return nil, ErrSignIn
	}
	return id, nil
}

// payload reads a JWT's claims. Only after the signature has been verified.
func payload(token string) (*Identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var id Identity
	return &id, json.Unmarshal(raw, &id)
}

// Methods is how IAM lets a person into this application, as
// /v1/iam/auth/methods states it.
type Methods struct {
	Password bool       `json:"password"`
	Code     bool       `json:"code"`
	WebAuthn bool       `json:"webauthn"`
	OAuth    []Provider `json:"oauth"`
}

// Provider is a social provider IAM runs for this application: the name its
// authorize endpoint takes as `provider`, and its kind (Google, GitHub).
type Provider struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// first is what is offered while IAM has not answered: the password, which every
// IAM application can be asked for.
var first = Methods{Password: true}

// methodsTTL is how long IAM's answer is drawn from when IAM does not say. A
// method switched on or off in IAM reaches the page within it.
const methodsTTL = time.Minute

var methods struct {
	sync.Mutex
	asked string // the issuer and client the answer is for
	until time.Time
	got   Methods
}

// SignInMethods is IAM's answer for this application, kept as long as IAM's
// Cache-Control says and a minute when it says nothing. A failed read is kept as
// briefly, and answers first.
func SignInMethods(ctx context.Context) Methods {
	methods.Lock()
	defer methods.Unlock()
	asked := setting.IAM.Issuer + " " + setting.IAM.ClientID
	if methods.asked == asked && time.Now().Before(methods.until) {
		return methods.got
	}
	methods.asked, methods.until, methods.got = asked, time.Now().Add(methodsTTL), first
	if setting.IAM.Issuer == "" || setting.IAM.ClientID == "" {
		return first
	}
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addr := setting.IAM.Issuer + "/v1/iam/auth/methods?clientId=" + url.QueryEscape(setting.IAM.ClientID)
	req, err := http.NewRequestWithContext(c, http.MethodGet, addr, nil)
	if err != nil {
		return first
	}
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Warn("IAM sign-in methods unreachable: %v", err)
		return first
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Status string  `json:"status"`
		Data   Methods `json:"data"`
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err := json.Unmarshal(body, &out); err != nil || resp.StatusCode != http.StatusOK || out.Status != "ok" {
		log.Warn("IAM sign-in methods: status %d", resp.StatusCode)
		return first
	}
	methods.until = time.Now().Add(fresh(resp.Header.Get("Cache-Control")))
	methods.got = out.Data
	return methods.got
}

// fresh is how long a response may be reused, as its Cache-Control states it
// (RFC 9111 §5.2.2): not at all under no-store or no-cache, max-age seconds when
// given, and methodsTTL when it says nothing.
func fresh(cc string) time.Duration {
	for _, d := range strings.Split(cc, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(strings.ToLower(d)), "=")
		switch k {
		case "no-store", "no-cache":
			return 0
		case "max-age":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				return time.Duration(n) * time.Second
			}
		}
	}
	return methodsTTL
}
