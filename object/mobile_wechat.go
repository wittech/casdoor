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
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/casdoor/casdoor/form"
)

// The identity key includes organization and AppID. UnionID is stored only as
// verified metadata; it never silently merges people across organizations/apps.
type MobileWechatBinding struct {
	Id           string `xorm:"varchar(100) pk"`
	Organization string `xorm:"varchar(100) index"`
	AppId        string `xorm:"varchar(200)"`
	OpenId       string `xorm:"varchar(200)"`
	UnionId      string `xorm:"varchar(200)"`
	// References user.id within Organization, not the numeric user.user_id.
	UserId    string `xorm:"varchar(100) 'casdoor_user_id' index"`
	CreatedAt int64
}

type MobileBindingTicket struct {
	Id           string `xorm:"varchar(100) pk"` // SHA-256 of the random bearer ticket
	ClientId     string `xorm:"varchar(100)"`
	Organization string `xorm:"varchar(100)"`
	Platform     string `xorm:"varchar(20)"`
	ProviderId   string `xorm:"varchar(201)"` // provider.owner + "/" + provider.name
	AppId        string `xorm:"varchar(200)"`
	OpenId       string `xorm:"varchar(200)"`
	UnionId      string `xorm:"varchar(200)"`
	ExpiresAt    int64  `xorm:"index"`
	Used         bool
}

var mobileWechatClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse },
}

func mobileWechatProvider(app *Application, cfg *MobileAuthConfig, platform string) (*Provider, error) {
	if platform != "android" && platform != "ios" && platform != "harmonyos" {
		return nil, mobileError(400, "INVALID_PLATFORM")
	}
	providerId := cfg.WechatProviders[platform]
	if providerId == "" {
		return nil, mobileError(503, "WECHAT_NOT_AVAILABLE")
	}
	provider, err := GetProvider(providerId)
	if err != nil {
		return nil, err
	}
	if provider == nil || provider.Type != "WeChat" || provider.Category != "OAuth" || provider.ClientId == "" || provider.ClientSecret == "" {
		return nil, mobileError(503, "WECHAT_NOT_AVAILABLE")
	}
	item := app.GetProviderItem(provider.Name)
	if item == nil || !item.CanSignIn || (item.Owner != "" && item.Owner != provider.Owner) {
		return nil, mobileError(403, "SIGNIN_NOT_ALLOWED")
	}
	return provider, nil
}

type mobileWechatIdentity struct {
	OpenId      string `json:"openid"`
	UnionId     string `json:"unionid"`
	AccessToken string `json:"access_token"`
	ErrorCode   int    `json:"errcode"`
}

