// Copyright 2026 The Casdoor Authors. All Rights Reserved.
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
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/xorm-io/xorm"
	"github.com/xorm-io/xorm/names"
)

func TestUserCreationDefaultsArePersisted(t *testing.T) {
	for _, prefix := range []string{"", "im_"} {
		t.Run("table-prefix-"+prefix, func(t *testing.T) {
			engine, err := xorm.NewEngine("sqlite", ":memory:")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = engine.Close() })
			engine.SetMaxOpenConns(1)
			engine.SetTableMapper(names.NewPrefixMapper(names.SnakeMapper{}, prefix))
			if err := engine.Sync2(new(User)); err != nil {
				t.Fatal(err)
			}

			admin := &User{Owner: "built-in", Name: "admin"}
			if _, err := insertUsersWithDefaults(engine, []*User{admin}); err != nil {
				t.Fatal(err)
			}
			batch := []*User{{Owner: "org", Name: "alice"}, {Owner: "org", Name: "bob"}}
			if _, err := insertUsersWithDefaults(engine, batch); err != nil {
				t.Fatal(err)
			}

			seen := map[string]bool{}
			for _, user := range append([]*User{admin}, batch...) {
				stored := &User{}
				found, err := engine.Where("owner = ? and name = ? and user_type = ?", user.Owner, user.Name, 0).Get(stored)
				if err != nil || !found {
					t.Fatalf("load %s/%s: found=%v, error=%v", user.Owner, user.Name, found, err)
				}
				if stored.UserType != 0 {
					t.Errorf("%s userType = %d, want 0", user.Name, stored.UserType)
				}
				id, err := uuid.Parse(stored.QrKey)
				if len(stored.QrKey) != 32 || strings.Contains(stored.QrKey, "-") || err != nil || id.Version() != 4 {
					t.Fatalf("%s qrKey = %q, want a 32-character UUID v4", user.Name, stored.QrKey)
				}
				if seen[stored.QrKey] {
					t.Fatalf("duplicate qrKey: %s", stored.QrKey)
				}
				seen[stored.QrKey] = true
				if user.QrKey != stored.QrKey {
					t.Errorf("%s in-memory qrKey differs from persisted qrKey", user.Name)
				}
			}

			const qrKey = "6ba7b8109dad41d180b400c04fd430c8"
			explicit := &User{Owner: "org", Name: "custom", UserType: 2, QrKey: qrKey}
			if _, err := insertUsersWithDefaults(engine, []*User{explicit}); err != nil {
				t.Fatal(err)
			}
			explicit.DisplayName = "Updated"
			explicit.UserType = 0
			explicit.QrKey = ""
			if _, err := engine.Where("owner = ? and name = ?", "org", "custom").AllCols().Update(explicit); err != nil {
				t.Fatal(err)
			}
			stored := &User{}
			if _, err := engine.Where("owner = ? and name = ?", "org", "custom").Get(stored); err != nil {
				t.Fatal(err)
			}
			if stored.DisplayName != "Updated" || stored.UserType != 2 || stored.QrKey != qrKey {
				t.Fatalf("profile update changed protected fields: name=%q, userType=%d, qrKey=%q", stored.DisplayName, stored.UserType, stored.QrKey)
			}
		})
	}
}
