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
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/casdoor/casdoor/captcha"
	"github.com/casdoor/casdoor/conf"
	"github.com/casdoor/casdoor/form"
	"github.com/casdoor/casdoor/util"
)

const mobileGrantPrefix = "urn:casdoor:mobile:"

type MobileAuthConfig struct {
	Scope                    string            `json:"scope"`
	WechatProviders          map[string]string `json:"wechatProviders"`
	MaxActiveTokensPerDevice int               `json:"maxActiveTokensPerDevice"`
}

type MobileAuthError struct {
	Code    string      `json:"code"`
	Message string      `json:"message"`
	Status  int         `json:"-"`
	Data    interface{} `json:"data,omitempty"`
}

func (e *MobileAuthError) Error() string { return e.Code }

func mobileError(status int, code string) error {
	return &MobileAuthError{Status: status, Code: code, Message: code}
}

// MobileSession stores authentication provenance, not a second set of tokens.
// State is also the database CAS guard for refresh versus logout and binding.
type MobileSession struct {
	Id          string `xorm:"varchar(100) pk"`
	TokenName   string `xorm:"varchar(100) unique"`
	TokenOwner  string `xorm:"varchar(100)"`
	RefreshHash string `xorm:"varchar(100) unique"`
	ClientId    string `xorm:"varchar(100) index"`
	// Casdoor's string user.id, not the database extension user.user_id (bigint).
	UserId     string `xorm:"varchar(100) 'casdoor_user_id'"`
	AuthTime   int64
	AuthMethod string `xorm:"varchar(30)"`
	State      string `xorm:"varchar(20)"`
	DeviceId   string `xorm:"varchar(100)"`
	DeviceType string `xorm:"varchar(20)"`
}

type MobileUser struct {
	Id           string `json:"id"`
	Organization string `json:"organization"`
	Username     string `json:"username"`
	DisplayName  string `json:"displayName"`
}

type MobileTokens struct {
	AccessToken  string      `json:"accessToken"`
	RefreshToken string      `json:"refreshToken"`
	TokenType    string      `json:"tokenType"`
	ExpiresIn    int         `json:"expiresIn"`
	User         *MobileUser `json:"user"`
}

func mobileUser(user *User) *MobileUser {
	return &MobileUser{Id: user.Id, Organization: user.Owner, Username: user.Name, DisplayName: user.DisplayName}
}

func GetMobileApplication(clientId string) (*Application, *MobileAuthConfig, error) {
	cfg, err := GetMobileAuthConfig(clientId)
	if err != nil {
		return nil, nil, err
	}
	app, err := GetApplicationByClientId(clientId)
	if err != nil {
		return nil, nil, err
	}
	if app == nil || app.ClientId != clientId || app.DisableSignin || app.DisableRefreshRotation || app.RefreshExpireInHours <= 0 || app.ExpireInHours <= 0 {
		return nil, nil, mobileError(http.StatusForbidden, "APPLICATION_NOT_ALLOWED")
	}
	org, err := GetOrganization(util.GetId(app.Owner, app.Organization))
	if err != nil {
		return nil, nil, err
	}
	if org == nil || org.DisableSignin {
		return nil, nil, mobileError(http.StatusForbidden, "APPLICATION_NOT_ALLOWED")
	}
	copyApp := *app
	copyApp.OrganizationObj = org
	if cfg.Scope == "" {
		cfg.Scope = "openid profile"
	}
	if !IsScopeValid(cfg.Scope, &copyApp) {
		return nil, nil, mobileError(http.StatusForbidden, "APPLICATION_NOT_ALLOWED")
	}
	return &copyApp, cfg, nil
}

func GetMobileAuthConfig(clientId string) (*MobileAuthConfig, error) {
	configs := map[string]*MobileAuthConfig{}
	if err := json.Unmarshal([]byte(conf.GetConfigString("mobileAuthApplications")), &configs); err != nil {
		return nil, mobileError(http.StatusForbidden, "APPLICATION_NOT_ALLOWED")
	}
	cfg := configs[clientId]
	if clientId == "" || cfg == nil {
		return nil, mobileError(http.StatusForbidden, "APPLICATION_NOT_ALLOWED")
	}
	if cfg.MaxActiveTokensPerDevice < 0 || cfg.MaxActiveTokensPerDevice > 20 {
		return nil, mobileError(http.StatusForbidden, "APPLICATION_NOT_ALLOWED")
	}
	return cfg, nil
}

