// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

// The sign-in and its callback. Hanzo IAM signs the person in: this file sends the
// browser to IAM's authorize page with an attempt it opened, and turns IAM's code
// into this instance's session (services/auth/login.go is the protocol).
//
//   GET  /user/login                   straight to IAM; a page with one button only
//                                      when a sign-in failed or after a sign-out
//   GET  /user/sign_up                 straight to Hanzo IAM sign-up (https://hanzo.ai/signup)
//   GET  /user/oauth2/hanzo            the same attempt, as a link
//   GET  /user/oauth2/hanzo/callback   every attempt ends here

import (
	stdCtx "context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	auth_model "github.com/hanzoai/git/models/auth"
	"github.com/hanzoai/git/models/db"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/httplib"
	"github.com/hanzoai/git/modules/log"
	"github.com/hanzoai/git/modules/optional"
	"github.com/hanzoai/git/modules/session"
	"github.com/hanzoai/git/modules/setting"
	"github.com/hanzoai/git/modules/templates"
	"github.com/hanzoai/git/modules/util"
	"github.com/hanzoai/git/modules/web/middleware"
	auth_service "github.com/hanzoai/git/services/auth"
	"github.com/hanzoai/git/services/context"
	user_service "github.com/hanzoai/git/services/user"
)

const tplSignIn templates.TplName = "user/auth/signin"

// keyAttempts is the session key the open attempts live under.
const keyAttempts = "iam.attempts"

// keep is how many attempts one session holds open: the page in a few tabs. The
// oldest goes first.
const keep = 4

// SignIn sends the browser to Hanzo IAM. It draws a page only when a sign-in
// ended without a session (the reason is in the flash) or the person just signed
// out: sending them back at once would sign them in again.
func SignIn(ctx *context.Context) {
	to := destination(ctx, ctx.FormString("redirect_to"), middleware.GetRedirectToCookie(ctx.Req))
	prompt := promptParam(ctx.FormString("prompt"))
	flash, _ := ctx.Data["Flash"].(*middleware.Flash)
	failed := flash != nil && flash.ErrorMsg != ""
	if auth_service.Configured() && !failed && ctx.FormString("from") != "logout" {
		middleware.DeleteRedirectToCookie(ctx.Resp)
		authorize(ctx, to, prompt)
		return
	}
	ctx.Data["Title"] = ctx.Tr("auth.login.title")
	ctx.Data["Ready"] = auth_service.Configured()
	ctx.Data["Href"] = authorizePath(url.Values{"redirect_to": {to}})
	ctx.Data["SwitchHref"] = authorizePath(url.Values{"redirect_to": {to}, "prompt": {"select_account"}})
	ctx.Data["SignOutHref"] = setting.AppSubURL + "/user/logout"
	middleware.DeleteRedirectToCookie(ctx.Resp)
	ctx.HTML(http.StatusOK, tplSignIn)
}

// SignUp sends the browser straight to Hanzo IAM's sign-up page.
func SignUp(ctx *context.Context) {
	if setting.IAM.SignUp != "" {
		http.Redirect(ctx.Resp, ctx.Req, setting.IAM.SignUp, http.StatusSeeOther)
		return
	}
	authorize(ctx, destination(ctx, ctx.FormString("redirect_to"), middleware.GetRedirectToCookie(ctx.Req)), "")
}

// Authorize sends the browser to IAM's authorize page with a new attempt.
// When prompt=select_account or prompt=login is given by a signed-in user, it
// clears the local Forge session first so they can switch Hanzo accounts without
// signing out of Hanzo everywhere.
func Authorize(ctx *context.Context) {
	to := destination(ctx, ctx.FormString("redirect_to"))
	prompt := promptParam(ctx.FormString("prompt"))
	if ctx.IsSigned {
		if prompt == "" {
			ctx.RedirectToCurrentSite(to)
			return
		}
		_ = ctx.Session.Delete(session.KeyUID)
		_ = ctx.Session.Delete(session.KeyUname)
	}
	authorize(ctx, to, prompt)
}

func promptParam(raw string) string {
	switch raw {
	case "select_account", "login":
		return raw
	default:
		return ""
	}
}

