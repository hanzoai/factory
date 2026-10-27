// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auth_model "github.com/hanzoai/git/models/auth"
	"github.com/hanzoai/git/models/unittest"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/setting"
)

// A signed-in user's IAM token is a git credential, and the properties that make
// that safe are the ones tested here: only this instance's issuer is accepted,
// only a subject a sign-in linked or an administrator provisioned resolves, an
// expired token resolves to nobody, and a credential that is not a JWT is
// declined without a lookup.

// idp stands up an identity provider: a discovery document, a key set, and the
// key to sign tokens the verifier will accept.
type idp struct {
	url string
	key *rsa.PrivateKey
	kid string
}

func newIDP(t *testing.T) *idp {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p := &idp{key: key, kid: "test-key"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": p.url, "jwks_uri": p.url + "/jwks"})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		n := base64.RawURLEncoding.EncodeToString(key.N.Bytes())
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": p.kid, "n": n, "e": e},
		}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	p.url = srv.URL
	return p
}

// sign mints an access token for sub, as issuer iss, living for life.
func (p *idp) sign(t *testing.T, iss, sub string, life time.Duration) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer:    iss,
		Subject:   sub,
		Audience:  jwt.ClaimStrings{"hanzo-cli"},
		IssuedAt:  jwt.NewNumericDate(time.Now()),
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(life)),
	})
	tok.Header["kid"] = p.kid
	s, err := tok.SignedString(p.key)
	require.NoError(t, err)
	return s
}

// issuedBy names p as this instance's issuer and clears the verifier the previous
// case built, so each case reads its own provider.
func issuedBy(t *testing.T, url string) {
	t.Helper()
	prev := setting.IAM.Issuer
	setting.IAM.Issuer = url
	t.Cleanup(func() { setting.IAM.Issuer = prev })
	reader.Lock()
	reader.provider, reader.discover, reader.client = nil, "", ""
	reader.Unlock()
}

// link records what a sign-in through the source would have recorded: this IAM
// subject is this account.
func link(t *testing.T, sub string, u *user_model.User) {
	t.Helper()
	linkFrom(t, 0, sub, u)
}

// linkFrom records the link as a sign-in through login source `source` wrote it.
func linkFrom(t *testing.T, source int64, sub string, u *user_model.User) {
	t.Helper()
	require.NoError(t, user_model.LinkExternalToUser(t.Context(), u, &user_model.ExternalLoginUser{
		ExternalID:    sub,
		UserID:        u.ID,
		LoginSourceID: source,
		Provider:      "openidConnect",
		Email:         u.Email,
	}))
}

func TestIAMTokenResolvesTheLinkedAccount(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	link(t, "sub-of-user-2", u)

	got := iamUser(t.Context(), p.sign(t, p.url, "sub-of-user-2", time.Hour))
	require.NotNil(t, got, "a token for a linked subject resolves")
	assert.Equal(t, u.ID, got.ID)
}

func TestIAMTokenRefusedWhenTheSubjectIsNotLinked(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)

	// A perfectly valid token for somebody who has never signed in here. There is
	// no account to act as, and nothing is created from a credential.
	assert.Nil(t, iamUser(t.Context(), p.sign(t, p.url, "a-stranger", time.Hour)))
}

func TestIAMTokenRefusedFromAnotherIssuer(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	link(t, "sub-of-user-2", u)

	// Signed with the right key, for a linked subject, naming a DIFFERENT issuer.
	// The issuer is who signed it, so an unrecognised one is refused outright.
	assert.Nil(t, iamUser(t.Context(), p.sign(t, "https://elsewhere.example", "sub-of-user-2", time.Hour)))
}

func TestIAMTokenRefusedWhenExpired(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	link(t, "sub-of-user-2", u)

	// Beyond the verifier's clock-skew allowance, so this is expiry and not skew.
	assert.Nil(t, iamUser(t.Context(), p.sign(t, p.url, "sub-of-user-2", -10*time.Minute)))
}

