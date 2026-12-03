// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

// A Hanzo IAM access token IS a git credential here.
//
// Sign-in on this instance is Hanzo IAM's (login.go), so a user HAS no password to
// hand git over https, and the only credential left was a personal access token
// they had to go and make. That is a second credential, with a second lifetime and
// a second revocation, for an identity IAM already issues tokens for. This reads
// the one they already hold.
//
// WHAT IS CHECKED. The same reader every Hanzo service uses (hanzoai/authz over
// the issuer's JWKS): algorithm, key id, signature, issuer, expiry. Issuer and
// keys come from discovery of THIS instance's configured issuer ([iam] ISSUER), so
// the tokens accepted are the ones minted by the identity provider users sign in
// through, and changing that provider changes this with it.
//
// WHOSE TOKEN IT IS is answered by the token's `sub` and nothing else (Account,
// shared with browser sign-in). First against external_login_user, the link a
// sign-in wrote: every link here is IAM's, because no other identity source is
// left to have written one. Failing that, against login_name: the one individual
// account whose login_name is the subject. Only a site administrator sets
// login_name — the admin API and the admin user form; a user's own settings
// cannot — so it records the IAM identity an administrator provisioned the account
// for, as the link records one a sign-in proved. The link outranks it. No other
// claim is trusted to NAME a user — not the email, not the username — because
// those are mutable and a match on one would let a renamed or re-registered
// identity land on somebody else's account. A subject that names no account here,
// or more than one, resolves to nobody.
//
// WHAT IT MAY DO is decided in iamscope.go (token scope ∩ role). With no scope claim it is write:repository,write:package — clone, fetch, push, and package/OCI access. It is deliberately not
// the whole API: a credential that exists so a checkout works has no business
// minting tokens, adding keys, or administering anything, and the sandbox that
// carries one runs code its owner submitted.
//
// The AUDIENCE is not checked, matching the platform reader's documented position:
// IAM sets `aud` to the client that ASKED for the token, not to the server that may
// accept it, so checking it here would mean enumerating every client in the estate
// and 401ing every user of the next one.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	actions_model "github.com/hanzoai/git/models/actions"

	"github.com/hanzoai/authz/edge"
	"github.com/hanzoai/builder"

	"github.com/hanzoai/git/models/db"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/auth/httpauth"
	"github.com/hanzoai/git/modules/log"
	"github.com/hanzoai/git/modules/setting"
)

// IAMTokenMethodName names this credential in the request's LoginMethod, so an
// audit of who pushed what can tell it from a personal access token.
const IAMTokenMethodName = "iam_token"

// jwksTTL is how long verified key material is reused. IAM rotates signing certs
// rarely and a rotation is picked up within this window; it is the same order as
// every other reader of the same JWKS.
const jwksTTL = 15 * time.Minute

// quiet is how long a FAILED discovery is remembered. Without it an unreachable
// provider is re-dialled by every request that carries anything JWT-shaped, each
// waiting out the timeout while holding the lock the next one needs — one
// unreachable host turning into a queue. Short, because the provider coming back
// should not take a quarter of an hour to notice.
const quiet = 30 * time.Second

// reader holds what discovery said of the issuer and the two readers built over
// its keys, and the discovery address and client they were built for, so a
// changed provider rebuilds them instead of verifying against the old one forever.
var reader struct {
	sync.Mutex
	discover string
	client   string
	built    time.Time
	provider *provider
}

// provider is the issuer as this instance uses it: where a browser is sent to sign
// in, where a code is redeemed, where a sign-out ends the person's Hanzo session,
// and the two readers over the issuer's keys.
type provider struct {
	authorize  string
	token      string
	endSession string
	// bearer reads a presented credential. No audience allowlist — see the file
	// comment. The issuer list is what fails closed, and it always has exactly
	// this instance's provider in it.
	bearer *edge.Verifier
	// id reads the ID token a code is redeemed for. It names this client, which
	// OIDC requires of the relying party a token was minted for.
	id *edge.Verifier
}

