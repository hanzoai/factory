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
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auth_model "github.com/hanzoai/git/models/auth"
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
	challenge, nonce, redirect string
	claims                     map[string]any
}

type iam struct {
	url string
	key *rsa.PrivateKey

	mu       sync.Mutex
	codes    map[string]grant
	redeemed []url.Values
}

func newIAM(t *testing.T) *iam {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	s := &iam{key: key, codes: map[string]grant{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 s.url,
			"authorization_endpoint": s.url + "/v1/iam/oauth/authorize",
			"token_endpoint":         s.url + "/v1/iam/oauth/token",
			"jwks_uri":               s.url + "/jwks",
			"end_session_endpoint":   s.url + "/v1/iam/oauth/logout",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "k",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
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
			g.redirect == "" || r.PostForm.Get("redirect_uri") != g.redirect ||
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
// to its challenge, nonce and redirect URI, naming the identity in claims.
func (s *iam) mint(a auth_service.Attempt, claims map[string]any) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	code := "code-" + a.State[:8]
	s.codes[code] = grant{challenge: a.Challenge(), nonce: a.Nonce, redirect: a.RedirectURI, claims: claims}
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

func TestSignInGoesStraightToIAM(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	store := session.NewMockMemStore("sid")

	ctx, resp := page(t, "/user/login?redirect_to=%2Fuser2%2Frepo1", store)
	SignIn(ctx)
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
	assert.Empty(t, q.Get("provider"), "Hanzo is the only provider")
	assert.Equal(t, "/user2/repo1", a.To)

	// A destination off this site is dropped, and the session holds a few attempts at most.
	for range keep + 2 {
		ctx, _ = page(t, "/user/login?redirect_to=https%3A%2F%2Fevil.example%2F", store)
		SignIn(ctx)
	}
	open := held(t, store)
	assert.Len(t, open, keep)
	assert.Empty(t, open[keep-1].To)
}

// This instance answers on more than one name, and a sign-in begun on a name that
// is not ROOT_URL's comes back to that name: the attempt is held in that name's
// session, so that is the only place it can be finished (hanzo-inc/cloud#771).
func TestSignInComesBackToTheNameItBeganOn(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	u.LoginName = "iam-sub-4"
	require.NoError(t, user_model.UpdateUserCols(t.Context(), u, "login_name"))
	store := session.NewMockMemStore("sid")
	const back = "https://forge.example.com/user/oauth2/hanzo/callback"

	// The edge in front of the forge says the request came in over https.
	ctx, resp := page(t, "https://forge.example.com/user/login?redirect_to=%2Fuser2%2Frepo1", store)
	ctx.Req.Header.Set("X-Forwarded-Proto", "https")
	SignIn(ctx)
	require.Equal(t, http.StatusSeeOther, resp.Code)
	to, err := url.Parse(resp.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, back, to.Query().Get("redirect_uri"), "IAM returns the browser to the name it left")
	a := held(t, store)[0]
	assert.Equal(t, back, a.RedirectURI)

	code := s.mint(a, map[string]any{"sub": "iam-sub-4", "email": u.Email})
	ctx, resp = page(t, "https://forge.example.com/user/oauth2/hanzo/callback?"+url.Values{"code": {code}, "state": {a.State}}.Encode(), store)
	ctx.Req.Header.Set("X-Forwarded-Proto", "https")
	Callback(ctx)
	assert.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Equal(t, "/user2/repo1", resp.Header().Get("Location"))
	assert.Equal(t, u.ID, store.Get(session.KeyUID), "signed in on the name the sign-in began on")

	// The code is redeemed with the redirect URI it was issued for (RFC 6749 §4.1.3).
	require.Len(t, s.redeemed, 1)
	assert.Equal(t, back, s.redeemed[0].Get("redirect_uri"))
}

func TestSignInAfterASignOutDrawsSignInSwitchAndSignOut(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	signInAt(t, newIAM(t))
	store := session.NewMockMemStore("sid")

	ctx, resp := page(t, "/user/login?from=logout", store)
	SignIn(ctx)
	require.Equal(t, http.StatusOK, resp.Code)
	body := resp.Body.String()
	assert.Contains(t, body, "auth.login.submit")
	assert.Contains(t, body, `href="/user/oauth2/hanzo"`)
	assert.Contains(t, body, "auth.login.switch_account")
	assert.Contains(t, body, `href="/user/oauth2/hanzo?prompt=select_account"`)
	assert.Contains(t, body, "auth.login.sign_out")
	assert.Contains(t, body, `href="/user/logout"`)
	assert.Empty(t, held(t, store), "no attempt is opened for a page nobody followed")
	for _, gone := range []string{"<form", "<input", `type="password"`, "<script", "signup", "provider", "login-bar", "login-mark"} {
		assert.NotContains(t, body, gone, "no form, credential field, top-left wordmark, or second way in")
	}
}

func TestAuthorizeForwardsPromptAndAllowsAccountSwitchWhenSignedIn(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)

	// Signed-in user clicking "Switch Account" clears local Forge session and asks IAM to pick an account.
	store := session.NewMockMemStore("sid")
	require.NoError(t, store.Set(session.KeyUID, int64(4)))
	require.NoError(t, store.Set(session.KeyUname, "user4"))
	ctx, resp := page(t, "/user/oauth2/hanzo?prompt=select_account&redirect_to=%2Fexplore", store)
	ctx.IsSigned = true
	Authorize(ctx)
	require.Equal(t, http.StatusSeeOther, resp.Code)
	to, err := url.Parse(resp.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "select_account", to.Query().Get("prompt"))
	assert.Nil(t, store.Get(session.KeyUID), "local Forge session cleared for account switch")

	// Signed-in user visiting plain /user/oauth2/hanzo without prompt redirects back to site.
	store2 := session.NewMockMemStore("sid2")
	require.NoError(t, store2.Set(session.KeyUID, int64(4)))
	ctx2, resp2 := page(t, "/user/oauth2/hanzo?redirect_to=%2Fexplore", store2)
	ctx2.IsSigned = true
	Authorize(ctx2)
	require.Equal(t, http.StatusSeeOther, resp2.Code)
	assert.Equal(t, "/explore", resp2.Header().Get("Location"))

	// Unrecognized prompt values are ignored.
	store3 := session.NewMockMemStore("sid3")
	ctx3, resp3 := page(t, "/user/oauth2/hanzo?prompt=evil", store3)
	Authorize(ctx3)
	require.Equal(t, http.StatusSeeOther, resp3.Code)
	to3, err := url.Parse(resp3.Header().Get("Location"))
	require.NoError(t, err)
	assert.Empty(t, to3.Query().Get("prompt"))
}

func TestSignInSignUpGoesStraightToHanzoAI(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	t.Cleanup(test.MockVariableValue(&setting.IAM.SignUp, "https://hanzo.ai/signup"))

	ctx, resp := page(t, "/user/sign_up", session.NewMockMemStore("sid"))
	SignUp(ctx)
	require.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Equal(t, "https://hanzo.ai/signup", resp.Header().Get("Location"))
}

func TestSignInWithoutAClientSaysSo(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	t.Cleanup(test.MockVariableValue(&setting.IAM.Issuer, ""))
	t.Cleanup(test.MockVariableValue(&setting.IAM.ClientID, ""))

	ctx, resp := page(t, "/user/login", session.NewMockMemStore("sid"))
	SignIn(ctx)
	require.Equal(t, http.StatusOK, resp.Code)
	body := resp.Body.String()
	assert.Contains(t, body, "auth.login.error.unconfigured")
	assert.NotContains(t, body, "auth.login.submit")
}

// sessionOf opens an attempt the way the page does and returns it with its session.
func sessionOf(t *testing.T, to string) (session.Store, auth_service.Attempt) {
	t.Helper()
	store := session.NewMockMemStore("sid")
	ctx, _ := page(t, "/user/oauth2/hanzo?redirect_to="+url.QueryEscape(to), store)
	Authorize(ctx)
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

// A first sign-in whose derived username another account holds never links to
// that account; it provisions a separate account under a free suffixed username.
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
	require.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Equal(t, "/", resp.Header().Get("Location"))
	assert.NotEqual(t, int64(2), store.Get(session.KeyUID), "must never sign into existing user2")
	created := unittest.AssertExistsAndLoadBean(t, &user_model.User{LoginName: "iam-impostor"})
	assert.Equal(t, "user2-2", created.Name)
	assert.Equal(t, "user2@somewhere.else", created.Email)
	assert.Equal(t, "user2", unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}).LoginName)
}