func TestIAMDeclinesCredentialsThatAreNotTokens(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	// No issuer configured at all: nothing may resolve, and a personal access
	// token's shape is declined before any provider is consulted.
	issuedBy(t, "")
	for _, cred := range []string{"", "0123456789abcdef0123456789abcdef01234567", "not.a.jwt.at.all", "ey-almost"} {
		assert.Nil(t, iamUser(t.Context(), cred), "credential %q", cred)
	}
}

// AN UNREACHABLE PROVIDER IS DIALLED ONCE, not once per request. Without that, a
// credential that is merely JWT-shaped is enough to make every request wait out a
// network timeout while holding the lock the next one needs.
func TestAnUnreachableProviderIsLeftAlone(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	var down bool
	var dials int
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		if down {
			dials++
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": srv.URL, "jwks_uri": srv.URL + "/jwks"})
	})

	issuedBy(t, srv.URL)
	down = true

	for range 5 {
		assert.Nil(t, iamUser(t.Context(), "eyJhbGciOiJSUzI1NiJ9.e30.sig"))
	}
	assert.Equal(t, 1, dials, "the provider was dialled once per request")
}

// A suspended account's IAM token stops working. The password form is closed to
// them and their tokens can be revoked, so a credential that kept answering
// would be the one way back in.
func TestIAMTokenRefusedWhenTheAccountMayNotSignIn(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	link(t, "sub-of-user-2", u)
	token := p.sign(t, p.url, "sub-of-user-2", time.Hour)
	require.NotNil(t, iamUser(t.Context(), token), "the account resolves while it may sign in")

	u.IsActive = false
	require.NoError(t, user_model.UpdateUserCols(t.Context(), u, "is_active"))
	assert.Nil(t, iamUser(t.Context(), token), "a deactivated account resolves to nobody")

	u.IsActive, u.ProhibitLogin = true, true
	require.NoError(t, user_model.UpdateUserCols(t.Context(), u, "is_active", "prohibit_login"))
	assert.Nil(t, iamUser(t.Context(), token), "a prohibited account resolves to nobody")
}

// provision records what the admin API records for an account it makes for an
// IAM identity: login_name is the subject.
func provision(t *testing.T, sub string, id int64) *user_model.User {
	t.Helper()
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: id})
	u.LoginName = sub
	require.NoError(t, user_model.UpdateUserCols(t.Context(), u, "login_name"))
	return u
}

// An account an administrator provisioned for an IAM identity takes that
// identity's token without a sign-in having linked it: login_name is the subject.
func TestIAMTokenResolvesTheProvisionedAccount(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)
	u := provision(t, "iam-subject-4", 4)

	got := iamUser(t.Context(), p.sign(t, p.url, "iam-subject-4", time.Hour))
	require.NotNil(t, got, "a token for a provisioned subject resolves")
	assert.Equal(t, u.ID, got.ID)

	assert.Nil(t, iamUser(t.Context(), p.sign(t, p.url, "iam-subject-5", time.Hour)), "a subject no account names resolves to nobody")
	assert.Nil(t, iamUser(t.Context(), p.sign(t, p.url, "IAM-Subject-4", time.Hour)), "the match is exact")
}

// The link a sign-in wrote outranks a login_name naming the same subject.
func TestIAMTokenLinkOutranksLoginName(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)
	provision(t, "iam-subject-4", 4)
	linked := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	link(t, "iam-subject-4", linked)

	got := iamUser(t.Context(), p.sign(t, p.url, "iam-subject-4", time.Hour))
	require.NotNil(t, got)
	assert.Equal(t, linked.ID, got.ID, "the linked account, not the provisioned one")
}

// Two accounts naming one subject is not a choice to make on the caller's
// behalf, so the subject resolves to nobody.
func TestIAMTokenRefusedWhenTheLoginNameIsAmbiguous(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)
	provision(t, "iam-subject-4", 4)
	provision(t, "iam-subject-4", 5)

	assert.Nil(t, iamUser(t.Context(), p.sign(t, p.url, "iam-subject-4", time.Hour)))
}

