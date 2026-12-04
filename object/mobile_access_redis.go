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
	"fmt"
	"strings"
	"time"

	"github.com/casdoor/casdoor/conf"
	"github.com/redis/go-redis/v9"
)

const mobileAccessPrefix = "casdoor:mobile:access:v1:"

var mobileAccessRedis redis.Cmdable

// MobileAccessRecord is the read-only contract for business services. A key's
// presence means that this access token is active; its TTL never outlives exp.
type MobileAccessRecord struct {
	UserId       string   `json:"userId"`
	Organization string   `json:"organization"`
	ClientId     string   `json:"clientId"`
	Scope        string   `json:"scope"`
	Roles        []string `json:"roles"`
	Permissions  []string `json:"permissions"`
	DeviceId     string   `json:"deviceId"`
	DeviceType   string   `json:"deviceType"`
	SessionId    string   `json:"sessionId"`
	ExpiresAt    int64    `json:"expiresAt"`
}

func InitMobileAccessRedis() {
	if !conf.GetConfigBool("mobileAccessRedisEnabled") {
		return
	}
	config := conf.GetRedisConfig()
	if config == nil {
		panic("mobileAccessRedisEnabled requires redisEndpoint")
	}
	if config.IsCluster {
		panic("mobileAccessRedisEnabled currently requires a single Redis endpoint")
	}
	client, err := newRedisClient(config)
	if err != nil {
		panic(fmt.Sprintf("mobile access Redis unavailable: %v", err))
	}
	mobileAccessRedis = client
}

func mobileAccessKey(hash string) string {
	return mobileAccessPrefix + hash
}

func mobileAccessExpiry(token *Token) (time.Time, error) {
	created, err := time.Parse(time.RFC3339, token.CreatedTime)
	if err != nil {
		return time.Time{}, err
	}
	return created.Add(time.Duration(token.ExpiresIn) * time.Second), nil
}

func mobileDeviceKey(record MobileAccessRecord) string {
	parts, _ := json.Marshal([]string{record.Organization, record.ClientId, record.UserId, record.DeviceId})
	return "casdoor:mobile:device:v1:" + getTokenHash(string(parts))
}

