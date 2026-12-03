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
	"time"
)

// Database-backed fixed windows also limit requests for nonexistent users.
// Per-user password/code failure accounting remains in the existing core.
type MobileRateLimit struct {
	Id        string `xorm:"varchar(100) pk"`
	Attempts  int
	ExpiresAt int64 `xorm:"index"`
}

func MobileCheckRateLimit(clientId, path, ip string) error {
	if _, _, err := GetMobileApplication(clientId); err != nil {
		return err
	}
	limit := 30
	if path == "/api/mobile/auth/verification-code/send" {
		limit = 6
	}
	return mobileRateLimit(clientId, path, ip, time.Now().Unix(), limit)
}

func mobileRateLimit(clientId, path, ip string, now int64, limit int) error {
	return mobileRateLimitWindow(clientId, path, ip, now, limit, 60)
}

func mobileRateLimitWindow(clientId, path, subject string, now int64, limit int, window int64) error {
	key, _ := json.Marshal([]interface{}{clientId, path, subject, now / window})
	id := getTokenHash(string(key))
	n, err := ormer.Engine.Where("id = ? AND attempts < ?", id, limit).Incr("attempts", 1).Update(&MobileRateLimit{})
	if err != nil {
		return err
	}
	if n == 1 {
		return nil
	}
	row := &MobileRateLimit{Id: id, Attempts: 1, ExpiresAt: now + 2*window}
	if _, err = ormer.Engine.Insert(row); err == nil {
		_, err = ormer.Engine.Where("expires_at < ?", now).Delete(&MobileRateLimit{})
		return err
	}
	// An insert racing another process may have lost the unique-key race.
	n, updateErr := ormer.Engine.Where("id = ? AND attempts < ?", id, limit).Incr("attempts", 1).Update(&MobileRateLimit{})
	if updateErr != nil {
		return updateErr
	}
	if n == 1 {
		return nil
	}
	return mobileError(429, "TOO_MANY_ATTEMPTS")
}