func mobilePolicy(app *Application, user *User, ip, lang string) error {
	if user == nil || user.Id == "" || user.Owner != app.Organization {
		return mobileError(401, "INVALID_CREDENTIALS")
	}
	if user.IsDeleted || user.IsForbidden {
		return mobileError(403, "ACCOUNT_DISABLED")
	}
	if user.IsMfaEnabled() || IsNeedPromptMfa(app.OrganizationObj, user) {
		return mobileError(403, "MFA_REQUIRED")
	}
	if user.NeedUpdatePassword {
		return mobileError(403, "PASSWORD_CHANGE_REQUIRED")
	}
	if err := CheckApplicationSignin(app, user, ip, lang); err != nil {
		return mobileError(403, "SIGNIN_NOT_ALLOWED")
	}
	allowed, err := IsUserOfApplication(user, app)
	if err != nil {
		return err
	}
	if !allowed {
		return mobileError(403, "SIGNIN_NOT_ALLOWED")
	}
	return nil
}

func mobileCaptcha(app *Application, user *User, req *form.MobileAuthRequest, ip, lang string) error {
	username := ""
	if user != nil {
		username = user.Name
	}
	enabled, err := CheckToEnableCaptcha(app, app.Organization, username, ip)
	if err != nil {
		return err
	}
	if !enabled && req.CaptchaToken == "" {
		return nil
	}
	provider, err := GetCaptchaProviderByApplicationObject(app, lang)
	if err != nil {
		return err
	}
	if provider == nil || req.CaptchaType != provider.Type || req.CaptchaToken == "" {
		return mobileError(403, "CAPTCHA_REQUIRED")
	}
	secret := provider.ClientSecret
	if provider.Type == "Default" {
		secret = req.CaptchaId
	}
	service := captcha.GetCaptchaProvider(provider.Type, provider.Endpoint)
	if service == nil {
		return mobileError(403, "CAPTCHA_REQUIRED")
	}
	ok, err := service.VerifyCaptcha(req.CaptchaToken, provider.ClientId, secret, provider.ClientId2)
	if err != nil || !ok {
		return mobileError(403, "CAPTCHA_REQUIRED")
	}
	return nil
}

func mobileCodeUser(app *Application, req *form.MobileAuthRequest) (*User, string, error) {
	national, region, ok := util.GetNormalizedPhone(strings.TrimSpace(req.Phone), strings.ToUpper(strings.TrimSpace(req.CountryCode)))
	if !ok {
		return nil, "", mobileError(400, "INVALID_PHONE")
	}
	phone, ok := util.GetE164Number(national, region)
	if !ok {
		return nil, "", mobileError(400, "INVALID_PHONE")
	}
	req.CountryCode = region
	user, err := GetUserByPhoneWithCountryCode(app.Organization, phone, region)
	return user, phone, err
}

func mobileSmsEnabled(app *Application) bool {
	return app.IsCodeSigninViaSmsEnabled() && (len(app.SigninMethods) == 0 || app.HasSigninMethod("Verification code"))
}

func MobileSendCode(req *form.MobileAuthRequest, ip, lang string) (interface{}, error) {
	app, _, err := GetMobileApplication(req.ClientId)
	if err != nil {
		return nil, err
	}
	if !IsGrantTypeValid(VerificationCodeGrantType, app.GrantTypes) || !mobileSmsEnabled(app) {
		return nil, mobileError(403, "SIGNIN_NOT_ALLOWED")
	}
	user, phone, err := mobileCodeUser(app, req)
	if err != nil {
		return nil, err
	}
	if err = mobileCaptcha(app, user, req, ip, lang); err != nil {
		return nil, err
	}
	result := map[string]int{"retryAfter": app.CodeResendTimeout}
	if result["retryAfter"] <= 0 {
		result["retryAfter"] = 60
	}
	if err = mobileRedisRateLimit(app.ClientId, "phone-send", phone, time.Now().Unix(), 1, int64(result["retryAfter"])); err != nil {
		return nil, err
	}
	// Existing-person-only enrollment. Unknown and ineligible accounts get the
	// same accepted response and no message, without creating users.
	if user == nil || user.IsDeleted || user.IsForbidden || !app.IsCodeSigninAllowedForUser(user) {
		return result, nil
	}
	if err = mobilePolicy(app, user, ip, lang); err != nil {
		return result, nil
	}
	provider, err := app.GetSmsProvider("login", user.GetCountryCode(req.CountryCode))
	if err != nil {
		return nil, err
	}
	if provider == nil {
		return nil, mobileError(503, "SMS_NOT_AVAILABLE")
	}
	if err = SendVerificationCodeToPhone(app.OrganizationObj, user, provider, ip, phone, app, lang); err != nil {
		return nil, mobileError(429, "SEND_NOT_ALLOWED")
	}
	return result, nil
}