func TestCallbackProvisionsReservedNamesAndWalletIdentities(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail))

	// Reserved email prefix ("api") gets a clean suffixed username.
	store, a := sessionOf(t, "/")
	code := s.mint(a, map[string]any{"sub": "iam-reserved-api", "email": "api@external.example", "name": "External API"})
	resp := callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	require.Equal(t, http.StatusSeeOther, resp.Code)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{LoginName: "iam-reserved-api"})
	assert.Equal(t, "api-2", u.Name)
	assert.Equal(t, u.ID, store.Get(session.KeyUID))

	// Email-less account (e.g. Web3 wallet) provisions with a synthetic noreply email.
	store2, a2 := sessionOf(t, "/")
	code2 := s.mint(a2, map[string]any{"sub": "iam-wallet-0xabc", "preferred_username": "walletuser"})
	resp2 := callback(t, store2, url.Values{"code": {code2}, "state": {a2.State}})
	require.Equal(t, http.StatusSeeOther, resp2.Code)
	w := unittest.AssertExistsAndLoadBean(t, &user_model.User{LoginName: "iam-wallet-0xabc"})
	assert.Equal(t, "walletuser", w.Name)
	assert.Contains(t, w.Email, "walletuser@")
	assert.Equal(t, w.ID, store2.Get(session.KeyUID))
}

