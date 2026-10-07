// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hanzoai/git/models/unittest"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/session"
	"github.com/hanzoai/git/modules/setting"
	"github.com/hanzoai/git/modules/templates"
	"github.com/hanzoai/git/modules/test"
	auth_service "github.com/hanzoai/git/services/auth"
	"github.com/hanzoai/git/services/context"
	"github.com/hanzoai/git/services/contexttest"
)

// The sign-in is IAM's: these tests stand IAM up (discovery, keys, methods, the
// token endpoint) and hold the forge to its half — the page draws only what IAM
// offers and never a local credential form, an attempt binds IAM's code to this
// session, and the callback turns exactly that code into exactly the account the
// identity names.

const (
	client = "hanzo-git"
	secret = "client-secret"
)

// grant is what IAM bound a code to when it minted it.
type grant struct {
	challenge, nonce string
	claims           map[string]any
}

type iam struct {
	url    string
	key    *rsa.PrivateKey
	offers map[string]any

	mu       sync.Mutex
	codes    map[string]grant
	redeemed []url.Values
}

func newIAM(t *testing.T) *iam {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	s := &iam{key: key, codes: map[string]grant{}, offers: map[string]any{"password": true, "oauth": []any{}}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 s.url,
			"authorization_endpoint": s.url + "/v1/iam/oauth/authorize",
			"token_endpoint":         s.url + "/v1/iam/oauth/token",
			"jwks_uri":               s.url + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "k",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/v1/iam/auth/methods", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("clientId") != client {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "data": s.offers})
	})
	mux.HandleFunc("/v1/iam/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		s.mu.Lock()
		s.redeemed = append(s.redeemed, r.PostForm)
		g, ok := s.codes[r.PostForm.Get("code")]
		delete(s.codes, r.PostForm.Get("code"))
		s.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || r.PostForm.Get("client_id") != client || r.PostForm.Get("client_secret") != secret ||
			r.PostForm.Get("redirect_uri") != auth_service.RedirectURI() ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "at", "token_type": "Bearer", "id_token": s.sign(t, g)})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