// iamUser resolves the user a Hanzo IAM access token names, or nil when the
// credential is not one — an empty string, a personal access token, anything this
// instance's identity provider did not sign, or a subject no account here is
// linked or provisioned for. Nil is "not applicable", never "authorized".
type iamIdentity struct {
	user    *user_model.User
	subject string
	// scope is the token's `scope` claim exactly as IAM signed it (iamscope.go).
	scope string
}

func iamUser(ctx context.Context, token string) *user_model.User {
	identity := iamPrincipal(ctx, token)
	if identity == nil {
		return nil
	}
	return identity.user
}

func iamPrincipal(ctx context.Context, token string) *iamIdentity {
	// A JWT and nothing else. Personal access tokens and action tokens are hex, so
	// this declines them without a lookup and without touching the network.
	if strings.Count(token, ".") != 2 || !strings.HasPrefix(token, "ey") {
		return nil
	}
	p := current(ctx)
	if p == nil {
		return nil
	}
	claims, err := p.bearer.VerifyRaw(token)
	if err != nil {
		// Trace, not Error: a credential that is not ours reaching here is ordinary,
		// and the auth chain has other methods left to try.
		log.Trace("IAM Authorization: token not accepted: %v", err)
		return nil
	}
	if setting.IAM.MachineSubject != "" && setting.IAM.MachineSubject == setting.IAM.ReaderSubject && claims.Subject == setting.IAM.MachineSubject {
		log.Error("IAM machine and reader subjects must be distinct")
		return nil
	}
	u, err := Account(ctx, claims.Subject)
	if err != nil {
		log.Error("IAM Authorization: %v", err)
		return nil
	}
	if u == nil {
		log.Trace("IAM Authorization: subject names no account here")
		return nil
	}
	// An account that may not sign in may not sign in HERE either. Every other
	// source in this chain asks (db, ldap, signin), and skipping it would leave
	// one credential that outlives a suspension: the password form is closed to
	// them and their tokens can be revoked, but the IAM token they already hold
	// would keep answering. Deactivation and prohibition are the same answer,
	// and an organisation is not somebody who signs in at all.
	if !u.IsIndividual() || !u.IsActive || u.ProhibitLogin {
		log.Trace("IAM Authorization: account may not sign in")
		return nil
	}
	return &iamIdentity{user: u, subject: claims.Subject, scope: claims.Scope}
}

// Account is the account an IAM subject names here, or nil when none does or the
// subject is ambiguous: the link a sign-in wrote, else the one individual account
// an administrator provisioned for it. Whether the account may sign in is the
// caller's question.
func Account(ctx context.Context, sub string) (*user_model.User, error) {
	if sub == "" {
		return nil, nil //nolint:nilnil // no subject names nobody
	}
	var links []*user_model.ExternalLoginUser
	if err := db.GetEngine(ctx).Where(builder.Eq{"external_id": sub}).Find(&links); err != nil {
		return nil, err
	}
	ids := map[int64]bool{}
	for _, l := range links {
		ids[l.UserID] = true
	}
	switch len(ids) {
	case 0:
		return provisioned(ctx, sub), nil
	case 1:
		u, err := user_model.GetUserByID(ctx, links[0].UserID)
		if user_model.IsErrUserNotExist(err) {
			return nil, nil //nolint:nilnil // a link to a deleted account names nobody
		}
		return u, err
	default:
		return nil, nil //nolint:nilnil // two accounts linked to one subject is not a choice to make for the caller
	}
}

// provisioned returns the one individual account whose login_name is sub, or nil
// when none or more than one is. The comparison is repeated in Go so the match is
// exact on a database whose collation folds case or trailing space.
func provisioned(ctx context.Context, sub string) *user_model.User {
	var users []*user_model.User
	cond := builder.Eq{"login_name": sub, "type": user_model.UserTypeIndividual}
	if err := db.GetEngine(ctx).Where(cond).Limit(2).Find(&users); err != nil {
		log.Error("IAM Authorization: login_name lookup: %v", err)
		return nil
	}
	if len(users) != 1 || users[0].LoginName != sub {
		return nil
	}
	return users[0]
}

