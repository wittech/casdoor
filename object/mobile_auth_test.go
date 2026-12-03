// Copyright 2021 The Casdoor Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package object

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/casdoor/casdoor/form"
	"github.com/casdoor/casdoor/util"
	"github.com/xorm-io/xorm"
)

func mobileFixture(t *testing.T) {
	t.Helper()
	engine, err := xorm.NewEngine("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	engine.SetMaxOpenConns(1)
	if err = engine.Sync2(new(MobileSession), new(MobileWechatBinding), new(MobileBindingTicket), new(MobileRateLimit), new(Token), new(VerificationRecord)); err != nil {
		t.Fatal(err)
	}
	previous := ormer
	ormer = &Ormer{Engine: engine}
	t.Cleanup(func() { ormer = previous; _ = engine.Close() })
}

func insertMobileTestSession(t *testing.T, id, client string) *MobileSession {
	t.Helper()
	s := &MobileSession{Id: id, TokenName: "token-" + id, TokenOwner: "admin", RefreshHash: getTokenHash("refresh-" + id), ClientId: client, UserId: "user", AuthTime: time.Now().Unix(), State: "active"}
	if _, err := ormer.Engine.Insert(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMobileConcurrentRefreshClaim(t *testing.T) {
	mobileFixture(t)
	s := insertMobileTestSession(t, "session", "client")
	var winners atomic.Int32
	var group sync.WaitGroup
	for i := 0; i < 20; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			ok, err := claimMobileSession(s, "refreshing")
			if err != nil {
				t.Error(err)
			}
			if ok {
				winners.Add(1)
			}
		}()
	}
	group.Wait()
	if winners.Load() != 1 {
		t.Fatalf("refresh winners = %d", winners.Load())
	}
	if _, err := mobileSessionForToken(&Token{Name: s.TokenName, GrantType: mobileGrantPrefix + "password", TokenType: "Bearer", ExpiresIn: 3600}); err == nil {
		t.Fatal("refreshing session accepted")
	}
}

func TestMobileBindingAtomicityAndIsolation(t *testing.T) {
	mobileFixture(t)
	s := insertMobileTestSession(t, "session", "client")
	now := time.Now().Unix()
	ticket := &MobileBindingTicket{Id: "ticket", ClientId: "client", Organization: "org", AppId: "wx-app", OpenId: "wx-user", ExpiresAt: now + 300}
	if _, err := ormer.Engine.Insert(ticket); err != nil {
		t.Fatal(err)
	}
	other := insertMobileTestSession(t, "other", "other-client")
	if err := bindMobileWechatTicket(ticket, "user", other, now); err == nil {
		t.Fatal("cross-client ticket accepted")
	}
	if err := bindMobileWechatTicket(ticket, "user", s, now); err != nil {
		t.Fatal(err)
	}
	if err := bindMobileWechatTicket(ticket, "user", s, now); err == nil {
		t.Fatal("ticket replay accepted")
	}
	second := *ticket
	second.Id = "second"
	if _, err := ormer.Engine.Insert(&second); err != nil {
		t.Fatal(err)
	}
	if err := bindMobileWechatTicket(&second, "another-user", s, now); err == nil {
		t.Fatal("identity rebound to another user")
	}
	stored := &MobileBindingTicket{}
	if _, err := ormer.Engine.ID(second.Id).Get(stored); err != nil || stored.Used {
		t.Fatalf("failed binding did not roll back: %+v %v", stored, err)
	}
	if err := bindMobileWechatTicket(&second, "user", s, now+301); err == nil {
		t.Fatal("expired ticket accepted")
	}
	if mobileWechatKey("org", "app", "openid") == mobileWechatKey("another-org", "app", "openid") {
		t.Fatal("identity keys are not organization scoped")
	}
}

func TestMobileVerificationConsumedOnce(t *testing.T) {
	mobileFixture(t)
	record := &VerificationRecord{Owner: "org", Name: "code", Code: "123456"}
	if _, err := ormer.Engine.Insert(record); err != nil {
		t.Fatal(err)
	}
	var successes atomic.Int32
	var group sync.WaitGroup
	for i := 0; i < 10; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if consumeMobileVerification(record) == nil {
				successes.Add(1)
			}
		}()
	}
	group.Wait()
	if successes.Load() != 1 {
		t.Fatalf("code consumed %d times", successes.Load())
	}
}

