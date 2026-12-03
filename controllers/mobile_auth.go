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

package controllers

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/beego/beego/v2/core/logs"
	"github.com/casdoor/casdoor/form"
	"github.com/casdoor/casdoor/object"
	"github.com/casdoor/casdoor/util"
)

func decodeMobileRequest(body []byte) (*form.MobileAuthRequest, error) {
	if len(body) > 16*1024 {
		return nil, &object.MobileAuthError{Status: 413, Code: "REQUEST_TOO_LARGE", Message: "Request too large"}
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var req *form.MobileAuthRequest
	if err := decoder.Decode(&req); err != nil || req == nil {
		return nil, &object.MobileAuthError{Status: 400, Code: "INVALID_REQUEST", Message: "Invalid JSON request"}
	}
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, &object.MobileAuthError{Status: 400, Code: "INVALID_REQUEST", Message: "Expected one JSON object"}
	}
	req.ClientId = strings.TrimSpace(req.ClientId)
	req.Username = strings.TrimSpace(req.Username)
	return req, nil
}

func mobileBearer(header string) string {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

func (c *ApiController) mobileReply(data interface{}, err error) {
	c.Ctx.Output.Header("Cache-Control", "no-store")
	c.Ctx.Output.Header("Pragma", "no-cache")
	if err != nil {
		failure := object.AsMobileAuthError(err)
		logs.Info("mobile-auth path=%s outcome=%s", c.Ctx.Request.URL.Path, failure.Code)
		c.Ctx.Output.SetStatus(failure.Status)
		if failure.Status == http.StatusUnauthorized {
			c.Ctx.Output.Header("WWW-Authenticate", "Bearer")
		}
		c.Data["json"] = failure
	} else {
		if c.Ctx.Request.Method == http.MethodPost {
			logs.Info("mobile-auth path=%s outcome=OK", c.Ctx.Request.URL.Path)
		}
		c.Data["json"] = map[string]interface{}{"code": "OK", "data": data}
	}
	c.ServeJSON()
}

// MobileAuth authenticates its exact routes independently of cookies or the
// auto-signin filter. me/bind require a database-backed mobile Bearer session;
// refresh/logout authenticate the refresh credential in the request body.
func (c *ApiController) MobileAuth() {
	path := c.Ctx.Request.URL.Path
	if !object.IsMobileAuthRoute(c.Ctx.Request.Method, path) {
		c.mobileReply(nil, &object.MobileAuthError{Status: 405, Code: "METHOD_NOT_ALLOWED", Message: "Method not allowed"})
		return
	}
	ip, lang := util.GetClientIpFromRequest(c.Ctx.Request), c.GetAcceptLanguage()
	accessToken := mobileBearer(c.Ctx.Request.Header.Get("Authorization"))
	if path == "/api/mobile/auth/me" {
		data, err := object.MobileMe(accessToken, ip, lang)
		c.mobileReply(data, err)
		return
	}
	mediaType, _, err := mime.ParseMediaType(c.Ctx.Request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		c.mobileReply(nil, &object.MobileAuthError{Status: 415, Code: "INVALID_CONTENT_TYPE", Message: "Use application/json"})
		return
	}
	body := c.Ctx.Input.RequestBody
	if len(body) == 0 {
		body, err = io.ReadAll(io.LimitReader(c.Ctx.Request.Body, 16*1024+1))
		if err != nil {
			c.mobileReply(nil, err)
			return
		}
	}
	req, err := decodeMobileRequest(body)
	if err != nil {
		c.mobileReply(nil, err)
		return
	}
	if strings.HasPrefix(path, "/api/mobile/auth/login/") || path == "/api/mobile/auth/verification-code/send" {
		if err = object.MobileCheckRateLimit(req.ClientId, path, ip); err != nil {
			c.mobileReply(nil, err)
			return
		}
	}
	var data interface{}
	switch path {
	case "/api/mobile/auth/login/password":
		data, err = object.MobileLogin(req, "password", c.Ctx.Request.Host, ip, lang)
	case "/api/mobile/auth/login/verification-code":
		data, err = object.MobileLogin(req, "verification-code", c.Ctx.Request.Host, ip, lang)
	case "/api/mobile/auth/verification-code/send":
		data, err = object.MobileSendCode(req, ip, lang)
	case "/api/mobile/auth/login/wechat":
		data, err = object.MobileWechatLogin(c.Ctx.Request.Context(), req, c.Ctx.Request.Host, ip, lang)
	case "/api/mobile/auth/wechat/bind":
		err = object.MobileWechatBind(req, accessToken, ip, lang)
		data = map[string]bool{"bound": true}
	case "/api/mobile/auth/token/refresh":
		data, err = object.MobileRefresh(req, c.Ctx.Request.Host, ip, lang)
	case "/api/mobile/auth/logout":
		err = object.MobileLogout(req)
		data = map[string]bool{"loggedOut": true}
	}
	c.mobileReply(data, err)
}