func TestCallbackAutoLinksExistingAccountByVerifiedEmail(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto))

	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	require.NoError(t, user_model.LinkExternalToUser(t.Context(), u, &user_model.ExternalLoginUser{
		ExternalID:    "stale-iam-sub",
		UserID:        u.ID,
		LoginSourceID: 1,
		Provider:      "hanzo",
	}))

	store, a := sessionOf(t, "/user2/repo1")
	code := s.mint(a, map[string]any{
		"sub":            "iam-sub-user2",
		"email":          "user2@example.com",
		"email_verified": true,
	})
	resp := callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	require.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Equal(t, "/user2/repo1", resp.Header().Get("Location"))
	assert.Equal(t, u.ID, store.Get(session.KeyUID))
	assert.Equal(t, u.Name, store.Get(session.KeyUname))

	reloaded := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	assert.Equal(t, auth_model.OAuth2, reloaded.LoginType)
	assert.Equal(t, "iam-sub-user2", reloaded.LoginName)

	// Stale external links are removed so Account(sub) resolves unambiguously for web and API/git auth.
	stale, err := auth_service.Account(t.Context(), "stale-iam-sub")
	require.NoError(t, err)
	assert.Nil(t, stale)

	linked, err := auth_service.Account(t.Context(), "iam-sub-user2")
	require.NoError(t, err)
	require.NotNil(t, linked)
	assert.Equal(t, u.ID, linked.ID)

	// Subsequent sign-in resolves directly by subject without needing email claims.
	store, a = sessionOf(t, "/explore")
	code = s.mint(a, map[string]any{"sub": "iam-sub-user2"})
	resp = callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	require.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Equal(t, "/explore", resp.Header().Get("Location"))
	assert.Equal(t, u.ID, store.Get(session.KeyUID))

	// Secondary verified email also matches and links the owning individual account.
	store, a = sessionOf(t, "/")
	code = s.mint(a, map[string]any{
		"sub":            "iam-sub-user10",
		"email":          "user101@example.com",
		"email_verified": true,
	})
	resp = callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	require.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Equal(t, int64(10), store.Get(session.KeyUID))
	u10 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 10})
	assert.Equal(t, auth_model.OAuth2, u10.LoginType)
	assert.Equal(t, "iam-sub-user10", u10.LoginName)
}

func TestCallbackRefusesAutoLinkWhenEmailUnverified(t *testing.T) {
	for _, tc := range []struct {
		name   string
		claims map[string]any
	}{
		{
			name:   "email_verified false",
			claims: map[string]any{"sub": "iam-unverified-false", "email": "user2@example.com", "email_verified": false},
		},
		{
			name:   "email_verified omitted",
			claims: map[string]any{"sub": "iam-unverified-omitted", "email": "user2@example.com"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, unittest.PrepareTestDatabase())
			s := newIAM(t)
			signInAt(t, s)
			t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true))
			t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail))
			t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto))

			store, a := sessionOf(t, "/")
			code := s.mint(a, tc.claims)
			ctx, resp := page(t, "/user/oauth2/hanzo/callback?"+url.Values{"code": {code}, "state": {a.State}}.Encode(), store)
			Callback(ctx)
			assert.Equal(t, "/user/login?redirect_to=%2F", resp.Header().Get("Location"))
			assert.Equal(t, "auth.login.error.taken", ctx.Flash.ErrorMsg)
			assert.Nil(t, store.Get(session.KeyUID))

			u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
			assert.Equal(t, "user2", u.LoginName, "unverified email must never relink an account")
		})
	}
}