func MobileLogin(req *form.MobileAuthRequest, method, host, ip, lang string) (*MobileTokens, error) {
	app, cfg, err := GetMobileApplication(req.ClientId)
	if err != nil {
		return nil, err
	}
	if err = validateMobileDevice(req, cfg); err != nil {
		return nil, err
	}
	var user *User
	switch method {
	case "password":
		if req.Username == "" || req.Password == "" {
			return nil, mobileError(400, "INVALID_REQUEST")
		}
		if !IsGrantTypeValid("password", app.GrantTypes) || !app.IsPasswordEnabled() {
			return nil, mobileError(403, "SIGNIN_NOT_ALLOWED")
		}
		user, err = GetUserByFieldsForSharedApp(app, app.Organization, req.Username)
		if err != nil {
			return nil, err
		}
		if err = mobileCaptcha(app, user, req, ip, lang); err != nil {
			return nil, err
		}
		if user == nil || user.Owner != app.Organization {
			return nil, mobileError(401, "INVALID_CREDENTIALS")
		}
		if user.Ldap != "" {
			if !app.IsPasswordWithLdapEnabled() {
				return nil, mobileError(403, "SIGNIN_NOT_ALLOWED")
			}
			err = CheckLdapUserPassword(user, req.Password, lang)
		} else {
			if user.Password == "" {
				return nil, mobileError(401, "INVALID_CREDENTIALS")
			}
			err = CheckPassword(user, req.Password, lang)
		}
		if err == nil && checkPasswordExpired(user, lang) != nil {
			return nil, mobileError(403, "PASSWORD_CHANGE_REQUIRED")
		}
	case "verification-code":
		if req.Code == "" {
			return nil, mobileError(400, "INVALID_REQUEST")
		}
		if !IsGrantTypeValid(VerificationCodeGrantType, app.GrantTypes) || !mobileSmsEnabled(app) {
			return nil, mobileError(403, "SIGNIN_NOT_ALLOWED")
		}
		var phone string
		user, phone, err = mobileCodeUser(app, req)
		if err != nil {
			return nil, err
		}
		if user == nil || !app.IsCodeSigninAllowedForUser(user) {
			return nil, mobileError(401, "INVALID_VERIFICATION_CODE")
		}
		// Use the same credential checker and consumption as the code grant,
		// without its automatic signup path or issuing before mobile policy checks.
		err = checkMobileSigninCode(user, phone, req.Code, lang)
	default:
		return nil, mobileError(400, "INVALID_REQUEST")
	}
	if err != nil {
		var signinErr *SigninError
		if errors.As(err, &signinErr) && signinErr.Reason == SigninReasonAccountFrozen {
			return nil, mobileError(429, "TOO_MANY_ATTEMPTS")
		}
		if method == "verification-code" {
			return nil, mobileError(401, "INVALID_VERIFICATION_CODE")
		}
		return nil, mobileError(401, "INVALID_CREDENTIALS")
	}
	// The core may support shared organizations; this mobile entry is deliberately
	// scoped to the configured organization, with the same policy for all methods.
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
	return registerMobileToken(app, user, token, method, req, cfg)
}

func registerMobileToken(app *Application, user *User, token *Token, method string, req *form.MobileAuthRequest, cfg *MobileAuthConfig) (*MobileTokens, error) {
	if token.RefreshToken == "" {
		_, _ = ExpireToken(token)
		return nil, mobileError(503, "SESSION_NOT_AVAILABLE")
	}
	deviceId := strings.TrimSpace(req.DeviceId)
	if err := validateMobileDevice(req, cfg); err != nil {
		_, _ = ExpireToken(token)
		return nil, err
	}
	if deviceId == "" {
		deviceId = util.GenerateId()
	}
	deviceType := strings.TrimSpace(req.DeviceType)
	if deviceType == "" {
		deviceType = strings.TrimSpace(req.Platform)
	}
	if deviceType == "" {
		deviceType = "unknown"
	}
	token.GrantType = mobileGrantPrefix + method
	session := &MobileSession{Id: util.GenerateId(), TokenName: token.Name, TokenOwner: token.Owner, RefreshHash: getTokenHash(token.RefreshToken), ClientId: app.ClientId, UserId: user.Id, AuthTime: time.Now().Unix(), AuthMethod: method, State: "active", DeviceId: deviceId, DeviceType: deviceType}
	_, err := ormer.Engine.Where("owner = ? AND name = ?", token.Owner, token.Name).Cols("grant_type").Update(token)
	if err == nil {
		_, err = ormer.Engine.Insert(session)
	}
	if err == nil {
		err = publishMobileAccess(token, app, user, session, cfg.MaxActiveTokensPerDevice)
	}
	if err != nil {
		_, _ = ExpireToken(token)
		_, _ = ormer.Engine.ID(session.Id).Cols("state").Update(&MobileSession{State: "revoked"})
		return nil, err
	}
	return &MobileTokens{token.AccessToken, token.RefreshToken, token.TokenType, token.ExpiresIn, mobileUser(user)}, nil
}

