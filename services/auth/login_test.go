// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/hanzoai/git/modules/setting"
	"github.com/hanzoai/git/modules/test"
)

// RFC 7636 Appendix B: the verifier and the S256 challenge it must produce.
func TestAttemptChallengeIsS256(t *testing.T) {
	a := Attempt{Verifier: "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"}
	assert.Equal(t, "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM", a.Challenge())

	b, c := NewAttempt("/"), NewAttempt("/")
	assert.NotEqual(t, b.State, c.State)
	assert.Len(t, b.Verifier, 43, "RFC 7636 §4.1: 43 to 128 characters")
	assert.NotEqual(t, b.State, b.Verifier)
	assert.NotEqual(t, b.Verifier, b.Nonce)
}

// An IAM that cannot say which methods it offers leaves the password, which every
// IAM application can be asked for, and nothing it cannot vouch for.
func TestSignInMethodsWithoutAnAnswerOffersThePassword(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	defer test.MockVariableValue(&setting.IAM.Issuer, srv.URL)()
	defer test.MockVariableValue(&setting.IAM.ClientID, "hanzo-git")()

	assert.Equal(t, Methods{Password: true}, SignInMethods(t.Context()))
}

func TestSignInMethodsReadsIAM(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		assert.Equal(t, "/v1/iam/auth/methods", r.URL.Path)
		assert.Equal(t, "hanzo-git", r.URL.Query().Get("clientId"))
		_, _ = w.Write([]byte(`{"status":"ok","data":{"password":true,"code":false,"webauthn":true,"oauth":[{"name":"provider-github","type":"GitHub"}]}}`))
	}))
	defer srv.Close()
	defer test.MockVariableValue(&setting.IAM.Issuer, srv.URL)()
	defer test.MockVariableValue(&setting.IAM.ClientID, "hanzo-git")()

	want := Methods{Password: true, WebAuthn: true, OAuth: []Provider{{Name: "provider-github", Type: "GitHub"}}}
	assert.Equal(t, want, SignInMethods(t.Context()))
	assert.Equal(t, want, SignInMethods(t.Context()))
	assert.Equal(t, 1, asked, "read once a minute, not once a page")
}

// IAM says how long its answer holds; with nothing said, a minute.
func TestSignInMethodsKeepsIAMsAnswerAsLongAsIAMSays(t *testing.T) {
	assert.Equal(t, time.Duration(0), fresh("no-store"))
	assert.Equal(t, time.Duration(0), fresh("private, no-cache"))
	assert.Equal(t, 30*time.Second, fresh("public, max-age=30"))
	assert.Equal(t, methodsTTL, fresh(""))
	assert.Equal(t, methodsTTL, fresh("max-age=soon"))

	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(`{"status":"ok","data":{"password":true}}`))
	}))
	defer srv.Close()
	defer test.MockVariableValue(&setting.IAM.Issuer, srv.URL)()
	defer test.MockVariableValue(&setting.IAM.ClientID, "hanzo-git")()
	SignInMethods(t.Context())
	SignInMethods(t.Context())
	assert.Equal(t, 2, asked, "an answer IAM says not to keep is asked again")
}