func TestCallbackRefusesAutoLinkOnUsernameCollisionWithDifferentEmail(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto))

	store, a := sessionOf(t, "/")
	code := s.mint(a, map[string]any{
		"sub":            "iam-impostor",
		"email":          "user2@somewhere.else",
		"email_verified": true,
	})
	ctx, resp := page(t, "/user/oauth2/hanzo/callback?"+url.Values{"code": {code}, "state": {a.State}}.Encode(), store)
	Callback(ctx)
	require.Equal(t, http.StatusSeeOther, resp.Code)
	assert.Equal(t, "/", resp.Header().Get("Location"))
	assert.NotEqual(t, int64(2), store.Get(session.KeyUID), "must never sign into user2")

	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	assert.Equal(t, "user2", u.LoginName, "different email with colliding username must never link")
	created := unittest.AssertExistsAndLoadBean(t, &user_model.User{LoginName: "iam-impostor"})
	assert.Equal(t, "user2-2", created.Name)
	assert.Equal(t, "user2@somewhere.else", created.Email)
}

func TestCallbackRefusesAutoLinkWhenDisabledOrLogin(t *testing.T) {
	for _, mode := range []setting.OAuth2AccountLinkingType{
		setting.OAuth2AccountLinkingLogin,
		setting.OAuth2AccountLinkingDisabled,
	} {
		t.Run(string(mode), func(t *testing.T) {
			require.NoError(t, unittest.PrepareTestDatabase())
			s := newIAM(t)
			signInAt(t, s)
			t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true))
			t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail))
			t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.AccountLinking, mode))

			store, a := sessionOf(t, "/")
			code := s.mint(a, map[string]any{
				"sub":            "iam-sub-user2",
				"email":          "user2@example.com",
				"email_verified": true,
			})
			ctx, resp := page(t, "/user/oauth2/hanzo/callback?"+url.Values{"code": {code}, "state": {a.State}}.Encode(), store)
			Callback(ctx)
			assert.Equal(t, "/user/login?redirect_to=%2F", resp.Header().Get("Location"))
			assert.Equal(t, "auth.login.error.taken", ctx.Flash.ErrorMsg)
			assert.Nil(t, store.Get(session.KeyUID))

			u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
			assert.Equal(t, "user2", u.LoginName)
		})
	}
}

func TestCallbackRefusesAutoLinkForProhibitedAccountAndNoReplyEmail(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto))
	t.Cleanup(test.MockVariableValue(&setting.Service.NoReplyAddress, "noreply.example.org"))

	// Synthetic noreply email must never match or link an existing account.
	store, a := sessionOf(t, "/")
	code := s.mint(a, map[string]any{
		"sub":            "iam-noreply",
		"email":          "user2@noreply.example.org",
		"email_verified": true,
	})
	ctx, resp := page(t, "/user/oauth2/hanzo/callback?"+url.Values{"code": {code}, "state": {a.State}}.Encode(), store)
	Callback(ctx)
	require.Equal(t, http.StatusSeeOther, resp.Code)
	assert.NotEqual(t, int64(2), store.Get(session.KeyUID), "synthetic noreply email must never link to user2")
	assert.Equal(t, "user2", unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}).LoginName)

	// A prohibited account is refused without mutating its login_name.
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	u.ProhibitLogin = true
	require.NoError(t, user_model.UpdateUserCols(t.Context(), u, "prohibit_login"))

	store, a = sessionOf(t, "/")
	code = s.mint(a, map[string]any{
		"sub":            "iam-sub-prohibited",
		"email":          "user2@example.com",
		"email_verified": true,
	})
	resp = callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	assert.Equal(t, http.StatusOK, resp.Code)
	assert.Nil(t, store.Get(session.KeyUID))
	assert.Equal(t, "user2", unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}).LoginName)
}