func authorize(ctx *context.Context, to, prompt string) {
	if !auth_service.Configured() {
		fail(ctx, "auth.login.error.unconfigured", to)
		return
	}
	a, err := open(ctx, to)
	if err != nil {
		ctx.ServerError("open sign-in", err)
		return
	}
	var extra url.Values
	if prompt != "" {
		extra = url.Values{"prompt": {prompt}}
	}
	target, err := auth_service.AuthorizeURL(ctx, a, extra)
	if err != nil {
		fail(ctx, "auth.login.error.unavailable", to)
		return
	}
	// http.Redirect, not ctx.Redirect: the latter drops the session cookie on a
	// redirect off this site, and the attempt just stored lives in that session.
	http.Redirect(ctx.Resp, ctx.Req, target, http.StatusSeeOther)
}

// Callback finishes an attempt: IAM's code becomes this instance's session for the
// account the identity names.
func Callback(ctx *context.Context) {
	a, ok := take(ctx, ctx.FormString("state"))
	if !ok {
		fail(ctx, "auth.login.error.expired", "")
		return
	}
	if e := ctx.FormString("error"); e != "" {
		log.Info("IAM sign-in ended without a code: %s", e)
		fail(ctx, util.Iif(e == "access_denied", "auth.login.error.cancelled", "auth.login.error.failed"), a.To)
		return
	}
	id, err := auth_service.Redeem(ctx, a, ctx.FormString("code"))
	if err != nil {
		fail(ctx, "auth.login.error.failed", a.To)
		return
	}
	u, err := auth_service.Account(ctx, id.Subject)
	if err != nil {
		ctx.ServerError("Account", err)
		return
	}
	if u == nil {
		if u, err = linkByVerifiedEmail(ctx, id); err != nil {
			ctx.ServerError("link", err)
			return
		}
	}
	if u == nil {
		if u, err = register(ctx, id); err != nil {
			var refused refusal
			if errors.As(err, &refused) {
				fail(ctx, string(refused), a.To)
				return
			}
			ctx.ServerError("register", err)
			return
		}
	}
	if !u.IsIndividual() || !u.IsActive || u.ProhibitLogin {
		log.Info("IAM sign-in refused for %s: the account may not sign in", u.Name)
		ctx.Data["Title"] = ctx.Tr("auth.prohibit_login")
		ctx.HTML(http.StatusOK, "user/auth/prohibit_login")
		return
	}
	if err := signIn(ctx, u); err != nil {
		ctx.ServerError("sign in", err)
		return
	}
	ctx.RedirectToCurrentSite(a.To)
}

// refusal is a sign-in this instance declines, named by the locale key that says
// why to the person.
type refusal string

func (r refusal) Error() string { return string(r) }

// linkByVerifiedEmail binds an existing individual account to id.Subject when
// [oauth2_client] ACCOUNT_LINKING is "auto" and IAM explicitly verified the
// address. Unverified claims, synthetic noreply addresses, and username-only
// collisions are never linked.
func linkByVerifiedEmail(ctx *context.Context, id *auth_service.Identity) (*user_model.User, error) {
	if setting.OAuth2Client.AccountLinking != setting.OAuth2AccountLinkingAuto {
		return nil, nil //nolint:nilnil // auto-linking is not enabled
	}
	email := strings.TrimSpace(id.Email)
	if email == "" || !id.EmailVerified {
		return nil, nil //nolint:nilnil // only IAM-verified emails may auto-link
	}
	if setting.Service.NoReplyAddress != "" && strings.HasSuffix(strings.ToLower(email), "@"+strings.ToLower(setting.Service.NoReplyAddress)) {
		return nil, nil //nolint:nilnil // never link via synthetic noreply address
	}
	u, err := user_model.GetUserByEmail(ctx, email)
	if err != nil {
		if user_model.IsErrUserNotExist(err) {
			return nil, nil //nolint:nilnil // no existing account owns this verified email
		}
		return nil, err
	}
	if u == nil || !u.IsIndividual() {
		return nil, nil //nolint:nilnil // only individual accounts may sign in
	}
	if u.ProhibitLogin && id.Subject != "" && u.LoginName == "seat:"+id.Subject {
		// Pre-cloud#725 platform seats were created with the person's real email
		// and prohibit_login=true. Move this person's own seat onto a synthetic
		// noreply address so register() can create their real interactive account
		// while keeping the seat intact, restricted, and prohibited from sign-in.
		sum := sha256.Sum256([]byte(id.Subject))
		seatEmail := syntheticNoReplyEmail("seat-" + hex.EncodeToString(sum[:8]))
		if err := user_service.ReplacePrimaryEmailAddress(ctx, u, seatEmail); err != nil {
			return nil, err
		}
		log.Info("IAM sign-in: moved pre-725 seat %s (id=%d) for subject %s off real email onto %s", u.Name, u.ID, id.Subject, seatEmail)
		return nil, nil //nolint:nilnil // fall through to register()
	}
	if !u.IsActive || u.ProhibitLogin {
		return u, nil
	}
	if err := db.WithTx(ctx, func(txCtx stdCtx.Context) error {
		// Drop stale external links for this user so Account(sub) resolves unambiguously.
		if err := user_model.RemoveAllAccountLinks(txCtx, u); err != nil {
			return err
		}
		u.LoginType = auth_model.OAuth2
		u.LoginName = id.Subject
		return user_model.UpdateUserCols(txCtx, u, "login_type", "login_name")
	}); err != nil {
		return nil, err
	}
	log.Info("IAM sign-in: linked existing account %s (id=%d) to subject %s via verified email", u.Name, u.ID, id.Subject)
	return u, nil
}

