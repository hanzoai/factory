// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

// The sign-in page and its callback. IAM signs the person in; this file opens the
// attempt, draws the form IAM's methods allow, and turns IAM's code into this
// instance's session (services/auth/login.go is the protocol).
//
//   GET  /user/login                   the page: the form, on this origin
//   POST /user/login                   an attempt for the page's own call to IAM
//   GET  /user/oauth2/hanzo            the same attempt through IAM's authorize
//                                      page: a social provider, a second factor,
//                                      a browser without script
//   GET  /user/oauth2/hanzo/callback   every attempt ends here, either way

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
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

// ranked is the order providers are offered in, as on hanzo.ai: Google, Apple,
// GitHub, then any other.
var ranked = []string{"google", "apple", "github"}

// icons are the marks drawn beside a provider of a known kind.
var icons = map[string]string{"google": "hanzo-google", "github": "octicon-mark-github"}

// option is a social provider as the page draws it.
type option struct {
	auth_service.Provider
	Icon string
	Href string
}

// SignIn draws the sign-in: the methods IAM offers this application, on this page.
func SignIn(ctx *context.Context) {
	to := destination(ctx, ctx.FormString("redirect_to"), middleware.GetRedirectToCookie(ctx.Req))
	m := auth_service.SignInMethods(ctx)
	flash, _ := ctx.Data["Flash"].(*middleware.Flash)
	failed := flash != nil && flash.ErrorMsg != ""

	ctx.Data["Title"] = ctx.Tr("auth.login.title")
	ctx.Data["Failed"] = failed
	ctx.Data["To"] = to
	ctx.Data["Ready"] = auth_service.Configured()
	ctx.Data["Methods"] = m
	ctx.Data["Providers"] = providers(m, to)
	ctx.Data["SignUp"] = setting.IAM.SignUp
	ctx.Data["Issuer"] = host(setting.IAM.Issuer)
	ctx.Data["Fallback"] = authorizePath(url.Values{"redirect_to": {to}})
	ctx.Data["Config"] = map[string]any{
		"begin":        setting.AppSubURL + "/user/login",
		"fallback":     setting.AppSubURL + "/user/oauth2/hanzo",
		"to":           to,
		"client":       setting.IAM.ClientID,
		"organization": setting.IAMOrganization(),
		"redirect":     auth_service.RedirectURI(),
		"scope":        auth_service.Scope,
		"password":     m.Password,
		"code":         m.Code,
		"passkey":      m.WebAuthn,
		// A returning person is recognised with nothing typed, once per tab, and not
		// on the page a sign-out or a failed sign-in lands on.
		"resume": auth_service.Configured() && !failed && ctx.FormString("from") != "logout",
		"text":   messages(ctx),
	}
	middleware.DeleteRedirectToCookie(ctx.Resp)
	policy(ctx)
	ctx.HTML(http.StatusOK, tplSignIn)
}

// Begin opens an attempt for the page's own call to IAM and answers what IAM
// needs of it. The verifier stays here.
func Begin(ctx *context.Context) {
	if !auth_service.Configured() {
		ctx.JSON(http.StatusServiceUnavailable, map[string]string{"error": "unconfigured"})
		return
	}
	a, err := open(ctx, destination(ctx, ctx.FormString("redirect_to")))
	if err != nil {
		ctx.ServerError("open sign-in", err)
		return
	}
	ctx.JSON(http.StatusOK, map[string]string{"state": a.State, "challenge": a.Challenge(), "nonce": a.Nonce})
}