// sign is the ID token IAM answers a redeemed code with.
func (s *iam) sign(t *testing.T, g grant) string {
	claims := jwt.MapClaims{"iss": s.url, "aud": []string{client}, "nonce": g.nonce, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
	for k, v := range g.claims {
		claims[k] = v
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "k"
	out, err := tok.SignedString(s.key)
	require.NoError(t, err)
	return out
}

// mint is IAM answering a credential for the attempt the page carried: a code bound
// to its challenge and nonce, naming the identity in claims.
func (s *iam) mint(a auth_service.Attempt, claims map[string]any) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	code := "code-" + a.State[:8]
	s.codes[code] = grant{challenge: a.Challenge(), nonce: a.Nonce, claims: claims}
	return code
}

// signInAt makes s this instance's IAM, with the client secret configured.
func signInAt(t *testing.T, s *iam) {
	t.Helper()
	t.Cleanup(test.MockVariableValue(&setting.IAM.Issuer, s.url))
	t.Cleanup(test.MockVariableValue(&setting.IAM.ClientID, client))
	t.Cleanup(test.MockVariableValue(&setting.IAM.ClientSecret, secret))
}

func page(t *testing.T, path string, store session.Store) (*context.Context, *httptest.ResponseRecorder) {
	t.Helper()
	return contexttest.MockContext(t, path, contexttest.MockContextOption{Render: templates.PageRenderer(), SessionStore: store})
}

func held(t *testing.T, store session.Store) []auth_service.Attempt {
	t.Helper()
	var out []auth_service.Attempt
	if raw, ok := store.Get(keyAttempts).(string); ok {
		require.NoError(t, json.Unmarshal([]byte(raw), &out))
	}
	return out
}

func TestSignInDrawsIAMsMethodsAndNoLocalCredential(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	s.offers = map[string]any{"password": true, "code": true, "webauthn": false, "oauth": []any{
		map[string]string{"name": "provider-github", "type": "GitHub"},
		map[string]string{"name": "provider-google", "type": "Google"},
	}}
	signInAt(t, s)

	ctx, resp := page(t, "/user/login?redirect_to=%2Fuser2%2Frepo1", session.NewMockMemStore("sid"))
	SignIn(ctx)
	require.Equal(t, http.StatusOK, resp.Code)
	body := resp.Body.String()

	// The form is the page's own: the address, then IAM's credential, never a forge password form.
	assert.Contains(t, body, `id="login-form"`)
	assert.Contains(t, body, `autocomplete="username"`)
	assert.Contains(t, body, `autocomplete="current-password"`)
	assert.Contains(t, body, `autocomplete="one-time-code"`)
	assert.NotContains(t, body, `name="password"`, "a credential is never a form field")
	assert.NotContains(t, body, `name="user_name"`)
	assert.NotContains(t, body, `signin-passkey`, "the forge's own passkey is gone")
	assert.NotContains(t, body, `data-passkey`, "no passkey when IAM offers none")
	assert.Contains(t, body, `data-mail`, "a code instead, since IAM sends codes")
	assert.Contains(t, body, `name="redirect_to" value="/user2/repo1"`)

	// Providers come from IAM, Google first, each through IAM's authorize page.
	google := strings.Index(body, "auth.login.provider:Google<")
	github := strings.Index(body, "auth.login.provider:GitHub<")
	require.Positive(t, google)
	require.Positive(t, github)
	assert.Less(t, google, github)
	assert.Contains(t, body, `href="/user/oauth2/hanzo?provider=provider-google&amp;redirect_to=%2Fuser2%2Frepo1"`)

	csp := resp.Header().Get("Content-Security-Policy")
	assert.Contains(t, csp, "connect-src 'self'")
	assert.Contains(t, csp, "frame-ancestors 'none'")
	assert.Contains(t, csp, "form-action 'self' "+s.url)
	assert.NotContains(t, csp, "unsafe-inline")
}

func TestSignInOffersAPasskeyOnlyWhenIAMDoes(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	s.offers = map[string]any{"password": true, "webauthn": true, "oauth": []any{}}
	signInAt(t, s)

	ctx, resp := page(t, "/user/login", session.NewMockMemStore("sid"))
	SignIn(ctx)
	assert.Contains(t, resp.Body.String(), `data-passkey`)
	assert.NotContains(t, resp.Body.String(), `data-mail`, "no code instead when IAM sends none")
}

func TestSignInWithoutAClientSaysSo(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	t.Cleanup(test.MockVariableValue(&setting.IAM.Issuer, ""))
	t.Cleanup(test.MockVariableValue(&setting.IAM.ClientID, ""))

	ctx, resp := page(t, "/user/login", session.NewMockMemStore("sid"))
	SignIn(ctx)
	body := resp.Body.String()
	assert.Contains(t, body, "auth.login.error.unconfigured")
	assert.NotContains(t, body, `id="login-form"`)
	assert.NotContains(t, body, `login.ts`, "no script for a form that is not there")
}

func TestBeginOpensAnAttemptThisSessionHolds(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	signInAt(t, newIAM(t))
	store := session.NewMockMemStore("sid")

	ctx, resp := page(t, "POST /user/login?redirect_to=%2Fuser2%2Frepo1", store)
	Begin(ctx)
	require.Equal(t, http.StatusOK, resp.Code)
	var out map[string]string
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &out))

	open := held(t, store)
	require.Len(t, open, 1)
	a := open[0]
	assert.Equal(t, a.State, out["state"])
	assert.Equal(t, a.Challenge(), out["challenge"])
	assert.Equal(t, a.Nonce, out["nonce"])
	assert.NotContains(t, resp.Body.String(), a.Verifier, "the verifier never leaves the server")
	assert.Equal(t, "/user2/repo1", a.To)

	// A destination off this site is dropped, and the session holds a few attempts at most.
	for range keep + 2 {
		ctx, _ = page(t, "POST /user/login?redirect_to=https%3A%2F%2Fevil.example%2F", store)
		Begin(ctx)
	}
	open = held(t, store)
	assert.Len(t, open, keep)
	assert.Empty(t, open[keep-1].To)
}

