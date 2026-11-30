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
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"github.com/casdoor/casdoor/conf"
)

const (
	Community  = "Community"
	Commercial = "Commercial"
	Enterprise = "Enterprise"
)

const PricingUrl = "https://www.casdoor.com/pricing/self-hosted"

// Feature names retained for the existing edition capability API.
const (
	FeatureExclusiveSignin  = "Exclusive sign-in"
	FeatureInactiveTimeout  = "Inactivity timeout"
	FeatureMobileOneClick   = "Mobile one-click login"
	FeatureIdJag            = "ID-JAG"
	FeatureMcpGateway       = "MCP gateway"
	FeatureKeycloakSyncer   = "Keycloak syncer"
	FeatureMultipleSyncers  = "More than one syncer"
	FeatureSecurityPolicy   = "Security policy"
	FeatureKeyRotation      = "Signing key rotation"
	FeaturePushMfa          = "Push notification MFA"
	FeaturePaidIntegrations = "Paid integrations"
	FeatureTracing          = "OpenTelemetry tracing"
	FeatureAbac             = "Attribute-based access control (ABAC)"
	FeatureGuomi            = "Chinese SM cryptographic algorithms"
	FeatureSiemFormats      = "CEF and LEEF audit log formats"
	FeatureAdminSeparation  = "Three-admin separation"
	FeatureTamperProofLogs  = "Tamper-proof audit records"
	FeatureFieldEncryption  = "Encrypted personal fields"
	FeatureSod              = "Separation of duties"
	FeatureConsentLog       = "Consent log"
	FeatureGovernance       = "Account governance"
	FeatureComplianceReport = "MLPS compliance checklist"
	FeatureSecurityOverview = "Security dashboard and reports"
	FeatureOtpTokenImport   = "Hardware OTP token import"
	FeaturePluginIdp        = "Identity provider plugins"
	FeaturePluginIdv        = "ID verification plugins"
	FeatureFormFill         = "Form autofill"
	FeatureHsm              = "Hardware security module"
	FeatureCertLogin        = "Certificate and UKey login"
	FeaturePam              = "Privileged account management"
	FeatureAccessReview     = "Access reviews"
	FeatureDelegatedAdmin   = "Delegated administration"
	FeatureMcpApproval      = "MCP tool call approval"
	FeatureMcpManagement    = "MCP management tools"
	FeatureMcpRollback      = "Rollback of agent changes"
	FeatureScimProvisioning = "SCIM provisioning"
	FeatureDbProvisioning   = "Provisioning to legacy databases"
	FeatureTrustedOrg       = "Trusted organizations"
	FeatureAdaptiveRisk     = "Adaptive risk policy"
	FeatureCloudSignin      = "Casdoor Cloud console sign-in"
)

const (
	KindOnPremise = "OnPremise"
	KindSaaS      = "SaaS"
)

// LicenseInfo preserves the console API shape while reporting the fixed local edition.
// No activation, expiry, machine identity or vendor upgrade state is collected.
type LicenseInfo struct {
	Edition  string   `json:"edition"`
	Features []string `json:"features,omitempty"`
	Kind     string   `json:"kind,omitempty"`
}

var ranks = map[string]int{Community: 0, Commercial: 1, Enterprise: 2}

// Only the optional remote Marketplace uses this credential. It never controls local capabilities.
var marketplaceLicense atomic.Pointer[string]

func init() {
	conf.SetEditionGetter(Get)
	conf.SetHideUpgradesGetter(HidesUpgrades)
	conf.SetUpgradeUrlGetter(UpgradeUrl)
}

// Get reports the edition compiled into this deployment, independently of license configuration.
func Get() string {
	return Enterprise
}

func Has(edition string) bool {
	rank, ok := ranks[edition]
	return ok && ranks[Get()] >= rank
}

func Allows(edition string, feature string) bool {
	return Has(edition)
}

func Require(edition string, feature string) error {
	if Allows(edition, feature) {
		return nil
	}
	return fmt.Errorf("unknown edition: %s", edition)
}

func GetFeatures() []string {
	return nil
}

func GetLicenseInfo() *LicenseInfo {
	return &LicenseInfo{Edition: Get(), Kind: KindOnPremise}
}

func HidesUpgrades() bool {
	return true
}

func UpgradeUrl() string {
	return ""
}

// SetMarketplaceLicense retains the optional database credential for remote Marketplace downloads.
// It performs no license validation and starts no background jobs.
func SetMarketplaceLicense(text string) {
	marketplaceLicense.Store(&text)
}

// GetLicenseText forwards an optional credential to the remote Marketplace, whose access policy
// is independent of this deployment. Local enterprise features do not need this credential.
func GetLicenseText() string {
	value := strings.TrimSpace(conf.GetConfigString("license"))
	if value == "" {
		if stored := marketplaceLicense.Load(); stored != nil {
			return strings.TrimSpace(*stored)
		}
		return ""
	}
	if info, err := os.Stat(value); err == nil && !info.IsDir() {
		if data, err := os.ReadFile(value); err == nil {
			return strings.TrimSpace(string(data))
		}
	}
	return value
}

// GetLicenseIdentity deliberately supplies no hosted identity for a self-hosted deployment.
// A vendor-signed cloud login ticket must never become a local login just because features are enabled.
func GetLicenseIdentity() (string, string) {
	return "", KindOnPremise
}

// VerifySigned only authenticates cloud sign-in tickets; it does not validate a deployment license.
func VerifySigned(text string) ([]byte, error) {
	parts := strings.Split(strings.TrimSpace(text), ".")
	if len(parts) != 2 {
		return nil, fmt.Errorf("the signed text is malformed")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("the signed text is malformed")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !ed25519.Verify(cloudSigninPublicKey(), []byte(parts[0]), signature) {
		return nil, fmt.Errorf("the signature is invalid")
	}
	return payload, nil
}

func cloudSigninPublicKey() ed25519.PublicKey {
	key, _ := base64.StdEncoding.DecodeString("yu3Y2GTk/CNjdXfooXzLVUDCo19jTV3VXVDFLdHu+Bg=")
	return ed25519.PublicKey(key)
}