// Authorize sends the browser to IAM's authorize page with a new attempt: for a
// social provider (`provider`, one IAM offers), or the issuer's own page with the
// address filled in (`login_hint`).
func Authorize(ctx *context.Context) {
	to := destination(ctx, ctx.FormString("redirect_to"))
	if !auth_service.Configured() {
		fail(ctx, "auth.login.error.unconfigured", to)
		return
	}
	extra := url.Values{}
	if p := ctx.FormString("provider"); p != "" {
		if !slices.ContainsFunc(auth_service.SignInMethods(ctx).OAuth, func(o auth_service.Provider) bool { return o.Name == p }) {
			ctx.NotFound(nil)
			return
		}
		extra.Set("provider", p)
	}
	if hint := strings.TrimSpace(ctx.FormString("login_hint")); hint != "" && len(hint) <= 320 {
		extra.Set("login_hint", hint)
	}
	a, err := open(ctx, to)
	if err != nil {
		ctx.ServerError("open sign-in", err)
		return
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

// register makes the account a new identity signs in to, when this instance makes
// accounts at sign-in ([oauth2_client] ENABLE_AUTO_REGISTRATION). The account is
// provisioned for the subject — login_name is the `sub` — which is how every later
// sign-in and every IAM token finds it (auth_service.Account). A name or address
// another account holds is refused, never linked: a match on either would land an
// identity on somebody else's account.
func register(ctx *context.Context, id *auth_service.Identity) (*user_model.User, error) {
	if setting.Service.AllowOnlyInternalRegistration || !setting.OAuth2Client.EnableAutoRegistration {
		return nil, refusal("auth.login.error.unknown")
	}
	name, err := username(id)
	if err != nil || name == "" || id.Email == "" {
		log.Warn("IAM sign-in: subject %s carries no usable name or address", id.Subject)
		return nil, refusal("auth.login.error.incomplete")
	}
	u := &user_model.User{
		Name:      name,
		FullName:  id.Name,
		Email:     id.Email,
		LoginType: auth_model.OAuth2,
		LoginName: id.Subject,
	}
	active := !setting.OAuth2Client.RegisterEmailConfirm && !setting.Service.RegisterManualConfirm
	meta := &user_model.Meta{InitialIP: ctx.RemoteAddr(), InitialUserAgent: ctx.Req.UserAgent()}
	err = user_model.CreateUser(ctx, u, meta, &user_model.CreateUserOverwriteOptions{IsActive: optional.Some(active)})
	switch {
	case err == nil:
		log.Info("IAM sign-in: account %s created for subject %s", u.Name, id.Subject)
		return u, nil
	case user_model.IsErrUserAlreadyExist(err), user_model.IsErrEmailAlreadyUsed(err):
		return nil, refusal("auth.login.error.taken")
	case user_model.IsErrEmailInvalid(err), user_model.IsErrEmailCharIsNotSupported(err),
		db.IsErrNameReserved(err), db.IsErrNamePatternNotAllowed(err), db.IsErrNameCharsNotAllowed(err):
		return nil, refusal("auth.login.error.incomplete")
	}
	return nil, err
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
	a := auth_service.NewAttempt(to)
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

// providers are IAM's social providers in the order they are offered, each with its
// mark and its link through IAM's authorize page.
func providers(m auth_service.Methods, to string) []option {
	rank := func(kind string) int {
		if i := slices.Index(ranked, strings.ToLower(kind)); i >= 0 {
			return i
		}
		return len(ranked)
	}
	out := make([]option, 0, len(m.OAuth))
	for _, p := range m.OAuth {
		out = append(out, option{
			Provider: p,
			Icon:     icons[strings.ToLower(p.Type)],
			Href:     authorizePath(url.Values{"provider": {p.Name}, "redirect_to": {to}}),
		})
	}
	slices.SortStableFunc(out, func(a, b option) int { return cmp.Compare(rank(a.Type), rank(b.Type)) })
	return out
}

// messages are the page script's sentences, in the reader's language.
func messages(ctx *context.Context) map[string]string {
	out := map[string]string{}
	for _, k := range []string{
		"continue", "busy", "verify", "code_sent", "resent",
		"error.email", "error.password", "error.code", "error.wrong", "error.locked",
		"error.bad_code", "error.no_account", "error.unavailable", "error.send",
		"error.passkey_email", "error.passkey_cancelled", "error.no_passkey",
	} {
		out[k] = ctx.Locale.TrString("auth.login." + k)
	}
	return out
}

// policy is the page's Content-Security-Policy. A password is typed here, so the
// page runs its own script file and nothing inline, talks only to this origin
// (IAM's calls are answered here by the edge), submits only here or to the issuer,
// and is never framed.
func policy(ctx *context.Context) {
	static := "'self'"
	if o := origin(setting.StaticURLPrefix); o != "" {
		static += " " + o
	}
	form := "'self'"
	if o := origin(setting.IAM.Issuer); o != "" {
		form += " " + o
	}
	ctx.Resp.Header().Set("Content-Security-Policy", strings.Join([]string{
		"default-src 'none'",
		"script-src " + static,
		"style-src " + static,
		"img-src " + static,
		"font-src " + static,
		"connect-src 'self'",
		"form-action " + form,
		"frame-ancestors 'none'",
		"base-uri 'none'",
	}, "; "))
}

// origin is scheme://host of an absolute URL, or "".
func origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func host(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}
