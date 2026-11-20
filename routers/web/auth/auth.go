// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

// Package auth starts and ends a browser session, and starts one only from Hanzo
// IAM (login.go).
//
// This instance authenticates against Hanzo IAM and nothing else, so it holds no
// credential to check and issues none. What used to live here was a second
// identity provider running beside hanzo.id — measured on the live instance, it
// served its own /.well-known/openid-configuration (200), its own JWKS at
// /login/oauth/keys (200) and its own /login/oauth/authorize (303) — plus local
// password sign-in and sign-up, e-mail activation, password reset, TOTP,
// WebAuthn, OpenID Connect consumption, and account linking between all of them.
//
// A credential is verified in exactly one place: services/auth/iam.go, which
// checks that Hanzo IAM signed the bearer against the issuer's published keys.
// That path needs no client secret, so every credential-presenting caller — a git
// push, a CI clone, a package pull — works with only the issuer configured here.
// A browser signs in as an OIDC relying party of the same issuer: IAM checks the
// credential and mints the code, and this instance redeems it for the session.
package auth

import (
	"net/http"

	"github.com/hanzoai/git/modules/setting"
	auth_service "github.com/hanzoai/git/services/auth"
	"github.com/hanzoai/git/services/context"
)

// SignOut ends the session this instance is holding, and then the person's Hanzo
// session.
//
// Ending only ours left IAM's session alive on the browser: the sign-in page's one
// button went to IAM, IAM answered from that session, and the person was back as
// the account they had just left, with no way to choose another. Every other Hanzo
// site's sign-out ends the Hanzo session everywhere, so this one does too: the
// browser goes on through IAM's end-session endpoint (auth_service.EndSessionURL),
// which comes back to the sign-in page marked as a sign-out. Without an issuer to
// end it at, the browser lands on that page directly, as before.
func SignOut(ctx *context.Context) {
	HandleSignOut(ctx)
	if to := auth_service.EndSessionURL(ctx); to != "" {
		// http.Redirect, not ctx.Redirect: the address is IAM's, off this site.
		http.Redirect(ctx.Resp, ctx.Req, to, http.StatusSeeOther)
		return
	}
	ctx.Redirect(setting.AppSubURL + auth_service.SignedOut)
}

// HandleSignOut drops the session without answering the request, for a caller
// that has its own answer to write — the event stream ends a revoked session
// mid-poll and must close the stream rather than redirect it.
func HandleSignOut(ctx *context.Context) {
	ctx.Session.Destroy(ctx.Resp, ctx.Req)
	ctx.DeleteSiteCookie(setting.SessionConfig.CookieName)
}