func validateMobileDevice(req *form.MobileAuthRequest, cfg *MobileAuthConfig) error {
	if len(strings.TrimSpace(req.DeviceId)) > 100 || len(req.DeviceType) > 20 || (cfg.MaxActiveTokensPerDevice > 0 && strings.TrimSpace(req.DeviceId) == "") {
		return mobileError(400, "INVALID_DEVICE")
	}
	if cfg.MaxActiveTokensPerDevice > 0 && mobileAccessRedis == nil {
		return mobileError(503, "SESSION_NOT_AVAILABLE")
	}
	return nil
}

func mobileSessionForToken(token *Token) (*MobileSession, error) {
	if token == nil || !strings.HasPrefix(token.GrantType, mobileGrantPrefix) || token.TokenType != "Bearer" || token.ExpiresIn <= 0 {
		return nil, mobileError(401, "SESSION_EXPIRED")
	}
	s := &MobileSession{}
	ok, err := ormer.Engine.Where("token_name = ?", token.Name).Get(s)
	if err != nil {
		return nil, err
	}
	if !ok || s.State != "active" {
		return nil, mobileError(401, "SESSION_EXPIRED")
	}
	return s, nil
}

func MobileAuthenticate(accessToken, ip, lang string) (*Application, *User, *MobileSession, error) {
	if accessToken == "" {
		return nil, nil, nil, mobileError(401, "SESSION_EXPIRED")
	}
	token, err := GetTokenByAccessToken(accessToken)
	if err != nil {
		return nil, nil, nil, err
	}
	s, err := mobileSessionForToken(token)
	if err != nil {
		return nil, nil, nil, err
	}
	expired, _ := util.IsTokenExpired(token.CreatedTime, token.ExpiresIn)
	if expired {
		return nil, nil, nil, mobileError(401, "SESSION_EXPIRED")
	}
	app, _, err := GetMobileApplication(s.ClientId)
	if err != nil {
		return nil, nil, nil, err
	}
	if token.Owner != app.Owner || token.Application != app.Name || token.Organization != app.Organization {
		return nil, nil, nil, mobileError(401, "SESSION_EXPIRED")
	}
	user, err := GetUserByUserId(app.Organization, s.UserId)
	if err != nil {
		return nil, nil, nil, err
	}
	if user == nil || user.Id != s.UserId {
		return nil, nil, nil, mobileError(401, "SESSION_EXPIRED")
	}
	if err = mobilePolicy(app, user, ip, lang); err != nil {
		return nil, nil, nil, err
	}
	return app, user, s, nil
}

func MobileMe(accessToken, ip, lang string) (*MobileUser, error) {
	_, user, _, err := MobileAuthenticate(accessToken, ip, lang)
	if err != nil {
		return nil, err
	}
	return mobileUser(user), nil
}

func claimMobileSession(s *MobileSession, state string) (bool, error) {
	n, err := ormer.Engine.Where("id = ? AND token_name = ? AND state = ?", s.Id, s.TokenName, "active").Cols("state").Update(&MobileSession{State: state})
	return n == 1, err
}

