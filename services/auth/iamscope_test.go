// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"slices"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auth_model "github.com/hanzoai/git/models/auth"
	"github.com/hanzoai/git/models/unittest"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/setting"
	"github.com/hanzoai/git/modules/test/iamtest"
)

// scopeOf signs a token for sub with the given `scope` claim and returns what the
// forge grants it. ok is false when the token is refused outright.
func scopeOf(t *testing.T, p *iamtest.IDP, sub string, extra jwt.MapClaims) (scope auth_model.AccessTokenScope, ok bool) {
	t.Helper()
	tok, err := p.MintWith(p.URL, sub, time.Hour, extra)
	require.NoError(t, err)
	id := iamPrincipal(t.Context(), tok)
	if id == nil {
		return "", false
	}
	return iamScope(id), true
}

// sameScope compares scopes as sets: the order a scope string lists areas in carries no meaning.
func sameScope(t *testing.T, want, got auth_model.AccessTokenScope, msg ...any) {
	t.Helper()
	w, g := want.StringSlice(), got.StringSlice()
	slices.Sort(w)
	slices.Sort(g)
	assert.Equal(t, w, g, msg...)
}

func scoped(s string) jwt.MapClaims { return jwt.MapClaims{"scope": s} }

// setup links "ordinary" to a plain user, "siteadmin" to an administrator, and
// names the machine and reader subjects (both administrators' accounts, as in
// production, so the reader proves it is read-only whatever its account is).
func scopeSetup(t *testing.T) *iamtest.IDP {
	t.Helper()
	require.NoError(t, unittest.PrepareTestDatabase())
	p := iamtest.New(t)
	issuedBy(t, p.URL)
	ordinary := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	require.False(t, ordinary.IsAdmin)
	admin := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	require.True(t, admin.IsAdmin)
	other := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	iamtest.Link(t, "ordinary", ordinary)
	iamtest.Link(t, "siteadmin", admin)
	iamtest.Link(t, "machine", admin)
	iamtest.Link(t, "reader", other)
	oldM, oldR := setting.IAM.MachineSubject, setting.IAM.ReaderSubject
	setting.IAM.MachineSubject, setting.IAM.ReaderSubject = "machine", "reader"
	t.Cleanup(func() { setting.IAM.MachineSubject, setting.IAM.ReaderSubject = oldM, oldR })
	return p
}

func TestIAMScopeOrdinaryUser(t *testing.T) {
	p := scopeSetup(t)
	for _, tc := range []struct {
		name  string
		claim jwt.MapClaims
		want  auth_model.AccessTokenScope
	}{
		{"no claim keeps today's default", nil, "write:repository,write:package"},
		{"empty scope is no claim", scoped(""), "write:repository,write:package"},
		{"OIDC scopes only are no claim", scoped("openid profile email"), "write:repository,write:package"},
		{"garbage is no claim", scoped("%%% ;; \x00 not-a-scope"), "write:repository,write:package"},
		{"read only", scoped("read:repository"), "read:repository"},
		{"write implies read of the area", scoped("write:issue"), "write:issue"},
		{"more than one area, OIDC beside", scoped("openid write:issue read:package"), "write:issue,read:package"},
		{"never wider than asked", scoped("read:repository read:issue"), "read:issue,read:repository"},
		{"admin is above the role", scoped("write:admin"), ""},
		{"all is the role's ceiling and no admin", scoped("all"), "write:activitypub,write:issue,write:misc,write:notification,write:organization,write:package,write:repository,write:user"},
		{"unknown scope grants nothing", scoped("write:bogus"), ""},
		{"unknown beside known keeps the known", scoped("write:bogus read:repository"), "read:repository"},
		{"public-only restricts", scoped("write:repository public-only"), "write:repository,public-only"},
		{"public-only alone", scoped("public-only"), "public-only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := scopeOf(t, p, "ordinary", tc.claim)
			require.True(t, ok)
			sameScope(t, tc.want, got)
			// Whatever it is, it parses, and it is never admin for an ordinary user
			// and never wider than the ordinary ceiling.
			if got != "" {
				_, err := got.Normalize()
				require.NoError(t, err)
				admin, _ := got.HasScope(auth_model.AccessTokenScopeReadAdmin)
				assert.False(t, admin)
			}
		})
	}
}