// register makes the account a new identity signs in to, when this instance makes
// accounts at sign-in ([oauth2_client] ENABLE_AUTO_REGISTRATION). The account is
// provisioned for the subject — login_name is the `sub` — which is how every later
// sign-in and every IAM token finds it (auth_service.Account). When a derived
// username is already held by another user/org or reserved, a suffixed username is
// chosen so any new Hanzo user can sign in without colliding with or linking to an
// existing account. An email already held by another account (and not linked above)
// is still refused.
func register(ctx *context.Context, id *auth_service.Identity) (*user_model.User, error) {
	if setting.Service.AllowOnlyInternalRegistration || !setting.OAuth2Client.EnableAutoRegistration {
		return nil, refusal("auth.login.error.unknown")
	}
	candidates := candidateUsernames(id)
	if len(candidates) == 0 {
		log.Warn("IAM sign-in: subject %s carries no usable name", id.Subject)
		return nil, refusal("auth.login.error.incomplete")
	}
	email := strings.TrimSpace(id.Email)
	active := !setting.OAuth2Client.RegisterEmailConfirm && !setting.Service.RegisterManualConfirm
	meta := &user_model.Meta{InitialIP: ctx.RemoteAddr(), InitialUserAgent: ctx.Req.UserAgent()}

	for _, name := range candidates {
		addr := email
		if addr == "" {
			addr = syntheticNoReplyEmail(name)
		}
		u := &user_model.User{
			Name:      name,
			FullName:  id.Name,
			Email:     addr,
			LoginType: auth_model.OAuth2,
			LoginName: id.Subject,
		}
		err := user_model.CreateUser(ctx, u, meta, &user_model.CreateUserOverwriteOptions{IsActive: optional.Some(active)})
		switch {
		case err == nil:
			log.Info("IAM sign-in: account %s created for subject %s", u.Name, id.Subject)
			return u, nil
		case user_model.IsErrEmailAlreadyUsed(err):
			return nil, refusal("auth.login.error.taken")
		case user_model.IsErrEmailInvalid(err), user_model.IsErrEmailCharIsNotSupported(err):
			return nil, refusal("auth.login.error.incomplete")
		case user_model.IsErrUserAlreadyExist(err),
			db.IsErrNameReserved(err), db.IsErrNamePatternNotAllowed(err), db.IsErrNameCharsNotAllowed(err):
			continue
		default:
			return nil, err
		}
	}
	return nil, refusal("auth.login.error.taken")
}

// candidateUsernames returns ordered unique Forge username candidates for id,
// starting with the configured claim and falling back to numbered and subject-hashed
// suffixes so username/org collisions or reserved words never block a new user.
func candidateUsernames(id *auth_service.Identity) []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		n, err := user_model.NormalizeUserName(raw)
		if err != nil || n == "" {
			return
		}
		key := strings.ToLower(n)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, n)
	}
	if primary, err := username(id); err == nil && primary != "" {
		add(primary)
	}
	add(id.PreferredUsername)
	add(id.Nickname)
	if id.Email != "" {
		local, _, _ := strings.Cut(id.Email, "@")
		add(local)
	}

	base := "u"
	if len(out) > 0 {
		base = out[0]
	}
	// Truncate base so suffixes fit comfortably inside Forge's 40-char username limit.
	shortBase := base
	if len(shortBase) > 30 {
		shortBase = strings.TrimRight(shortBase[:30], "-_.")
		if shortBase == "" {
			shortBase = "u"
		}
	}
	for i := 2; i <= 9; i++ {
		add(shortBase + "-" + strconv.Itoa(i))
	}
	if id.Subject != "" {
		sum := sha256.Sum256([]byte(id.Subject))
		tag := hex.EncodeToString(sum[:4])
		add(shortBase + "-" + tag)
		add("u-" + tag)
	}
	return out
}

