// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RFC 7636 Appendix B: the verifier and the S256 challenge it must produce.
func TestAttemptChallengeIsS256(t *testing.T) {
	a := Attempt{Verifier: "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"}
	assert.Equal(t, "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM", a.Challenge())

	b, c := NewAttempt(t.Context(), "/"), NewAttempt(t.Context(), "/")
	assert.NotEqual(t, b.State, c.State)
	assert.Len(t, b.Verifier, 43, "RFC 7636 §4.1: 43 to 128 characters")
	assert.NotEqual(t, b.State, b.Verifier)
	assert.NotEqual(t, b.Verifier, b.Nonce)

	// With no request to read a name from, the callback is ROOT_URL's. An attempt a
	// session held from before attempts carried one is redeemed with that too.
	assert.Equal(t, "https://try.example.com/user/oauth2/hanzo/callback", b.RedirectURI)
	assert.Equal(t, b.RedirectURI, Attempt{}.callback())
}

func TestIAMIdentityPayloadEmailVerified(t *testing.T) {
	makeToken := func(claims string) string {
		return "hdr." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".sig"
	}

	id, err := payload(makeToken(`{"sub":"s1","email":"a@hanzo.ai","email_verified":true}`))
	require.NoError(t, err)
	assert.Equal(t, "s1", id.Subject)
	assert.Equal(t, "a@hanzo.ai", id.Email)
	assert.True(t, id.EmailVerified)

	id, err = payload(makeToken(`{"sub":"s2","email":"a@hanzo.ai","email_verified":false}`))
	require.NoError(t, err)
	assert.False(t, id.EmailVerified)

	id, err = payload(makeToken(`{"sub":"s3","email":"a@hanzo.ai"}`))
	require.NoError(t, err)
	assert.False(t, id.EmailVerified)
}
