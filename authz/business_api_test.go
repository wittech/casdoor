package authz

import "testing"

func TestBusinessApiSyncCredentialRoutes(t *testing.T) {
	for _, path := range []string{"/api/login/oauth", "/api/login/oauth/access_token", "/api/login/oauth/refresh_token", "/api/login/oauth/introspect", "/api/login/oauth/revoke", "/api/enforce", "/api/batch-enforce", "/api/sync-business-api-catalog"} {
		if !isBusinessApiSyncPathAllowed("POST", path) {
			t.Errorf("required authentication/sync endpoint rejected: %s", path)
		}
	}
	for _, path := range []string{"/api/add-policy", "/api/update-policy", "/api/remove-policy", "/api/add-adapter", "/api/update-role", "/api/add-permission", "/api/update-application", "/api/update-role-api-permissions", "/api/approve-business-apis"} {
		if isBusinessApiSyncPathAllowed("POST", path) {
			t.Errorf("management endpoint accepted: %s", path)
		}
	}
}
