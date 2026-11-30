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

package edition

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/casdoor/casdoor/conf"
)

func TestEnterpriseCapabilitiesIgnoreLicenseConfiguration(t *testing.T) {
	licenseFile := filepath.Join(t.TempDir(), "expired-license")
	if err := os.WriteFile(licenseFile, []byte(`{"edition":"Community","expireTime":"2000-01-01T00:00:00Z"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "invalid-license", licenseFile, licenseFile + ".missing"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("license", value)
			if got := Get(); got != Enterprise {
				t.Fatalf("edition = %q, want %q", got, Enterprise)
			}
			if got := conf.GetWebConfig().Edition; got != Enterprise {
				t.Fatalf("web edition = %q, want %q", got, Enterprise)
			}
			for _, required := range []string{Community, Commercial, Enterprise} {
				for _, feature := range []string{FeatureSecurityPolicy, FeatureGuomi, FeatureHsm, FeatureCertLogin, FeatureAdminSeparation, FeatureTamperProofLogs, FeatureFieldEncryption, FeatureComplianceReport} {
					if !Has(required) || !Allows(required, feature) {
						t.Errorf("%s feature %q is unavailable", required, feature)
					}
					if err := Require(required, feature); err != nil {
						t.Errorf("%s feature %q: %v", required, feature, err)
					}
				}
			}
		})
	}
}

func TestEditionResponseContainsNoActivationOrReportingState(t *testing.T) {
	data, err := json.Marshal(GetLicenseInfo())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), `{"edition":"Enterprise","kind":"OnPremise"}`; got != want {
		t.Fatalf("edition response = %s, want %s", got, want)
	}
	if !HidesUpgrades() || UpgradeUrl() != "" {
		t.Fatal("self-hosted deployment must not offer a cloud plan upgrade")
	}
	if id, kind := GetLicenseIdentity(); id != "" || kind != KindOnPremise {
		t.Fatal("enterprise capabilities must not grant a hosted cloud sign-in identity")
	}
}