func syntheticNoReplyEmail(name string) string {
	domain := strings.TrimSpace(setting.Service.NoReplyAddress)
	if domain == "" {
		if d := strings.TrimSpace(setting.Domain); d != "" {
			domain = "users.noreply." + d
		} else {
			domain = "users.noreply.hanzo.ai"
		}
	}
	return name + "@" + domain
}

// username is the name a new account takes, from the claim [oauth2_client]
// USERNAME names.
func username(id *auth_service.Identity) (string, error) {
	switch setting.OAuth2Client.Username {
	case setting.OAuth2UsernameEmail:
		local, _, _ := strings.Cut(id.Email, "@")
		return user_model.NormalizeUserName(local)
	case setting.OAuth2UsernamePreferredUsername:
		return user_model.NormalizeUserName(id.PreferredUsername)
	case setting.OAuth2UsernameNickname:
		return user_model.NormalizeUserName(id.Nickname)
	default:
		return id.Subject, nil
	}
}

// signIn makes this session u's, under a new session id.
func signIn(ctx *context.Context, u *user_model.User) error {
	if _, err := session.RegenerateSession(ctx.Resp, ctx.Req); err != nil {
		return err
	}
	if err := ctx.Session.Set(session.KeyUID, u.ID); err != nil {
		return err
	}
	if err := ctx.Session.Set(session.KeyUname, u.Name); err != nil {
		return err
	}
	if err := ctx.Session.Release(); err != nil {
		return err
	}
	// The account's language, or the one this browser used, is kept with it.
	if u.Language == "" {
		if err := user_service.UpdateUser(ctx, u, &user_service.UpdateOptions{Language: optional.Some(ctx.Locale.Language())}); err != nil {
			return err
		}
	}
	middleware.SetLocaleCookie(ctx.Resp, u.Language, 0)
	return user_service.UpdateUser(ctx, u, &user_service.UpdateOptions{SetLastLogin: true})
}

// open starts an attempt that goes on to to, kept in this session.
func open(ctx *context.Context, to string) (auth_service.Attempt, error) {
	a := auth_service.NewAttempt(ctx, to)
	held := append(attempts(ctx), a)
	if len(held) > keep {
		held = held[len(held)-keep:]
	}
	return a, store(ctx, held)
}

// take removes the attempt state names from this session and returns it.
func take(ctx *context.Context, state string) (auth_service.Attempt, bool) {
	held := attempts(ctx)
	i := slices.IndexFunc(held, func(a auth_service.Attempt) bool { return state != "" && a.State == state })
	if i < 0 {
		return auth_service.Attempt{}, false
	}
	a := held[i]
	if err := store(ctx, slices.Delete(held, i, i+1)); err != nil {
		log.Error("IAM sign-in: session: %v", err)
		return auth_service.Attempt{}, false
	}
	return a, true
}

func attempts(ctx *context.Context) []auth_service.Attempt {
	var held []auth_service.Attempt
	if raw, ok := ctx.Session.Get(keyAttempts).(string); ok {
		_ = json.Unmarshal([]byte(raw), &held)
	}
	return held
}

func store(ctx *context.Context, held []auth_service.Attempt) error {
	raw, err := json.Marshal(held)
	if err != nil {
		return err
	}
	return ctx.Session.Set(keyAttempts, string(raw))
}

// destination is the first of candidates that is a page on this site, or "".
func destination(ctx *context.Context, candidates ...string) string {
	for _, c := range candidates {
		if c != "" && httplib.IsCurrentGitSiteURL(ctx, c) {
			return c
		}
	}
	return ""
}

// fail says why on the sign-in page, which keeps where the sign-in was going.
func fail(ctx *context.Context, key, to string) {
	ctx.Flash.Error(ctx.Tr(key))
	q := url.Values{}
	if to != "" {
		q.Set("redirect_to", to)
	}
	ctx.Redirect(setting.AppSubURL + "/user/login" + query(q))
}

func authorizePath(q url.Values) string {
	if q.Get("redirect_to") == "" {
		q.Del("redirect_to")
	}
	return setting.AppSubURL + "/user/oauth2/hanzo" + query(q)
}

func query(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}
