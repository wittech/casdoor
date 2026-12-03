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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beego/beego/v2/server/web/context"
)

func TestMobileRequestRejectsSecretsAndMalformedBodies(t *testing.T) {
	for _, body := range []string{`null`, `[]`, `{}`, `{"clientId":"app","clientSecret":"secret"}`, `{"userId":"victim"}`, `{} {}`, strings.Repeat("x", 16*1024+1)} {
		_, err := decodeMobileRequest([]byte(body))
		// An empty object is syntactically valid; endpoint-specific validation
		// rejects its missing credentials, while forbidden fields fail here.
		if body != "{}" && err == nil {
			t.Fatalf("accepted %s", body[:min(len(body), 80)])
		}
	}
	req, err := decodeMobileRequest([]byte(`{"clientId":" app ","username":" alice ","password":" secret "}`))
	if err != nil || req.ClientId != "app" || req.Username != "alice" || req.Password != " secret " {
		t.Fatalf("incorrect parsing: %v", err)
	}
}

func TestMobileBearerRequiresHeaderScheme(t *testing.T) {
	for _, header := range []string{"", "token", "Basic token", "Bearer", "Bearer first second"} {
		if mobileBearer(header) != "" {
			t.Fatalf("accepted %q", header)
		}
	}
	if mobileBearer("bearer value") != "value" {
		t.Fatal("Bearer scheme must be case insensitive")
	}
}

func TestMobileHTTPRejectsCookieAndQueryAuthentication(t *testing.T) {
	for _, path := range []string{"/api/mobile/auth/me", "/api/mobile/auth/me?access_token=not-a-token"} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.AddCookie(&http.Cookie{Name: "casdoor_session_id", Value: "some-session"})
		ctx := context.NewContext()
		ctx.Reset(recorder, request)
		controller := &ApiController{}
		controller.Init(ctx, "ApiController", "MobileAuth", controller)
		controller.Prepare()
		controller.MobileAuth()
		if recorder.Code != 401 || !strings.Contains(recorder.Body.String(), "SESSION_EXPIRED") {
			t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("credential response can be cached")
		}
	}
}

func TestMobileHTTPRejectsUnconfiguredApplication(t *testing.T) {
	t.Setenv("mobileAuthApplications", "{}")
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/mobile/auth/login/password", strings.NewReader(`{"clientId":"not-allowed","username":"alice","password":"do-not-log"}`))
	request.Header.Set("Content-Type", "application/json")
	ctx := context.NewContext()
	ctx.Reset(recorder, request)
	controller := &ApiController{}
	controller.Init(ctx, "ApiController", "MobileAuth", controller)
	controller.MobileAuth()
	if recorder.Code != 403 || strings.Contains(recorder.Body.String(), "do-not-log") {
		t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
	}
}