func TestAuthorizeSendsTheAttemptToIAM(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	s.offers = map[string]any{"password": true, "oauth": []any{map[string]string{"name": "provider-github", "type": "GitHub"}}}
	signInAt(t, s)
	store := session.NewMockMemStore("sid")

	ctx, resp := page(t, "/user/oauth2/hanzo?provider=provider-github&redirect_to=%2Fexplore", store)
	Authorize(ctx)
	require.Equal(t, http.StatusSeeOther, resp.Code)
	to, err := url.Parse(resp.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, s.url+"/v1/iam/oauth/authorize", to.Scheme+"://"+to.Host+to.Path)

	a := held(t, store)[0]
	q := to.Query()
	assert.Equal(t, client, q.Get("client_id"))
	assert.Equal(t, "https://try.example.com/user/oauth2/hanzo/callback", q.Get("redirect_uri"))
	assert.Equal(t, "code", q.Get("response_type"))
	assert.Equal(t, a.State, q.Get("state"))
	assert.Equal(t, a.Nonce, q.Get("nonce"))
	assert.Equal(t, a.Challenge(), q.Get("code_challenge"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.Equal(t, "provider-github", q.Get("provider"))
	assert.Equal(t, "/explore", a.To)

	// A provider IAM does not offer is not passed on.
	ctx, resp = page(t, "/user/oauth2/hanzo?provider=provider-evil", store)
	Authorize(ctx)
	assert.Equal(t, http.StatusNotFound, resp.Code)
}

// sessionOf opens an attempt the way the page does and returns it with its session.
func sessionOf(t *testing.T, to string) (session.Store, auth_service.Attempt) {
	t.Helper()
	store := session.NewMockMemStore("sid")
	ctx, _ := page(t, "POST /user/login?redirect_to="+url.QueryEscape(to), store)
	Begin(ctx)
	return store, held(t, store)[0]
}

func callback(t *testing.T, store session.Store, q url.Values) *httptest.ResponseRecorder {
	t.Helper()
	ctx, resp := page(t, "/user/oauth2/hanzo/callback?"+q.Encode(), store)
	Callback(ctx)
	return resp
}

func TestCallbackSignsInTheAccountTheIdentityNames(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	u.LoginName = "iam-sub-4"
	require.NoError(t, user_model.UpdateUserCols(t.Context(), u, "login_name"))

	store, a := sessionOf(t, "/user2/repo1")
	code := s.mint(a, map[string]any{"sub": "iam-sub-4", "email": u.Email})
	resp := callback(t, store, url.Values{"code": {code}, "state": {a.State}})

	assert.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Equal(t, "/user2/repo1", resp.Header().Get("Location"), "the sign-in goes on to where it was going")
	assert.Equal(t, u.ID, store.Get(session.KeyUID))
	assert.Equal(t, u.Name, store.Get(session.KeyUname))
	assert.Empty(t, held(t, store), "the attempt is spent")

	// IAM was asked by this client, with this attempt's verifier.
	require.Len(t, s.redeemed, 1)
	assert.Equal(t, a.Verifier, s.redeemed[0].Get("code_verifier"))
	assert.Equal(t, secret, s.redeemed[0].Get("client_secret"))

	// The same state again is a sign-in this session no longer has open.
	resp = callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	assert.Equal(t, "/user/login", resp.Header().Get("Location"))
}

func TestCallbackRefusesWhatThisSessionDidNotStart(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)

	// Another browser's attempt: the code is real, the state is not this session's.
	_, theirs := sessionOf(t, "/")
	code := s.mint(theirs, map[string]any{"sub": "iam-sub-4"})
	mine, _ := sessionOf(t, "/user2/repo1")
	resp := callback(t, mine, url.Values{"code": {code}, "state": {theirs.State}})
	assert.Equal(t, "/user/login", resp.Header().Get("Location"))
	assert.Nil(t, mine.Get(session.KeyUID))
	assert.Empty(t, s.redeemed, "a code for another session is never redeemed here")
}

func TestCallbackRefusesAnIdentityForAnotherAttempt(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)

	store, a := sessionOf(t, "/user2/repo1")
	code := s.mint(a, map[string]any{"sub": "iam-sub-4"})
	s.codes[code] = grant{challenge: a.Challenge(), nonce: "another-attempt", claims: map[string]any{"sub": "iam-sub-4"}}
	resp := callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	assert.Equal(t, "/user/login?redirect_to=%2Fuser2%2Frepo1", resp.Header().Get("Location"), "refused, and the destination kept")
	assert.Nil(t, store.Get(session.KeyUID))
}