// current returns the issuer as discovery describes it, rebuilding when the
// configuration changes or the cache lapses, or nil when none is configured or it
// cannot be reached.
//
// The DISCOVERY document is the source of the issuer, its keys and its endpoints,
// so none of them can be configured to disagree: whatever answers as the provider
// users sign in through is what signs the tokens accepted here.
//
// Verifying a bearer needs the issuer's public keys and nothing else — no client
// credential, no registered source. Requiring one here made every credential this
// instance can verify depend on the prerequisites of BROWSER SIGN-IN, so with no
// client configured a git push, a CI clone and a package pull were all
// unverifiable, though not one of them presents anything but a bearer.
func current(ctx context.Context) *provider {
	reader.Lock()
	defer reader.Unlock()
	if setting.IAM.Issuer == "" {
		return nil
	}
	discover := setting.IAM.Issuer + "/.well-known/openid-configuration"
	fresh := reader.discover == discover && reader.client == setting.IAM.ClientID
	if fresh && reader.provider != nil && time.Since(reader.built) < jwksTTL {
		return reader.provider
	}
	if fresh && reader.provider == nil && time.Since(reader.built) < quiet {
		return nil // the last attempt failed and the provider is still being left alone
	}
	reader.provider, reader.discover, reader.client = nil, discover, setting.IAM.ClientID
	reader.built = time.Now()
	doc, ok := discoverAt(ctx, discover)
	if !ok {
		return nil
	}
	issuers := trustedIssuers(doc.Issuer)
	reader.provider = &provider{
		authorize:  doc.Authorize,
		token:      doc.Token,
		endSession: doc.EndSession,
		bearer:     edge.NewVerifier(doc.JWKS, issuers, nil, jwksTTL),
		id:         edge.NewVerifier(doc.JWKS, issuers, []string{setting.IAM.ClientID}, jwksTTL),
	}
	return reader.provider
}

// platformIssuers are the two spellings of the platform's issuer while it moves from
// hanzo.id to hanzo.ai.
var platformIssuers = []string{"https://hanzo.id", "https://hanzo.ai"}

// trustedIssuers is every issuer whose tokens this instance accepts: the one its
// discovery document names and, when that is the platform's, the platform's other
// spelling, each matched exactly. An organization's own issuer
// (https://hanzo.ai/<org>) is never the platform's.
func trustedIssuers(discovered string) []string {
	if slices.Contains(platformIssuers, discovered) {
		return slices.Clone(platformIssuers)
	}
	return []string{discovered}
}

// discovery is the part of an OIDC discovery document this instance reads.
type discovery struct {
	Issuer     string `json:"issuer"`
	JWKS       string `json:"jwks_uri"`
	Authorize  string `json:"authorization_endpoint"`
	Token      string `json:"token_endpoint"`
	EndSession string `json:"end_session_endpoint"`
}

// discoverAt reads an OIDC discovery document. Not ok on any failure, which leaves
// the credential unresolved rather than verified against a guess.
func discoverAt(ctx context.Context, url string) (doc discovery, ok bool) {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodGet, url, nil)
	if err != nil {
		return doc, false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Error("IAM discovery unreachable: %v", err)
		return doc, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		log.Error("IAM discovery: status %d", resp.StatusCode)
		return doc, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || json.Unmarshal(body, &doc) != nil || doc.Issuer == "" || doc.JWKS == "" {
		log.Error("IAM discovery: unreadable document")
		return doc, false
	}
	doc.Issuer = strings.TrimRight(doc.Issuer, "/")
	return doc, true
}

// IAM accepts a Hanzo IAM access token the way every other service in the estate
// takes one — as a Bearer.
//
// The credential was already accepted here, but only through HTTP Basic, because
// that is how git hands a password over https and the check was written where git
// arrives (basic.go). Every other Hanzo service reads a Bearer, so an API caller
// sent one and got 401 — indistinguishable from a bad token, while the SAME token
// as Basic answered 200. Nothing in the refusal named the scheme, so the shape of
// the credential looked like the problem when only its envelope was.
//
// Scope is decided in one place below (iamScope). This method
// widens HOW the token may be presented, never WHAT it may do.
type IAM struct{}

var _ Method = &IAM{}

// Name returns the name of this authentication method.
func (*IAM) Name() string { return IAMTokenMethodName }