func TestMobileLogoutIsCurrentSessionOnly(t *testing.T) {
	mobileFixture(t)
	first := insertMobileTestSession(t, "one", "client")
	second := insertMobileTestSession(t, "two", "client")
	for _, s := range []*MobileSession{first, second} {
		_, err := AddToken(&Token{Owner: "admin", Name: s.TokenName, Organization: "org", Application: "app", User: "alice", CreatedTime: util.GetCurrentTime(), GrantType: mobileGrantPrefix + "password", TokenType: "Bearer", ExpiresIn: 3600, AccessToken: "access-" + s.Id, RefreshToken: "refresh-" + s.Id})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := MobileLogout(&form.MobileAuthRequest{ClientId: "wrong-client", RefreshToken: "refresh-one"}); err != nil {
		t.Fatal(err)
	}
	token, _ := GetTokenByAccessToken("access-one")
	if token.ExpiresIn == 0 {
		t.Fatal("cross-client logout revoked token")
	}
	for i := 0; i < 2; i++ {
		if err := MobileLogout(&form.MobileAuthRequest{ClientId: "client", RefreshToken: "refresh-one"}); err != nil {
			t.Fatal(err)
		}
	}
	token, _ = GetTokenByAccessToken("access-one")
	if token.ExpiresIn != 0 {
		t.Fatal("logout did not expire access token")
	}
	other, _ := GetTokenByAccessToken("access-two")
	if other.ExpiresIn == 0 {
		t.Fatal("logout affected another device")
	}
	if _, _, _, err := MobileAuthenticate("access-one", "127.0.0.1", "en"); err == nil {
		t.Fatal("revoked token accepted")
	}
}

func TestMobileRateLimitAndWindow(t *testing.T) {
	mobileFixture(t)
	for i := 0; i < 6; i++ {
		if err := mobileRateLimit("client", "send", "ip", 120, 6); err != nil {
			t.Fatal(err)
		}
	}
	if err := mobileRateLimit("client", "send", "ip", 120, 6); AsMobileAuthError(err).Code != "TOO_MANY_ATTEMPTS" {
		t.Fatalf("limit not enforced: %v", err)
	}
	for _, tc := range []struct {
		client, ip string
		now        int64
	}{{"client", "ip", 180}, {"other", "ip", 120}, {"client", "other", 120}} {
		if err := mobileRateLimit(tc.client, "send", tc.ip, tc.now, 6); err != nil {
			t.Fatal(err)
		}
	}
}

type mobileRoundTripper func(*http.Request) (*http.Response, error)

func (f mobileRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMobileWechatExchangeValidatesUpstream(t *testing.T) {
	previous := mobileWechatClient
	t.Cleanup(func() { mobileWechatClient = previous })
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"openid":"openid","unionid":"union","access_token":"upstream-secret"}`, true},
		{`{"errcode":40029,"errmsg":"invalid code"}`, false},
		{`{"openid":"openid"}`, false},
		{`not json`, false},
	} {
		mobileWechatClient = &http.Client{Transport: mobileRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host != "api.weixin.qq.com" || req.URL.Scheme != "https" || req.URL.Query().Get("appid") != "app" || req.URL.Query().Get("code") != "code" {
				t.Fatalf("unexpected upstream request: %s", req.URL.Host)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body)), Header: http.Header{}}, nil
		})}
		identity, err := exchangeMobileWechat(context.Background(), &Provider{ClientId: "app", ClientSecret: "secret"}, "code")
		if (err == nil) != tc.valid {
			t.Fatalf("valid=%v got %v", tc.valid, err)
		}
		if tc.valid && identity.OpenId != "openid" {
			t.Fatal("identity missing")
		}
	}
}

func TestMobileDisabledByDefaultAndExactRoutes(t *testing.T) {
	t.Setenv("mobileAuthApplications", "{}")
	if _, _, err := GetMobileApplication("unconfigured"); err == nil {
		t.Fatal("unconfigured application accepted")
	}
	for _, path := range []string{"/api/mobile/auth/me/other", "/api/mobile/auth/get-users", "/api/mobile/auth/wechat/bind/", "/api/get-users"} {
		if IsMobileAuthRoute("GET", path) || IsMobileAuthRoute("POST", path) {
			t.Fatalf("unexpected public route %s", path)
		}
	}
	if IsMobileAuthRoute("POST", "/api/mobile/auth/me") || !IsMobileAuthRoute("GET", "/api/mobile/auth/me") {
		t.Fatal("method isolation failed")
	}
	encoded, _ := json.Marshal(mobileUser(&User{Id: "id", Name: "name", Password: "secret", PasswordSalt: "key"}))
	if strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), "key") {
		t.Fatal("secret leaked in user view")
	}
}

func TestMobileLegacyRefreshCannotBypassClaim(t *testing.T) {
	mobileFixture(t)
	_, err := AddToken(&Token{Owner: "admin", Name: "token", GrantType: mobileGrantPrefix + "password", RefreshToken: "refresh", ExpiresIn: 3600})
	if err != nil {
		t.Fatal(err)
	}
	result, err := RefreshToken(&Application{Owner: "admin", Name: "app"}, "refresh_token", "refresh", "", "client", "", "", "localhost", "", "/api/login/oauth/access_token")
	if err != nil {
		t.Fatal(err)
	}
	if failure, ok := result.(*TokenError); !ok || failure.Error != InvalidGrant {
		t.Fatalf("legacy refresh accepted mobile token: %#v", result)
	}
}

func TestMobilePasswordAndSessionLifecycle(t *testing.T) {
	mobileFixture(t)
	if err := ormer.Engine.Sync2(new(Application), new(Organization), new(User), new(ThirdPartyLink), new(Provider), new(Cert), new(Permission), new(Role), new(Group), new(Flow), new(Syncer), new(Webhook)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("mobileAuthApplications", `{"mobile-client":{"scope":"openid profile","wechatProviders":{"android":"admin/wechat-mobile"}}}`)
	t.Setenv("origin", "https://auth.example.test")
	certificate, privateKey, err := generateRsaKeys(2048, 256, 1, "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	org := &Organization{Owner: "admin", Name: "mobile-org", DefaultApplication: "mobile-app", PasswordType: "plain"}
	app := &Application{Owner: "admin", Name: "mobile-app", Organization: org.Name, ClientId: "mobile-client", EnablePassword: true, EnableCodeSignin: true, ExpireInHours: 1, RefreshExpireInHours: 24, GrantTypes: []string{"password", VerificationCodeGrantType}, TokenFormat: "JWT-Standard", Providers: []*ProviderItem{{Owner: "admin", Name: "wechat-mobile", CanSignIn: true}}}
	user := &User{Owner: org.Name, Name: "alice", Id: "stable-alice", Password: "test-password", SignupApplication: app.Name, Phone: "13800000000", CountryCode: "CN"}
	cert := &Cert{Owner: "admin", Name: "cert-built-in", Certificate: certificate, PrivateKey: privateKey}
	provider := &Provider{Owner: "admin", Name: "wechat-mobile", Category: "OAuth", Type: "WeChat", ClientId: "wx-app", ClientSecret: "server-only-secret"}
	if _, err = ormer.Engine.Insert(org, app, user, cert, provider); err != nil {
		t.Fatal(err)
	}
	if _, err = MobileLogin(&form.MobileAuthRequest{ClientId: app.ClientId, Username: "alice", Password: "wrong"}, "password", "auth.example.test", "127.0.0.1", "en"); err == nil {
		t.Fatal("wrong password accepted")
	}
	login, err := MobileLogin(&form.MobileAuthRequest{ClientId: app.ClientId, Username: "alice", Password: "test-password"}, "password", "auth.example.test", "127.0.0.1", "en")
	if err != nil {
		configured, _, configErr := GetMobileApplication(app.ClientId)
		if configErr == nil {
			t.Logf("password enabled=%v grants=%v policy=%v", configured.IsPasswordEnabled(), configured.GrantTypes, CheckApplicationSignin(configured, user, "127.0.0.1", "en"))
		}
		t.Fatal(err)
	}
	if login.User.Id != user.Id || login.RefreshToken == "" {
		t.Fatal("incomplete login")
	}
	if _, err = MobileMe(login.AccessToken, "127.0.0.1", "en"); err != nil {
		t.Fatal(err)
	}
	verification := &VerificationRecord{Owner: org.Name, Name: "sms-code", User: user.GetId(), Receiver: "+8613800000000", Code: "123456", Time: time.Now().Unix(), CreatedTime: util.GetCurrentTime()}
	if _, err = ormer.Engine.Insert(verification); err != nil {
		t.Fatal(err)
	}
	codeRequest := &form.MobileAuthRequest{ClientId: app.ClientId, Phone: "+8613800000000", CountryCode: "CN", Code: "123456"}
	smsLogin, err := MobileLogin(codeRequest, "verification-code", "auth.example.test", "127.0.0.1", "en")
	if err != nil || smsLogin.User.Id != login.User.Id {
		t.Fatalf("SMS identity mismatch: %v", err)
	}
	if _, err = MobileLogin(codeRequest, "verification-code", "auth.example.test", "127.0.0.1", "en"); err == nil {
		t.Fatal("SMS code replay accepted")
	}
	previousWechatClient := mobileWechatClient
	t.Cleanup(func() { mobileWechatClient = previousWechatClient })
	mobileWechatClient = &http.Client{Transport: mobileRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"openid":"wx-person","access_token":"upstream-token"}`))}, nil
	})}
	_, bindErr := MobileWechatLogin(context.Background(), &form.MobileAuthRequest{ClientId: app.ClientId, Platform: "android", Code: "first-code"}, "auth.example.test", "127.0.0.1", "en")
	failure := AsMobileAuthError(bindErr)
	if failure.Code != "BIND_REQUIRED" {
		t.Fatalf("expected first-login binding, got %v", bindErr)
	}
	ticket := failure.Data.(map[string]interface{})["bindingTicket"].(string)
	if err = MobileWechatBind(&form.MobileAuthRequest{BindingTicket: ticket}, login.AccessToken, "127.0.0.1", "en"); err != nil {
		t.Fatal(err)
	}
	wechatLogin, err := MobileWechatLogin(context.Background(), &form.MobileAuthRequest{ClientId: app.ClientId, Platform: "android", Code: "second-code"}, "auth.example.test", "127.0.0.1", "en")
	if err != nil || wechatLogin.User.Id != login.User.Id {
		t.Fatalf("WeChat identity mismatch: %v", err)
	}
	refreshed, err := MobileRefresh(&form.MobileAuthRequest{ClientId: app.ClientId, RefreshToken: login.RefreshToken}, "auth.example.test", "127.0.0.1", "en")
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.RefreshToken == login.RefreshToken {
		t.Fatal("refresh token was not rotated")
	}
	if _, err = MobileRefresh(&form.MobileAuthRequest{ClientId: app.ClientId, RefreshToken: login.RefreshToken}, "auth.example.test", "127.0.0.1", "en"); err == nil {
		t.Fatal("old refresh token replayed")
	}
	if _, err = MobileMe(login.AccessToken, "127.0.0.1", "en"); err == nil {
		t.Fatal("old access token accepted")
	}
	if err = MobileLogout(&form.MobileAuthRequest{ClientId: app.ClientId, RefreshToken: refreshed.RefreshToken}); err != nil {
		t.Fatal(err)
	}
	if _, err = MobileMe(refreshed.AccessToken, "127.0.0.1", "en"); err == nil {
		t.Fatal("logged out token accepted")
	}
	if _, err = ormer.Engine.Where("owner = ? AND name = ?", user.Owner, user.Name).Cols("is_forbidden").Update(&User{IsForbidden: true}); err != nil {
		t.Fatal(err)
	}
	if _, err = MobileMe(wechatLogin.AccessToken, "127.0.0.1", "en"); err == nil {
		t.Fatal("disabled user accepted")
	}
}

func TestMobileLogoutDuringRefreshSwap(t *testing.T) {
	mobileFixture(t)
	s := insertMobileTestSession(t, "in-flight", "client")
	if ok, err := claimMobileSession(s, "refreshing"); err != nil || !ok {
		t.Fatal(err)
	}
	// The old Token row is already gone, but the refresh has not yet published
	// its replacement. Logout must revoke the metadata so publication fails.
	if err := MobileLogout(&form.MobileAuthRequest{ClientId: "client", RefreshToken: "refresh-in-flight"}); err != nil {
		t.Fatal(err)
	}
	n, err := ormer.Engine.Where("id = ? AND state = ?", s.Id, "refreshing").Cols("state").Update(&MobileSession{State: "active"})
	if err != nil || n != 0 {
		t.Fatalf("refresh resurrected logged out session: %d %v", n, err)
	}
}