func TestCallbackSaysWhenTheSignInWasCancelled(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	signInAt(t, newIAM(t))

	store, a := sessionOf(t, "/explore")
	ctx, resp := page(t, "/user/oauth2/hanzo/callback?error=access_denied&state="+a.State, store)
	Callback(ctx)
	assert.Equal(t, "/user/login?redirect_to=%2Fexplore", resp.Header().Get("Location"))
	assert.Equal(t, "auth.login.error.cancelled", ctx.Flash.ErrorMsg)
}

func TestCallbackRegistersANewIdentity(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail))

	store, a := sessionOf(t, "/")
	code := s.mint(a, map[string]any{"sub": "iam-new", "email": "newcomer@hanzo.ai", "name": "New Comer"})
	resp := callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	require.Equal(t, http.StatusSeeOther, resp.Code)

	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "newcomer"})
	assert.Equal(t, "iam-new", u.LoginName, "the account is provisioned for the subject")
	assert.Equal(t, "newcomer@hanzo.ai", u.Email)
	assert.Equal(t, u.ID, store.Get(session.KeyUID))

	// Signing in again finds it, rather than making another.
	store, a = sessionOf(t, "/")
	code = s.mint(a, map[string]any{"sub": "iam-new", "email": "newcomer@hanzo.ai"})
	callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	assert.Equal(t, u.ID, store.Get(session.KeyUID))
}

// A first sign-in whose name another account holds is refused, never linked to it.
func TestCallbackNeverLinksByNameOrAddress(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail))

	store, a := sessionOf(t, "/")
	code := s.mint(a, map[string]any{"sub": "iam-impostor", "email": "user2@somewhere.else"})
	ctx, resp := page(t, "/user/oauth2/hanzo/callback?"+url.Values{"code": {code}, "state": {a.State}}.Encode(), store)
	Callback(ctx)
	assert.Equal(t, "/user/login?redirect_to=%2F", resp.Header().Get("Location"))
	assert.Equal(t, "auth.login.error.taken", ctx.Flash.ErrorMsg)
	assert.Nil(t, store.Get(session.KeyUID))
}

func TestCallbackWithoutRegistrationNamesNobody(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, false))

	store, a := sessionOf(t, "/")
	code := s.mint(a, map[string]any{"sub": "iam-stranger", "email": "stranger@hanzo.ai"})
	ctx, _ := page(t, "/user/oauth2/hanzo/callback?"+url.Values{"code": {code}, "state": {a.State}}.Encode(), store)
	Callback(ctx)
	assert.Equal(t, "auth.login.error.unknown", ctx.Flash.ErrorMsg)
	unittest.AssertNotExistsBean(t, &user_model.User{LoginName: "iam-stranger"})
}

func TestCallbackRefusesAnAccountThatMayNotSignIn(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	u.LoginName, u.ProhibitLogin = "iam-sub-4", true
	require.NoError(t, user_model.UpdateUserCols(t.Context(), u, "login_name", "prohibit_login"))

	store, a := sessionOf(t, "/")
	code := s.mint(a, map[string]any{"sub": "iam-sub-4"})
	resp := callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	assert.Equal(t, http.StatusOK, resp.Code)
	assert.Nil(t, store.Get(session.KeyUID))
}

func TestSignOutLandsOnASignInThatDoesNotResume(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx, resp := page(t, "/user/logout", session.NewMockMemStore("sid"))
	SignOut(ctx)
	assert.Equal(t, "/user/login?from=logout", resp.Header().Get("Location"))
}
