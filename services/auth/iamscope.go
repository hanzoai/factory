// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

// What an IAM access token may do here is
//
//	token scopes  ∩  the role's ceiling  ∩  the holder's own permission on the resource
//
// and each term only ever narrows. This file is the first two; the third is what
// every handler already asks (repository and organization permission), and a scope
// never substitutes for it: write:organization does not make anyone an org admin,
// write:admin makes no one a site admin.
//
// THE CLAIM. IAM puts the grant in the access token's `scope` claim, one
// space-separated list (RFC 9068) in which the forge's own scopes (read:<area>,
// write:<area>, public-only, all) ride beside OIDC scopes such as `openid`. IAM has
// already held a request to what its application may be granted; the forge
// holds it again to the role, because the forge does not decide what IAM granted
// and IAM does not decide what a role is.
//
// THE CEILINGS (the role's, from iamRole)
//
//	machine     all
//	reader      read:repository, read:package, whatever is asked
//	repository  an ordinary user: write on repository, issue, organization, package,
//	            user, notification, misc and activitypub. Never admin. A site
//	            administrator's account adds write:admin, and only that.
//
// MISSING OR MALFORMED. A claim naming no forge scope (empty, or OIDC scopes only,
// or garbage that is none of ours) is NO CLAIM, and a token with no claim keeps
// the role's compatibility default (iamDefault): write:repository+write:package
// for a user, all for the machine, read:repository+read:package for the reader. That is
// the safer of the two readings: every token IAM issued before it carried forge
// scopes has exactly this shape, so reading "no forge scope" as "deny" would
// break every caller that has not migrated, while "no claim" can never exceed
// today's default. A claim that names forge scopes is honoured as written: what
// is unknown or above the ceiling is dropped, and a claim of which nothing
// survives grants nothing (the empty scope, which every scoped route refuses).
// A scope claim of the wrong JSON type does not verify at all, so the token is
// refused before this runs.
//
// SUNSET OF THE COMPATIBILITY DEFAULT. Unscoped tokens are counted
// (hanzo_git_iam_tokens_total{scoped="false"}, and one log line per subject per
// hour naming subject and role) so the migration can be watched. The default is
// REMOVED at the first forge release cut on or after 2027-03-01: from then a token
// with no forge scope is granted public-only and nothing else. It is not removed
// before the counter has read zero for a release.

import (
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	auth_model "github.com/hanzoai/git/models/auth"
	"github.com/hanzoai/git/modules/log"
)

var iamTokens = prometheus.NewCounterVec(prometheus.CounterOpts{
	Namespace: "hanzo_git",
	Name:      "iam_tokens_total",
	Help:      "IAM access tokens accepted, by role and whether their scope claim named forge scopes.",
}, []string{"role", "scoped"})

func init() { prometheus.MustRegister(iamTokens) }

// unscopedSeen rate-limits the log line for unscoped tokens to one per subject
// per hour, and is bounded.
var unscopedSeen = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

func noteUnscoped(subject, role string) {
	unscopedSeen.Lock()
	defer unscopedSeen.Unlock()
	if last, ok := unscopedSeen.at[subject]; ok && time.Since(last) < time.Hour {
		return
	}
	if len(unscopedSeen.at) >= 4096 {
		clear(unscopedSeen.at)
	}
	unscopedSeen.at[subject] = time.Now()
	log.Warn("IAM token with no forge scope (compatibility default, sunset 2027-03-01): subject=%q role=%s", subject, role)
}

// forgeAreas are the areas a read:/write: scope names, in the forge's vocabulary.
var forgeAreas = []string{"activitypub", "admin", "issue", "misc", "notification", "organization", "package", "repository", "user"}

func forgeShaped(s string) bool {
	return s == "all" || s == string(auth_model.AccessTokenScopePublicOnly) ||
		strings.HasPrefix(s, "read:") || strings.HasPrefix(s, "write:")
}

// claimed returns the forge-shaped scopes of the claim; none means no claim.
func claimed(claim string) []string {
	var out []string
	for _, s := range strings.Fields(claim) {
		if forgeShaped(s) {
			out = append(out, s)
		}
	}
	return out
}

func iamScope(identity *iamIdentity) auth_model.AccessTokenScope {
	role := iamRole(identity)
	asked := claimed(identity.scope)
	if len(asked) == 0 {
		iamTokens.WithLabelValues(role, "false").Inc()
		noteUnscoped(identity.subject, role)
		return iamDefault(role)
	}
	iamTokens.WithLabelValues(role, "true").Inc()
	return narrowed(asked, iamCeiling(role, identity))
}

// iamDefault is what a token with no forge scope may do: today's behaviour, no wider.
func iamDefault(role string) auth_model.AccessTokenScope {
	switch role {
	case "invalid":
		return auth_model.AccessTokenScopeReadRepository
	case "machine":
		return auth_model.AccessTokenScopeAll
	case "reader":
		return auth_model.AccessTokenScopeReadRepository + "," + auth_model.AccessTokenScopeReadPackage
	default:
		return auth_model.AccessTokenScopeWriteRepository + "," + auth_model.AccessTokenScopeWritePackage
	}
}

// iamCeiling is the most a role may hold, however much is asked.
func iamCeiling(role string, identity *iamIdentity) auth_model.AccessTokenScope {
	switch role {
	case "machine":
		return auth_model.AccessTokenScopeAll
	case "reader":
		return auth_model.AccessTokenScopeReadRepository + "," + auth_model.AccessTokenScopeReadPackage
	case "invalid":
		return auth_model.AccessTokenScopeReadRepository
	}
	var areas []string
	for _, a := range forgeAreas {
		if a == "admin" && !(identity.user != nil && identity.user.IsAdmin) {
			continue
		}
		areas = append(areas, "write:"+a)
	}
	return auth_model.AccessTokenScope(strings.Join(areas, ","))
}

// narrowed is asked ∩ ceiling, by area: write where both allow write, else read
// where both allow read. `all` asks for write on every area; public-only is a
// restriction and rides through whatever the ceiling is. Scopes that are not the
// forge's are dropped.
func narrowed(asked []string, ceiling auth_model.AccessTokenScope) auth_model.AccessTokenScope {
	want := map[string]auth_model.AccessTokenScopeLevel{}
	publicOnly := false
	for _, s := range asked {
		switch {
		case s == "all":
			for _, a := range forgeAreas {
				want[a] = auth_model.Write
			}
		case s == string(auth_model.AccessTokenScopePublicOnly):
			publicOnly = true
		default:
			verb, area, _ := strings.Cut(s, ":")
			if !knownArea(area) {
				continue
			}
			level := auth_model.Read
			if verb == "write" {
				level = auth_model.Write
			}
			want[area] = max(want[area], level)
		}
	}
	var out []string
	for _, a := range forgeAreas {
		switch want[a] {
		case auth_model.Write:
			if ok, _ := ceiling.HasScope(auth_model.AccessTokenScope("write:" + a)); ok {
				out = append(out, "write:"+a)
				continue
			}
			fallthrough
		case auth_model.Read:
			if ok, _ := ceiling.HasScope(auth_model.AccessTokenScope("read:" + a)); ok {
				out = append(out, "read:"+a)
			}
		}
	}
	if publicOnly {
		out = append(out, string(auth_model.AccessTokenScopePublicOnly))
	}
	return auth_model.AccessTokenScope(strings.Join(out, ","))
}

func knownArea(a string) bool {
	for _, k := range forgeAreas {
		if k == a {
			return true
		}
	}
	return false
}