func exchangeMobileWechat(ctx context.Context, provider *Provider, code string) (*mobileWechatIdentity, error) {
	q := url.Values{"appid": {provider.ClientId}, "secret": {provider.ClientSecret}, "code": {code}, "grant_type": {"authorization_code"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.weixin.qq.com/sns/oauth2/access_token?"+q.Encode(), nil)
	if err != nil {
		return nil, mobileError(502, "WECHAT_NOT_AVAILABLE")
	}
	resp, err := mobileWechatClient.Do(req)
	if err != nil {
		return nil, mobileError(502, "WECHAT_NOT_AVAILABLE")
	}
	defer resp.Body.Close()
	identity := &mobileWechatIdentity{}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(identity) != nil {
		return nil, mobileError(502, "WECHAT_NOT_AVAILABLE")
	}
	if identity.ErrorCode != 0 || identity.OpenId == "" || identity.AccessToken == "" || len(identity.OpenId) > 200 || len(identity.UnionId) > 200 {
		return nil, mobileError(401, "INVALID_CREDENTIALS")
	}
	return identity, nil
}

func mobileWechatKey(org, appId, openId string) string {
	// JSON encoding avoids ambiguity even if any component contains a separator.
	value, _ := json.Marshal([]string{org, appId, openId})
	return getTokenHash(string(value))
}

func newMobileBindingTicket(app *Application, provider *Provider, platform string, identity *mobileWechatIdentity) (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	value := base64.RawURLEncoding.EncodeToString(bytes)
	now := time.Now().Unix()
	// Opportunistic cleanup uses an indexed timestamp and runs only on a real,
	// upstream-verified authorization, never on arbitrary anonymous input.
	if _, err := ormer.Engine.Where("expires_at < ?", now).Delete(&MobileBindingTicket{}); err != nil {
		return "", err
	}
	_, err := ormer.Engine.Insert(&MobileBindingTicket{Id: getTokenHash(value), ClientId: app.ClientId, Organization: app.Organization, Platform: platform, ProviderId: provider.GetId(), AppId: provider.ClientId, OpenId: identity.OpenId, UnionId: identity.UnionId, ExpiresAt: now + 300})
	return value, err
}

func MobileWechatLogin(ctx context.Context, req *form.MobileAuthRequest, host, ip, lang string) (*MobileTokens, error) {
	if req.Code == "" {
		return nil, mobileError(400, "INVALID_REQUEST")
	}
	app, cfg, err := GetMobileApplication(req.ClientId)
	if err != nil {
		return nil, err
	}
	if err = validateMobileDevice(req, cfg); err != nil {
		return nil, err
	}
	provider, err := mobileWechatProvider(app, cfg, req.Platform)
	if err != nil {
		return nil, err
	}
	identity, err := exchangeMobileWechat(ctx, provider, req.Code)
	if err != nil {
		return nil, err
	}
	binding := &MobileWechatBinding{}
	ok, err := ormer.Engine.ID(mobileWechatKey(app.Organization, provider.ClientId, identity.OpenId)).Get(binding)
	if err != nil {
		return nil, err
	}
	if !ok {
		ticket, err := newMobileBindingTicket(app, provider, req.Platform, identity)
		if err != nil {
			return nil, err
		}
		return nil, &MobileAuthError{Status: 409, Code: "BIND_REQUIRED", Message: "Verify an existing account to link WeChat", Data: map[string]interface{}{"bindingTicket": ticket, "expiresIn": 300}}
	}
	user, err := GetUserByUserId(app.Organization, binding.UserId)
	if err != nil {
		return nil, err
	}
	if err = mobilePolicy(app, user, ip, lang); err != nil {
		return nil, err
	}
	scope, ok := IsScopeValidAndExpand(cfg.Scope, app)
	if !ok {
		return nil, mobileError(403, "SIGNIN_NOT_ALLOWED")
	}
	token, tokenErr, err := getUserGrantToken(app, user, scope, host)
	if err != nil {
		return nil, err
	}
	if tokenErr != nil {
		return nil, mobileError(503, "SESSION_NOT_AVAILABLE")
	}
	return registerMobileToken(app, user, token, "wechat", req, cfg)
}

func MobileWechatBind(req *form.MobileAuthRequest, accessToken, ip, lang string) error {
	if req.BindingTicket == "" {
		return mobileError(400, "INVALID_REQUEST")
	}
	app, user, authSession, err := MobileAuthenticate(accessToken, ip, lang)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	if (authSession.AuthMethod != "password" && authSession.AuthMethod != "verification-code") || authSession.AuthTime > now || now-authSession.AuthTime > 300 {
		return mobileError(401, "RECENT_LOGIN_REQUIRED")
	}
	ticket := &MobileBindingTicket{}
	ok, err := ormer.Engine.ID(getTokenHash(req.BindingTicket)).Get(ticket)
	if err != nil {
		return err
	}
	if !ok || ticket.Used || ticket.ExpiresAt <= now || ticket.ClientId != app.ClientId || ticket.Organization != app.Organization {
		return mobileError(409, "BIND_TICKET_EXPIRED")
	}
	_, cfg, err := GetMobileApplication(app.ClientId)
	if err != nil {
		return err
	}
	provider, err := mobileWechatProvider(app, cfg, ticket.Platform)
	if err != nil {
		return err
	}
	if provider.GetId() != ticket.ProviderId || provider.ClientId != ticket.AppId {
		return mobileError(409, "BIND_TICKET_EXPIRED")
	}
	return bindMobileWechatTicket(ticket, user.Id, authSession, now)
}

func bindMobileWechatTicket(ticket *MobileBindingTicket, userId string, authSession *MobileSession, now int64) error {
	s := ormer.Engine.NewSession()
	defer s.Close()
	if err := s.Begin(); err != nil {
		return err
	}
	defer s.Rollback()
	// Lock the exact current session with a conditional write, so logout or
	// refresh cannot race binding. The state is restored within this transaction.
	n, err := s.Where("id = ? AND token_name = ? AND state = ?", authSession.Id, authSession.TokenName, "active").Cols("state").Update(&MobileSession{State: "binding"})
	if err != nil {
		return err
	}
	if n != 1 {
		return mobileError(401, "SESSION_EXPIRED")
	}
	n, err = s.Where("id = ? AND used = ? AND expires_at > ? AND client_id = ? AND organization = ?", ticket.Id, false, now, authSession.ClientId, ticket.Organization).Cols("used").Update(&MobileBindingTicket{Used: true})
	if err != nil {
		return err
	}
	if n != 1 {
		return mobileError(409, "BIND_TICKET_EXPIRED")
	}
	id := mobileWechatKey(ticket.Organization, ticket.AppId, ticket.OpenId)
	existing := &MobileWechatBinding{}
	ok, err := s.ID(id).Get(existing)
	if err != nil {
		return err
	}
	if ok && existing.UserId != userId {
		return mobileError(409, "BIND_CONFLICT")
	}
	if !ok {
		_, err = s.Insert(&MobileWechatBinding{Id: id, Organization: ticket.Organization, AppId: ticket.AppId, OpenId: ticket.OpenId, UnionId: ticket.UnionId, UserId: userId, CreatedAt: now})
		if err != nil {
			return mobileError(409, "BIND_CONFLICT")
		}
	}
	if _, err = s.Where("id = ?", authSession.Id).Cols("state").Update(&MobileSession{State: "active"}); err != nil {
		return err
	}
	return s.Commit()
}

// IsMobileAuthRoute is an exact inventory: unrelated URLs never inherit these
// controllers' credential handling or bypass the normal authorization filters.
func IsMobileAuthRoute(method, path string) bool {
	if method == http.MethodGet {
		return path == "/api/mobile/auth/me"
	}
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/api/mobile/auth/login/password", "/api/mobile/auth/verification-code/send", "/api/mobile/auth/login/verification-code", "/api/mobile/auth/login/wechat", "/api/mobile/auth/wechat/bind", "/api/mobile/auth/token/refresh", "/api/mobile/auth/logout":
		return true
	}
	return false
}