func TestIAMScopeWrongTypeIsRefused(t *testing.T) {
	p := scopeSetup(t)
	for _, v := range []any{[]string{"write:repository"}, 7, true, map[string]any{"a": 1}} {
		_, ok := scopeOf(t, p, "siteadmin", jwt.MapClaims{"scope": v})
		assert.False(t, ok, "a scope claim of type %T is refused, never read as a grant", v)
	}
}

func TestIAMScopeSiteAdministratorIsNotMachine(t *testing.T) {
	p := scopeSetup(t)
	got, ok := scopeOf(t, p, "siteadmin", scoped("all"))
	require.True(t, ok)
	assert.Equal(t, auth_model.AccessTokenScope("write:activitypub,write:admin,write:issue,write:misc,write:notification,write:organization,write:package,write:repository,write:user"), got)
	got, _ = scopeOf(t, p, "siteadmin", nil)
	assert.Equal(t, auth_model.AccessTokenScopeWriteRepository+","+auth_model.AccessTokenScopeWritePackage, got, "no claim: an administrator is still repository+package-scoped")
}

func TestIAMScopeMachine(t *testing.T) {
	p := scopeSetup(t)
	got, _ := scopeOf(t, p, "machine", nil)
	assert.Equal(t, auth_model.AccessTokenScopeAll, got, "no claim: the machine keeps all")
	got, _ = scopeOf(t, p, "machine", scoped("read:repository"))
	assert.Equal(t, auth_model.AccessTokenScope("read:repository"), got, "a scoped machine token only ever narrows")
	got, _ = scopeOf(t, p, "machine", scoped("all"))
	ok, _ := got.HasScope(auth_model.AccessTokenScopeWriteAdmin)
	assert.True(t, ok)
}

// The build reader is read-only at all times: with no claim, with a write claim,
// with `all`, whoever its account is.
func TestIAMScopeBuildReaderIsAlwaysReadOnly(t *testing.T) {
	p := scopeSetup(t)
	readOnly := auth_model.AccessTokenScope("read:repository,read:package")
	for name, claim := range map[string]jwt.MapClaims{
		"no claim":       nil,
		"empty":          scoped(""),
		"write:*":        scoped("write:repository write:package write:admin write:issue"),
		"all":            scoped("all"),
		"all and public": scoped("all public-only"),
	} {
		got, ok := scopeOf(t, p, "reader", claim)
		require.True(t, ok, name)
		want := readOnly
		if name == "all and public" {
			want += ",public-only"
		}
		sameScope(t, want, got, name)
		for _, w := range []auth_model.AccessTokenScope{"write:repository", "write:package", "write:admin", "write:organization", "write:user", "write:issue"} {
			has, _ := got.HasScope(w)
			assert.False(t, has, "%s: reader holds %s", name, w)
		}
	}
	got, _ := scopeOf(t, p, "reader", scoped("read:repository"))
	assert.Equal(t, auth_model.AccessTokenScope("read:repository"), got, "a reader asking for less gets less")
}

func TestIAMScopeForeignTokensAreRefused(t *testing.T) {
	p := scopeSetup(t)
	other := iamtest.New(t) // another key, another issuer
	for name, tok := range map[string]func() (string, error){
		"another key under our issuer": func() (string, error) { return other.MintScoped(p.URL, "machine", "all", time.Hour) },
		"another issuer":               func() (string, error) { return p.MintScoped(other.URL, "machine", "all", time.Hour) },
	} {
		raw, err := tok()
		require.NoError(t, err)
		assert.Nil(t, iamPrincipal(t.Context(), raw), name)
	}
}

func TestIAMScopeCollidingMachineAndReaderAreReadOnly(t *testing.T) {
	p := scopeSetup(t)
	setting.IAM.MachineSubject = "reader"
	for _, c := range []jwt.MapClaims{nil, scoped("all")} {
		got, ok := scopeOf(t, p, "reader", c)
		// the colliding configuration refuses outright
		if ok {
			ok2, _ := got.HasScope(auth_model.AccessTokenScopeWriteRepository)
			assert.False(t, ok2)
		}
	}
}
