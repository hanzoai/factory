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
// The browser obtains the code at IAM's authorize endpoint (AuthorizeURL), and
// returns to the callback with it and the Attempt's state.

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
	"strings"
	"time"

	"github.com/hanzoai/git/modules/httplib"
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

// RedirectURI is the callback on the name this request came in on.
//
// This instance answers on more than one name (git.hanzo.ai and forge.hanzo.ai),
// and an attempt lives in the session of the name that opened it: the session
// cookie is host-only. So IAM must send the browser back to that same name. Built
// from ROOT_URL alone, a sign-in begun on any other name came back to ROOT_URL's,
// whose session holds no such attempt, and the person stayed signed out where they
// began (hanzo-inc/cloud#771).
//
// The name is the request's own, read as PUBLIC_URL_DETECTION says (ROOT_URL's
// when it is "never", or when there is no request). IAM matches the URI exactly
// against the hosts registered for this client, so a Host that is not one of them
// ends at IAM's refusal, never at a callback anywhere else.
func RedirectURI(ctx context.Context) string {
	return strings.TrimSuffix(httplib.GuessCurrentAppURL(ctx), "/") + Callback
}

// Attempt is one sign-in in flight. State is the browser's to carry; the verifier
// and the nonce stay on this server, in the session that opened the attempt.
type Attempt struct {
	State    string `json:"state"`
	Verifier string `json:"verifier"`
	Nonce    string `json:"nonce"`
	// To is where the sign-in goes on to, a path on this site.
	To string `json:"to"`
	// RedirectURI is the callback the attempt sent IAM. The token request repeats
	// it, and must repeat it exactly (RFC 6749 §4.1.3).
	RedirectURI string `json:"redirect_uri,omitempty"`
}

// NewAttempt opens a sign-in that goes on to to and comes back to the name ctx's
// request came in on.
func NewAttempt(ctx context.Context, to string) Attempt {
	return Attempt{State: random(), Verifier: random(), Nonce: random(), To: to, RedirectURI: RedirectURI(ctx)}
}

// callback is the redirect URI a was opened with. An attempt a session held from
// before attempts carried one was opened for ROOT_URL's name, the only one then.
func (a Attempt) callback() string {
	if a.RedirectURI != "" {
		return a.RedirectURI
	}
	return strings.TrimSuffix(setting.AppURL, "/") + Callback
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

// SignedOut is the page a sign-out lands on: the sign-in page, marked as a sign-out
// so it draws its one button rather than starting a sign-in at once.
const SignedOut = "/user/login?from=logout"

// EndSessionURL is where a sign-out goes on to once this instance's own session is
// gone: IAM's end-session endpoint (OpenID Connect RP-Initiated Logout), asked to
// end the person's Hanzo session everywhere. IAM ends it on hanzo.id and on every
// sign-in origin it walks (hanzo.ai among them), retires every Hanzo application's
// grant to the person (`everywhere`), and returns the browser to SignedOut on the
// name the sign-out came in on.
//
// So signing out here signs the person out of Hanzo, as signing out on hanzo.ai or
// hanzo.team does. Ending only this instance's session left IAM's session alive on
// the browser, and the next "Sign in with Hanzo" was answered from it: the person
// came straight back as the account they had just left, with no way to choose
// another.
//
// No id_token_hint: this instance keeps no ID token past the callback. The client
// names the application, and IAM returns only to an address it registered (universe
// iam-provision.yaml, app `git`). "" when browser sign-in is not configured or
// discovery names no end-session endpoint; the caller then lands on SignedOut
// itself.
func EndSessionURL(ctx context.Context) string {
	if !Configured() {
		return ""
	}
	p := current(ctx)
	if p == nil || p.endSession == "" {
		return ""
	}
	u, err := url.Parse(p.endSession)
	if err != nil {
		return ""
	}
	q := u.Query()
	q.Set("client_id", setting.IAM.ClientID)
	q.Set("everywhere", "true")
	q.Set("post_logout_redirect_uri", strings.TrimSuffix(httplib.GuessCurrentAppURL(ctx), "/")+SignedOut)
	u.RawQuery = q.Encode()
	return u.String()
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
	q.Set("redirect_uri", a.callback())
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
	EmailVerified     bool   `json:"email_verified"`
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
		"redirect_uri":  {a.callback()},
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
