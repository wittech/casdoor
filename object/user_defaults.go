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

	"github.com/casdoor/casdoor/util"
	"github.com/xorm-io/xorm"
)

// userInsert exposes the two initial values only during INSERT. User keeps its
// read-only mappings so that profile updates cannot overwrite PrivChat state.
type userInsert struct {
	*User           `xorm:"extends"`
	InitialUserType int16  `xorm:"'user_type'"`
	InitialQrKey    string `xorm:"'qr_key'"`
}

func insertUsersWithDefaults(engine *xorm.Engine, users []*User) (int64, error) {
	rows := make([]*userInsert, len(users))
	for i, user := range users {
		if user.QrKey == "" {
			user.QrKey = strings.ReplaceAll(util.GenerateUUID(), "-", "")
		}
		rows[i] = &userInsert{User: user, InitialUserType: user.UserType, InitialQrKey: user.QrKey}
	}

	session := engine.Table(engine.TableName(new(User)))
	if len(rows) == 1 {
		return session.Insert(rows[0])
	}
	return session.Insert(rows)
}
