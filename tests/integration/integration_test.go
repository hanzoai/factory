// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hanzoai/git/models/auth"
	"github.com/hanzoai/git/models/unittest"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/graceful"
	"github.com/hanzoai/git/modules/json"
	"github.com/hanzoai/git/modules/log"
	"github.com/hanzoai/git/modules/setting"
	"github.com/hanzoai/git/modules/test/iamtest"
	"github.com/hanzoai/git/modules/testlogger"
	"github.com/hanzoai/git/modules/util"
	"github.com/hanzoai/git/modules/web"
	"github.com/hanzoai/git/modules/web/middleware"
	"github.com/hanzoai/git/routers"
	auth_service "github.com/hanzoai/git/services/auth"
	git_context "github.com/hanzoai/git/services/context"
	"github.com/hanzoai/git/tests"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
)

var testWebRoutes *web.Router

func testMain(m *testing.M) int {
	defer log.GetManager().Close()

	managerCtx, cancel := context.WithCancel(context.Background())
	graceful.InitManager(managerCtx)
	defer cancel()

	err := tests.InitIntegrationTest()
	if err != nil {
		return testlogger.MainErrorf("InitTest error: %v", err)
	}
	idp, closeIDP := startIDP()
	defer closeIDP()
	testIDP = idp
	testWebRoutes = routers.NormalRoutes()

	err = unittest.InitFixtures(
		unittest.FixturesOptions{
			Dir: filepath.Join(setting.GetGitTestSourceRoot(), "models/fixtures/"),
		},
	)
	if err != nil {
		return testlogger.MainErrorf("InitFixtures: %v", err)
	}

	// FIXME: the console logger is deleted by mistake, so if there is any `log.Fatal`, developers won't see any error message.
	// Instead, "No tests were found",  last nonsense log is "According to the configuration, subsequent logs will not be printed to the console"
	exitCode := m.Run()

	if err = util.RemoveAll(setting.Indexer.IssuePath); err != nil {
		log.Error("Failed to remove indexer path: %v", err)
	}
	if err = util.RemoveAll(setting.Indexer.RepoPath); err != nil {
		log.Error("Failed to remove indexer path: %v", err)
	}
	return exitCode
}

func TestMain(m *testing.M) {
	// -test.list must skip InitIntegrationTest, which requires a database.
	flag.Parse()
	if flag.Lookup("test.list").Value.String() != "" {
		os.Exit(m.Run())
	}
	os.Exit(testMain(m))
}

type TestSession struct {
	jar      http.CookieJar
	userName string
}

func (s *TestSession) GetRawCookie(name string) *http.Cookie {
	baseURL, err := url.Parse(setting.AppURL)
	if err != nil {
		return nil
	}
	for _, c := range s.jar.Cookies(baseURL) {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (s *TestSession) GetSiteCookie(name string) string {
	c := s.GetRawCookie(name)
	if c != nil {
		v, _ := url.QueryUnescape(c.Value)
		return v
	}
	return ""
}

func (s *TestSession) GetCookieFlashMessage() *middleware.Flash {
	cookie := s.GetSiteCookie(git_context.CookieNameFlash)
	return middleware.ParseCookieFlashMessage(cookie)
}

func (s *TestSession) MakeRequest(t testing.TB, rw *RequestWrapper, expectedStatus int) *httptest.ResponseRecorder {
	t.Helper()
	if s == nil {
		return MakeRequest(t, rw, expectedStatus)
	}
	req := rw.Request
	baseURL, err := url.Parse(setting.AppURL)
	assert.NoError(t, err)
	for _, c := range s.jar.Cookies(baseURL) {
		req.AddCookie(c)
	}
	resp := MakeRequest(t, rw, expectedStatus)

	ch := http.Header{}
	ch.Add("Cookie", strings.Join(resp.Header()["Set-Cookie"], ";"))
	cr := http.Request{Header: ch}
	s.jar.SetCookies(baseURL, cr.Cookies())

	return resp
}

const userPassword = "password"

func emptyTestSession(t testing.TB) *TestSession {
	t.Helper()
	jar, err := cookiejar.New(nil)
	assert.NoError(t, err)

	return &TestSession{jar: jar}
}

// The harness signs people in the way production does: through an issuer. A stub
// IAM (iamtest) stands in for Hanzo IAM, and the server's own sign-in and token
// verification run unchanged against it.

// testIDP is the stand-in issuer every test signs in at.
var testIDP *iamtest.IDP

// iamSubject is the IAM subject of a test user. The fixtures' accounts are
// provisioned for their own names (login_name), as an administrator provisions
// them; accounts a test creates are linked at sign-in.
func iamSubject(userName string) string { return strings.ToLower(userName) }

// iamToken is an unscoped access token testIDP signed for userName: it carries no
// forge scope, so the server grants it the compatibility default for its role.
func iamToken(userName string) string {
	tok, err := testIDP.Mint(testIDP.URL, iamSubject(userName), 24*time.Hour)
	if err != nil {
		panic(err)
	}
	return tok
}

// iamScopedToken is iamToken with the scopes in its `scope` claim, as IAM puts a
// grant there: one space-separated list. The server grants the claim narrowed to
// the holder's role, so asking for more than the role allows still gets only the role.
func iamScopedToken(userName string, scopes ...auth.AccessTokenScope) string {
	var claim []string
	for _, s := range scopes {
		claim = append(claim, strings.Split(string(s), ",")...)
	}
	tok, err := testIDP.MintScoped(testIDP.URL, iamSubject(userName), strings.Join(claim, " "), 24*time.Hour)
	if err != nil {
		panic(err)
	}
	return tok
}

// getUserToken returns the credential IAM issues userName for scopes. With none
// asked it is unscoped (the role's default); otherwise the scopes ride in the
// token's claim and the server grants them narrowed to the holder's role.
func getUserToken(t testing.TB, userName string, scopes ...auth.AccessTokenScope) string {
	t.Helper()
	ensureLinked(t, userName)
	if len(scopes) == 0 {
		return iamToken(userName)
	}
	return iamScopedToken(userName, scopes...)
}

// ensureLinked makes userName's IAM subject name that account, as a first sign-in
// would, unless it already does.
func ensureLinked(t testing.TB, userName string) *user_model.User {
	t.Helper()
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: strings.ToLower(userName)})
	if got, err := auth_service.Account(t.Context(), iamSubject(userName)); err != nil || got == nil || got.ID != u.ID {
		iamtest.Link(t, iamSubject(userName), u)
	}
	return u
}

