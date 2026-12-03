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

// checkMobileSigninCode validates and consumes the exact same record. Separating
// validation from "disable latest code" would allow concurrent replay, or consume
// a newly sent code that was never checked by this request.
func checkMobileSigninCode(user *User, phone, code, lang string) error {
	if err := checkSigninErrorTimes(user, lang); err != nil {
		return err
	}
	record, err := getVerificationRecord(user.Owner, user, phone)
	if err != nil {
		return err
	}
	result, err := checkVerificationRecord(record, code, lang)
	if err != nil {
		return err
	}
	if result.Code != VerificationSuccess {
		if result.Code == wrongCodeError {
			return recordSigninErrorInfo(user, lang)
		}
		return mobileError(401, "INVALID_VERIFICATION_CODE")
	}
	if err = consumeMobileVerification(record); err != nil {
		return err
	}
	return ResetUserSigninErrorTimes(user)
}

func consumeMobileVerification(record *VerificationRecord) error {
	n, err := ormer.Engine.Where("owner = ? AND name = ? AND is_used = ?", record.Owner, record.Name, false).Cols("is_used").Update(&VerificationRecord{IsUsed: true})
	if err != nil {
		return err
	}
	if n != 1 {
		return mobileError(401, "INVALID_VERIFICATION_CODE")
	}
	return nil
}