// Verify reads a Bearer (or ?token=) credential and accepts it when IAM signed it
// for a subject an account here is linked or provisioned for. Declines everything
// else so the rest of the chain still runs — a Gitea token reaching this method is
// not ours to answer.
func (*IAM) Verify(req *http.Request, _ http.ResponseWriter, store DataStore, _ SessionStore) (*user_model.User, error) {
	token, ok := parseToken(req)
	if !ok {
		return nil, nil //nolint:nilnil // the auth method is not applicable
	}
	// An Actions task token in the header is the run's own credential, asked before
	// IAM as basic.go asks it. Without this a workflow's `Authorization: token
	// ${{ github.token }}` reached IAM alone, which does not know it, and the run was
	// anonymous on its own repository: a private repository answered 404.
	if task, err := actions_model.GetRunningTaskByToken(req.Context(), token); err == nil && task != nil {
		log.Trace("IAM Authorization: Valid Actions task token for task[%d]", task.ID)
		store.GetData()["LoginMethod"] = ActionTokenMethodName
		return user_model.NewActionsUserWithTaskID(task.ID), nil
	}
	identity := iamPrincipal(req.Context(), token)
	if identity == nil {
		return nil, nil //nolint:nilnil // not an IAM token, or its subject names no account
	}
	log.Trace("IAM Authorization: Valid IAM token for user[%d]", identity.user.ID)
	setIAMTokenScope(store, identity)
	return identity.user, nil
}

// setIAMTokenScope is the ONE place an IAM token's authority is stated, so the git
// path (basic.go) and the API path above cannot drift into granting different
// things for the same credential.
func setIAMTokenScope(store DataStore, identity *iamIdentity) {
	store.GetData()["LoginMethod"] = IAMTokenMethodName
	store.GetData()["IsApiToken"] = true
	store.GetData()["ApiTokenScope"] = iamScope(identity)
	store.GetData()["IAMCredentialRole"] = iamRole(identity)
}

// iamRole is the ceiling class of an IAM credential, decided by the verified
// subject and the linked account:
//
//	machine     the one configured machine subject, and only when its account is a
//	            site administrator: the API authority that account already holds
//	reader      the configured build-reader subject, whoever its account is: read-only
//	invalid     machine and reader configured to the same subject: read:repository
//	repository  everyone else
//
// The reader is decided by the subject alone. It used to require an administrator
// account too, so a reader whose account was an ordinary user fell through to
// "repository" and could write.
func iamRole(identity *iamIdentity) string {
	if identity == nil || identity.user == nil {
		return "repository"
	}
	collide := setting.IAM.MachineSubject != "" && setting.IAM.MachineSubject == setting.IAM.ReaderSubject
	if collide && (identity.subject == setting.IAM.ReaderSubject || identity.user.IsAdmin) {
		return "invalid"
	}
	if setting.IAM.ReaderSubject != "" && identity.subject == setting.IAM.ReaderSubject {
		return "reader"
	}
	if identity.user.IsAdmin && setting.IAM.MachineSubject != "" && identity.subject == setting.IAM.MachineSubject {
		return "machine"
	}
	return "repository"
}

// parseToken pulls the presented bearer out of a request.
//
// It moved here from the deleted oauth2 method, which was its only other caller:
// with the forge no longer issuing tokens, reading one is something only the IAM
// verifier does. The query-string forms stay because a git client and a package
// client both use them where a header is awkward, and DISABLE_QUERY_AUTH_TOKEN
// still governs whether they are honoured.
func parseToken(req *http.Request) (string, bool) {
	_ = req.ParseForm()
	if !setting.DisableQueryAuthToken {
		if token := req.Form.Get("token"); token != "" {
			return token, true
		}
		if token := req.Form.Get("access_token"); token != "" {
			return token, true
		}
	} else if req.Form.Get("token") != "" || req.Form.Get("access_token") != "" {
		log.Warn("API token sent in query string but DISABLE_QUERY_AUTH_TOKEN=true")
	}
	if auHead := req.Header.Get("Authorization"); auHead != "" {
		parsed, ok := httpauth.ParseAuthorizationHeader(auHead)
		if ok && parsed.BearerToken != nil {
			return parsed.BearerToken.Token, true
		}
	}
	return "", false
}