// loginUser signs userName in by the browser flow: the server sends the browser to
// the issuer, the issuer returns it with a code, and the callback makes the session.
func loginUser(t testing.TB, userName string) *TestSession {
	t.Helper()
	session, _ := loginUserTo(t, userName, "")
	return session
}

// loginUserTo is loginUser for a sign-in that began at /user/login?redirect_to=to.
// It also returns the callback's answer, which redirects to where the sign-in goes
// on to.
func loginUserTo(t testing.TB, userName, to string) (*TestSession, *httptest.ResponseRecorder) {
	t.Helper()
	u := ensureLinked(t, userName)
	session := emptyTestSession(t)
	session.userName = userName

	start := "/user/login"
	if to != "" {
		start += "?redirect_to=" + url.QueryEscape(to)
	}
	resp := session.MakeRequest(t, NewRequest(t, "GET", start), http.StatusSeeOther)
	back := testIDP.Approve(t, resp.Header().Get("Location"), iamSubject(userName), u.Email, u.FullName)
	cb, err := url.Parse(back)
	assert.NoError(t, err)
	return session, session.MakeRequest(t, NewRequest(t, "GET", cb.RequestURI()), http.StatusSeeOther)
}

// getTokenForLoggedInUser returns the IAM token of the user a session belongs to.
func getTokenForLoggedInUser(t testing.TB, session *TestSession, scopes ...auth.AccessTokenScope) string {
	t.Helper()
	return getUserToken(t, session.userName, scopes...)
}

type RequestWrapper struct {
	*http.Request
}

// AddBasicAuth presents the way git does: the user's IAM token as the password.
// A password a test names is sent as given, and is refused.
func (req *RequestWrapper) AddBasicAuth(username string, password ...string) *RequestWrapper {
	pass := util.OptionalArg(password, userPassword)
	if pass == userPassword {
		pass = iamScopedToken(username, auth.AccessTokenScopeAll)
	}
	req.Request.SetBasicAuth(username, pass)
	return req
}

func (req *RequestWrapper) AddTokenAuth(token string) *RequestWrapper {
	if token == "" {
		return req
	}
	if !strings.HasPrefix(token, "Bearer ") {
		token = "Bearer " + token
	}
	req.Request.Header.Set("Authorization", token)
	return req
}

func (req *RequestWrapper) SetHeader(name, value string) *RequestWrapper {
	req.Request.Header.Set(name, value)
	return req
}

func NewRequest(t testing.TB, method, urlStr string) *RequestWrapper {
	t.Helper()
	return NewRequestWithBody(t, method, urlStr, nil)
}

func NewRequestf(t testing.TB, method, urlFormat string, args ...any) *RequestWrapper {
	t.Helper()
	return NewRequest(t, method, fmt.Sprintf(urlFormat, args...))
}

func NewRequestWithValues(t testing.TB, method, urlStr string, values map[string]string) *RequestWrapper {
	t.Helper()
	urlValues := url.Values{}
	for key, value := range values {
		urlValues[key] = []string{value}
	}
	return NewRequestWithURLValues(t, method, urlStr, urlValues)
}