// A provisioned account that may not sign in may not sign in with its IAM token
// either, exactly as for a linked one.
func TestIAMTokenRefusedWhenTheProvisionedAccountMayNotSignIn(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)
	u := provision(t, "iam-subject-4", 4)
	token := p.sign(t, p.url, "iam-subject-4", time.Hour)
	require.NotNil(t, iamUser(t.Context(), token), "the account resolves while it may sign in")

	u.IsActive = false
	require.NoError(t, user_model.UpdateUserCols(t.Context(), u, "is_active"))
	assert.Nil(t, iamUser(t.Context(), token), "a deactivated account resolves to nobody")

	u.IsActive, u.ProhibitLogin = true, true
	require.NoError(t, user_model.UpdateUserCols(t.Context(), u, "is_active", "prohibit_login"))
	assert.Nil(t, iamUser(t.Context(), token), "a prohibited account resolves to nobody")
}

// A link the old OAuth2 login source wrote resolves too. Every link here is IAM's,
// so the source a link names is history, not a second identity: an account linked
// before the forge stopped keeping sources still signs in and still pushes.
func TestIAMTokenResolvesALinkFromAnyEarlierSource(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	linkFrom(t, 7, "sub-from-the-old-source", u)

	got := iamUser(t.Context(), p.sign(t, p.url, "sub-from-the-old-source", time.Hour))
	require.NotNil(t, got)
	assert.Equal(t, u.ID, got.ID)
}

// One subject linked to two accounts names neither.
func TestIAMTokenRefusedWhenTheLinkIsAmbiguous(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	p := newIDP(t)
	issuedBy(t, p.url)
	linkFrom(t, 0, "sub-twice", unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}))
	linkFrom(t, 7, "sub-twice", unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4}))

	assert.Nil(t, iamUser(t.Context(), p.sign(t, p.url, "sub-twice", time.Hour)))
}

func TestIAMMachineAuthorityIsExplicitAndBoundToTheVerifiedSubject(t *testing.T) {
	before := setting.IAM.MachineSubject
	t.Cleanup(func() { setting.IAM.MachineSubject = before })
	admin := &user_model.User{IsAdmin: true}
	ordinary := &user_model.User{}
	for _, tc := range []struct {
		configured, subject string
		user                *user_model.User
		want                auth_model.AccessTokenScope
	}{
		{"", "machine", admin, auth_model.AccessTokenScopeWriteRepository},
		{"machine", "human", admin, auth_model.AccessTokenScopeWriteRepository},
		{"machine", "Machine", admin, auth_model.AccessTokenScopeWriteRepository},
		{"machine", "machine", ordinary, auth_model.AccessTokenScopeWriteRepository},
		{"machine", "machine", admin, auth_model.AccessTokenScopeAll},
	} {
		setting.IAM.MachineSubject = tc.configured
		assert.Equal(t, tc.want, iamScope(&iamIdentity{user: tc.user, subject: tc.subject}))
	}
}

func TestIAMBuildReaderCannotWriteOrAdminister(t *testing.T) {
	oldMachine, oldReader := setting.IAM.MachineSubject, setting.IAM.ReaderSubject
	t.Cleanup(func() { setting.IAM.MachineSubject, setting.IAM.ReaderSubject = oldMachine, oldReader })
	setting.IAM.MachineSubject, setting.IAM.ReaderSubject = "control", "build-reader"
	reader := &iamIdentity{user: &user_model.User{IsAdmin: true}, subject: "build-reader"}
	assert.Equal(t, "reader", iamRole(reader))
	assert.Equal(t, auth_model.AccessTokenScopeReadRepository+","+auth_model.AccessTokenScopeReadPackage, iamScope(reader))
	setting.IAM.MachineSubject = "build-reader"
	assert.Equal(t, auth_model.AccessTokenScopeReadRepository, iamScope(reader), "colliding subject configuration never grants write or machine authority")
}
