package authz

import "strings"

// Sync-only credentials retain OIDC token operations, but no administrative APIs.
func isBusinessApiSyncPathAllowed(method, path string) bool {
	if path == "/api/login/oauth" || strings.HasPrefix(path, "/api/login/oauth/") {
		return method == "GET" || method == "POST"
	}
	if method == "GET" {
		return path == "/api/get-business-api-catalog" || path == "/api/get-business-api-catalogs"
	}
	if method == "POST" {
		return path == "/api/sync-business-api-catalog" || path == "/api/enforce" || path == "/api/batch-enforce" || path == "/api/logout" || path == "/api/sso-logout"
	}
	return false
}