func NewRequestWithURLValues(t testing.TB, method, urlStr string, urlValues url.Values) *RequestWrapper {
	t.Helper()
	return NewRequestWithBody(t, method, urlStr, strings.NewReader(urlValues.Encode())).
		SetHeader("Content-Type", "application/x-www-form-urlencoded")
}

func NewRequestWithJSON(t testing.TB, method, urlStr string, v any) *RequestWrapper {
	t.Helper()

	jsonBytes, err := json.Marshal(v)
	assert.NoError(t, err)
	return NewRequestWithBody(t, method, urlStr, bytes.NewBuffer(jsonBytes)).
		SetHeader("Content-Type", "application/json")
}

func NewRequestWithBody(t testing.TB, method, urlStr string, body io.Reader) *RequestWrapper {
	t.Helper()
	if !strings.HasPrefix(urlStr, "http:") && !strings.HasPrefix(urlStr, "https:") && !strings.HasPrefix(urlStr, "/") {
		t.Fatalf("invalid url str: %s", urlStr)
	}
	req, err := http.NewRequest(method, urlStr, body)
	assert.NoError(t, err)
	if req.URL.User != nil {
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(req.URL.User.String())))
	}
	req.RequestURI = req.URL.Path
	if req.URL.RawQuery != "" {
		req.RequestURI += "?" + req.URL.RawQuery
	}
	return &RequestWrapper{req}
}

const NoExpectedStatus = 0

func MakeRequest(t testing.TB, rw *RequestWrapper, expectedStatus int) *httptest.ResponseRecorder {
	t.Helper()
	req := rw.Request
	recorder := httptest.NewRecorder()
	if req.RemoteAddr == "" {
		req.RemoteAddr = "test-mock:12345"
	}
	// Ensure unknown contentLength is seen as -1
	if req.Body != nil && req.ContentLength == 0 {
		req.ContentLength = -1
	}
	testWebRoutes.ServeHTTP(recorder, req)
	if expectedStatus != NoExpectedStatus {
		if expectedStatus != recorder.Code {
			logUnexpectedResponse(t, recorder)
			// don't use "require" which exits the test case and makes "wait group" wait forever
			assert.Equal(t, expectedStatus, recorder.Code, "Request: %s %s", req.Method, req.URL.String())
		}
	}
	return recorder
}

// logUnexpectedResponse logs the contents of an unexpected response.
func logUnexpectedResponse(t testing.TB, recorder *httptest.ResponseRecorder) {
	t.Helper()
	respBytes := recorder.Body.Bytes()
	if len(respBytes) == 0 {
		return
	} else if len(respBytes) < 500 {
		// if body is short, just log the whole thing
		t.Log("Response: ", string(respBytes))
		return
	}
	t.Log("Response length: ", len(respBytes))

	// log the "flash" error message, if one exists
	// we must create a new buffer, so that we don't "use up" resp.Body
	htmlDoc, err := goquery.NewDocumentFromReader(bytes.NewBuffer(respBytes))
	if err != nil {
		return // probably a non-HTML response
	}
	errMsg := htmlDoc.Find(".ui.negative.message:not(.tw-hidden)").Text()
	if len(errMsg) > 0 {
		t.Log("A flash error message was found:", errMsg)
	}
}

// DecodeJSON decodes then response as JSON into typed variable and return it
// HINT: don't use it on existing variable (reuse existing variable):
// if the existing var already contains some values but the new input doesn't, then it leads to wrong test result in edge cases.
// For slice decoding, use: v := DecodeJSON(t, resp, []T{})
func DecodeJSON[T any](t testing.TB, resp *httptest.ResponseRecorder, v T) (ret T) {
	t.Helper()

	// FIXME: JSON-KEY-CASE: for testing purpose only, because many structs don't provide `json` tags, they just use capitalized field names
	decoder := json.NewDecoderCaseInsensitive(resp.Body)
	// don't use "require" which exits the test case and makes "wait group" wait forever
	assert.NoError(t, decoder.Decode(&v))
	return v
}

// startIDP starts the stand-in issuer and configures the server to sign people in
// at it, as a deployment configures Hanzo IAM. user1, the fixtures' administrator,
// is the deployment's machine subject, so its token carries the API authority
// that role is granted; every other token is what any IAM token is.
func startIDP() (*iamtest.IDP, func()) {
	idp := iamtest.Serve()
	setting.IAM.Issuer = idp.URL
	setting.IAM.ClientID = iamtest.ClientID
	setting.IAM.ClientSecret = iamtest.ClientSecret
	setting.IAM.MachineSubject = iamSubject("user1")
	return idp, idp.Close
}