func publishMobileAccess(token *Token, app *Application, user *User, session *MobileSession, maxPerDevice int) error {
	if mobileAccessRedis == nil {
		return nil
	}
	expiresAt, err := mobileAccessExpiry(token)
	if err != nil {
		return err
	}
	ttl := time.Until(expiresAt)
	if ttl <= 0 {
		return fmt.Errorf("mobile access token already expired")
	}
	record := MobileAccessRecord{
		UserId: user.Id, Organization: user.Owner, ClientId: app.ClientId,
		Scope: token.Scope, DeviceId: session.DeviceId, DeviceType: session.DeviceType,
		SessionId: session.Id, ExpiresAt: expiresAt.Unix(), Roles: []string{}, Permissions: []string{},
	}
	for _, role := range user.Roles {
		if role != nil {
			record.Roles = append(record.Roles, role.Name)
		}
	}
	for _, permission := range user.Permissions {
		if permission != nil {
			record.Permissions = append(record.Permissions, permission.Name)
		}
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	hash := getTokenHash(token.AccessToken)
	if maxPerDevice == 0 {
		return mobileAccessRedis.Set(context.Background(), mobileAccessKey(hash), data, ttl).Err()
	}
	const script = `
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', ARGV[3])
redis.call('ZADD', KEYS[2], ARGV[4], ARGV[5])
local old = {}
local limit = tonumber(ARGV[6])
if limit > 0 then
  local excess = redis.call('ZCARD', KEYS[2]) - limit
  if excess > 0 then
    local candidates = redis.call('ZRANGE', KEYS[2], 0, excess)
    for _, h in ipairs(candidates) do
      if h ~= ARGV[5] and excess > 0 then
        redis.call('DEL', ARGV[7] .. h)
        redis.call('ZREM', KEYS[2], h)
        table.insert(old, h)
        excess = excess - 1
      end
    end
  end
end
local remaining = redis.call('TTL', KEYS[2])
local ttl = tonumber(ARGV[8])
if remaining < ttl then redis.call('EXPIRE', KEYS[2], ttl) end
return old`
	oldHashes, err := mobileAccessRedis.Eval(context.Background(), script,
		[]string{mobileAccessKey(hash), mobileDeviceKey(record)}, string(data), ttl.Milliseconds(),
		time.Now().Unix(), expiresAt.Unix(), hash, maxPerDevice, mobileAccessPrefix, int64(ttl.Seconds())+1).StringSlice()
	if err != nil {
		return err
	}
	for _, oldHash := range oldHashes {
		if oldHash == hash {
			continue
		}
		old := &Token{}
		ok, lookupErr := ormer.Engine.Cols("owner", "name", "access_token_hash", "refresh_token_hash", "grant_type").Where("access_token_hash = ?", oldHash).Get(old)
		if lookupErr != nil {
			return lookupErr
		}
		if !ok {
			continue
		}
		if _, err = ExpireToken(old); err != nil {
			return err
		}
		if _, err = ormer.Engine.Where("token_name = ?", old.Name).Cols("state").Update(&MobileSession{State: "revoked"}); err != nil {
			return err
		}
	}
	return nil
}

func revokeMobileAccess(token *Token) error {
	if mobileAccessRedis == nil || token == nil || !strings.HasPrefix(token.GrantType, mobileGrantPrefix) || token.AccessTokenHash == "" {
		return nil
	}
	ctx := context.Background()
	key := mobileAccessKey(token.AccessTokenHash)
	data, err := mobileAccessRedis.Get(ctx, key).Bytes()
	if err != nil && err != redis.Nil {
		return err
	}
	if err == nil {
		var record MobileAccessRecord
		if json.Unmarshal(data, &record) == nil {
			if err = mobileAccessRedis.ZRem(ctx, mobileDeviceKey(record), token.AccessTokenHash).Err(); err != nil {
				return err
			}
		}
	}
	return mobileAccessRedis.Del(ctx, key).Err()
}

func revokeMobileTokensWhere(condition string, args ...interface{}) error {
	if mobileAccessRedis == nil {
		return nil
	}
	rows, err := ormer.Engine.Cols("access_token_hash", "grant_type").Where(condition, args...).And("grant_type LIKE ?", mobileGrantPrefix+"%").Rows(&Token{})
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		token := &Token{}
		if err = rows.Scan(token); err != nil {
			return err
		}
		if err := revokeMobileAccess(token); err != nil {
			return err
		}
	}
	return nil
}

func revokeMobileTokensBySessionIds(owner, username, application string, sessionIds []string) error {
	if mobileAccessRedis == nil {
		return nil
	}
	query := ormer.Engine.In("session_id", sessionIds).
		Where(fmt.Sprintf("organization = ? AND %s = ? AND expires_in > 0", quoteColumn("user")), owner, username).
		And("grant_type LIKE ?", mobileGrantPrefix+"%")
	if application != "" {
		query = query.And("application = ?", application)
	}
	rows, err := query.Cols("access_token_hash", "grant_type").Rows(&Token{})
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		token := &Token{}
		if err = rows.Scan(token); err != nil {
			return err
		}
		if err := revokeMobileAccess(token); err != nil {
			return err
		}
	}
	return nil
}

func mobileRedisRateLimit(clientId, path, subject string, now int64, limit int, window int64) error {
	if mobileAccessRedis == nil {
		return mobileRateLimitWindow(clientId, path, subject, now, limit, window)
	}
	key, _ := json.Marshal([]interface{}{clientId, path, subject, now / window})
	redisKey := "casdoor:mobile:limit:v1:" + getTokenHash(string(key))
	const script = `local n = redis.call('INCR', KEYS[1]); if n == 1 then redis.call('EXPIRE', KEYS[1], ARGV[1]) end; return n`
	count, err := mobileAccessRedis.Eval(context.Background(), script, []string{redisKey}, 2*window).Int64()
	if err != nil {
		return err
	}
	if count > int64(limit) {
		return mobileError(429, "TOO_MANY_ATTEMPTS")
	}
	return nil
}