func TestCallbackReclaimsEmailFromOwnPre725Seat(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.EnableAutoRegistration, true))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.AccountLinking, setting.OAuth2AccountLinkingAuto))
	t.Cleanup(test.MockVariableValue(&setting.OAuth2Client.Username, setting.OAuth2UsernameEmail))

	// A pre-cloud#725 platform seat holds the person's real email with login_name="seat:<sub>"
	// and prohibit_login=true.
	seat := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	seat.LoginName = "seat:iam-sub-james"
	seat.ProhibitLogin = true
	require.NoError(t, user_model.UpdateUserCols(t.Context(), seat, "login_name", "prohibit_login"))

	// A different subject claiming the same email must still be refused (cannot touch someone else's seat).
	store, a := sessionOf(t, "/")
	code := s.mint(a, map[string]any{
		"sub":            "iam-sub-other",
		"email":          seat.Email,
		"email_verified": true,
	})
	resp := callback(t, store, url.Values{"code": {code}, "state": {a.State}})
	assert.Equal(t, http.StatusOK, resp.Code)
	assert.Nil(t, store.Get(session.KeyUID))

	// The seat's own subject signs in: seat moves to a synthetic noreply address (staying prohibited),
	// and a fresh interactive account is created and signed in with the real email.
	store, a = sessionOf(t, "/")
	code = s.mint(a, map[string]any{
		"sub":            "iam-sub-james",
		"email":          seat.Email,
		"email_verified": true,
		"name":           "James Burns",
	})
	ctx, resp := page(t, "/user/oauth2/hanzo/callback?"+url.Values{"code": {code}, "state": {a.State}}.Encode(), store)
	Callback(ctx)
	require.Equal(t, http.StatusSeeOther, resp.Code)

	uid, ok := store.Get(session.KeyUID).(int64)
	require.True(t, ok)
	assert.NotEqual(t, seat.ID, uid)

	reloadedSeat := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: seat.ID})
	assert.True(t, reloadedSeat.ProhibitLogin)
	assert.Equal(t, "seat:iam-sub-james", reloadedSeat.LoginName)
	assert.Contains(t, reloadedSeat.Email, "seat-")
	assert.NotEqual(t, seat.Email, reloadedSeat.Email)

	created := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: uid})
	assert.Equal(t, "iam-sub-james", created.LoginName)
	assert.Equal(t, seat.Email, created.Email)
	assert.False(t, created.ProhibitLogin)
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

// With no issuer to end it at, a sign-out ends this instance's session and lands on
// the sign-in page marked as a sign-out, which does not start a sign-in.
func TestSignOutLandsOnASignInThatDoesNotResume(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	t.Cleanup(test.MockVariableValue(&setting.IAM.Issuer, ""))
	ctx, resp := page(t, "/user/logout", session.NewMockMemStore("sid"))
	SignOut(ctx)
	assert.Equal(t, "/user/login?from=logout", resp.Header().Get("Location"))
}

// A sign-out ends the person's Hanzo session too, as every Hanzo site's does: it
// goes on through IAM's end-session endpoint, for every application (`everywhere`),
// and comes back to the sign-in page on the name it came in on. Ending only this
// instance's session left IAM's alive, and the next "Sign in with Hanzo" was
// answered from it with the account just left.
func TestSignOutEndsTheHanzoSessionEverywhere(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	s := newIAM(t)
	signInAt(t, s)
	store := session.NewMockMemStore("sid")
	require.NoError(t, store.Set(session.KeyUID, int64(4)))

	ctx, resp := page(t, "https://forge.example.com/user/logout", store)
	ctx.Req.Header.Set("X-Forwarded-Proto", "https")
	SignOut(ctx)
	require.Equal(t, http.StatusSeeOther, resp.Code)
	to, err := url.Parse(resp.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, s.url+"/v1/iam/oauth/logout", to.Scheme+"://"+to.Host+to.Path, "IAM's end-session endpoint, from discovery")
	assert.Equal(t, client, to.Query().Get("client_id"))
	assert.Equal(t, "true", to.Query().Get("everywhere"), "every Hanzo application, not only this one")
	assert.Equal(t, "https://forge.example.com/user/login?from=logout", to.Query().Get("post_logout_redirect_uri"),
		"back to the sign-in page, on the name the sign-out came in on")
	assert.Empty(t, to.Query().Get("id_token_hint"), "this instance keeps no ID token")
	assert.Contains(t, resp.Header().Get("Set-Cookie"), setting.SessionConfig.CookieName+"=",
		"this instance's session cookie is dropped before the browser leaves")
}