func MobileRefresh(req *form.MobileAuthRequest, host, ip, lang string) (*MobileTokens, error) {
	app, cfg, err := GetMobileApplication(req.ClientId)
	if err != nil {
		return nil, err
	}
	if req.RefreshToken == "" {
		return nil, mobileError(400, "INVALID_REQUEST")
	}
	token, err := GetTokenByRefreshToken(req.RefreshToken)
	if err != nil {
		return nil, err
	}
	s, err := mobileSessionForToken(token)
	if err != nil {
		return nil, err
	}
	if s.ClientId != req.ClientId || token.Owner != app.Owner || token.Application != app.Name || token.Organization != app.Organization {
		return nil, mobileError(401, "SESSION_EXPIRED")
	}
	if cfg.MaxActiveTokensPerDevice > 0 && s.DeviceId == "" {
		return nil, mobileError(401, "SESSION_EXPIRED")
	}
	user, err := GetUserByUserId(app.Organization, s.UserId)
	if err != nil {
		return nil, err
	}
	if user == nil || user.Id != s.UserId {
		return nil, mobileError(401, "SESSION_EXPIRED")
	}
	if err = mobilePolicy(app, user, ip, lang); err != nil {
		return nil, err
	}
	ok, err := claimMobileSession(s, "refreshing")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, mobileError(401, "SESSION_EXPIRED")
	}
	// Fail closed after a claimed refresh fails. A crash cannot reuse the old
	// credential; the user signs in again instead of creating parallel sessions.
	result, err := RefreshToken(app, "refresh_token", req.RefreshToken, "", req.ClientId, "", "", host, "", "/api/mobile/auth/token/refresh")
	if err != nil {
		_, _ = ExpireToken(token)
		return nil, err
	}
	wrapper, ok := result.(*TokenWrapper)
	if !ok {
		_, _ = ExpireToken(token)
		return nil, mobileError(401, "SESSION_EXPIRED")
	}
	newToken, err := GetTokenByAccessToken(wrapper.AccessToken)
	if err != nil {
		return nil, err
	}
	if newToken == nil {
		return nil, mobileError(401, "SESSION_EXPIRED")
	}
	n, err := ormer.Engine.Where("id = ? AND state = ?", s.Id, "refreshing").Cols("token_name", "refresh_hash", "state").Update(&MobileSession{TokenName: newToken.Name, RefreshHash: getTokenHash(newToken.RefreshToken), State: "active"})
	if err != nil || n != 1 {
		_, _ = ExpireToken(newToken)
		if err != nil {
			return nil, err
		}
		return nil, mobileError(401, "SESSION_EXPIRED")
	}
	if err = ExtendUserWithRolesAndPermissions(user); err != nil {
		_, _ = ExpireToken(newToken)
		_, _ = ormer.Engine.ID(s.Id).Cols("state").Update(&MobileSession{State: "revoked"})
		return nil, err
	}
	if err = publishMobileAccess(newToken, app, user, s, cfg.MaxActiveTokensPerDevice); err != nil {
		_, _ = ExpireToken(newToken)
		_, _ = ormer.Engine.ID(s.Id).Cols("state").Update(&MobileSession{State: "revoked"})
		return nil, err
	}
	return &MobileTokens{wrapper.AccessToken, wrapper.RefreshToken, wrapper.TokenType, wrapper.ExpiresIn, mobileUser(user)}, nil
}

func MobileLogout(req *form.MobileAuthRequest) error {
	if req.RefreshToken == "" || req.ClientId == "" {
		return mobileError(400, "INVALID_REQUEST")
	}
	s := &MobileSession{}
	// The hash remains discoverable while the core swaps token rows during a
	// refresh. Logout must still revoke that in-flight session in this window.
	ok, err := ormer.Engine.Where("refresh_hash = ? AND client_id = ?", getTokenHash(req.RefreshToken), req.ClientId).Get(s)
	if err != nil || !ok {
		return err
	}
	oldToken, err := getToken(s.TokenOwner, s.TokenName)
	if err != nil {
		return err
	}
	if err = revokeMobileAccess(oldToken); err != nil {
		return err
	}
	_, err = ormer.Engine.Where("id = ?", s.Id).Cols("state").Update(&MobileSession{State: "revoked"})
	if err != nil {
		return err
	}
	current := &MobileSession{}
	if _, err = ormer.Engine.ID(s.Id).Get(current); err != nil {
		return err
	}
	token, err := getToken(current.TokenOwner, current.TokenName)
	if err != nil || token == nil {
		return err
	}
	_, err = ExpireToken(token)
	return err
}

// Keep implementation details and upstream messages out of public responses.
func AsMobileAuthError(err error) *MobileAuthError {
	var mobileErr *MobileAuthError
	if errors.As(err, &mobileErr) {
		return mobileErr
	}
	return &MobileAuthError{Status: 500, Code: "INTERNAL_ERROR", Message: "Authentication service unavailable"}
}
