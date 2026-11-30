package controllers

import (
	"encoding/json"
	"strings"

	"github.com/casdoor/casdoor/object"
)

// Application credentials can publish their own catalog, but cannot grant access.
func canAccessBusinessApi(id string, user *object.User, app *object.Application, owner, application string, grants bool) bool {
	if id == "" || owner == "" {
		return false
	}
	if strings.HasPrefix(id, "app/") {
		return !grants && app != nil && !app.IsDynamicClient() && id == "app/"+app.Name && app.Organization == owner && application == app.Name
	}
	if object.IsAppUser(id) || user == nil || user.GetId() != id || user.IsForbidden || user.IsDeleted {
		return false
	}
	return user.IsGlobalAdmin() || (user.Owner == owner && user.IsAdmin)
}

func (c *ApiController) requireBusinessApiAccess(owner, application string, grants bool) bool {
	id := c.GetSessionUsername()
	var user *object.User
	var app *object.Application
	if strings.HasPrefix(id, "app/") {
		var err error
		app, err = object.GetBusinessApiCredentialApplication(id)
		if err != nil {
			c.ResponseError("Could not resolve application credentials")
			return false
		}
	} else if id != "" {
		user = c.GetCurrentUser()
	}
	if !canAccessBusinessApi(id, user, app, owner, application, grants) {
		c.Ctx.Output.SetStatus(403)
		c.ResponseError("Unauthorized business API operation")
		return false
	}
	return true
}

func (c *ApiController) businessApiError(err error) {
	status := 400
	if strings.Contains(err.Error(), "revision conflict") || strings.Contains(err.Error(), "version must increase") {
		status = 409
	}
	c.Ctx.Output.SetStatus(status)
	c.ResponseError(err.Error())
}

func (c *ApiController) readBusinessApiBody(target interface{}) bool {
	if len(c.Ctx.Input.RequestBody) == 0 || len(c.Ctx.Input.RequestBody) > 5*1024*1024 {
		c.Ctx.Output.SetStatus(400)
		c.ResponseError("A JSON request body of at most 5 MiB is required")
		return false
	}
	if err := json.Unmarshal(c.Ctx.Input.RequestBody, target); err != nil {
		c.businessApiError(err)
		return false
	}
	return true
}

func (c *ApiController) GetBusinessApiCatalogs() {
	owner, application := c.Ctx.Input.Query("owner"), c.Ctx.Input.Query("application")
	if !c.requireBusinessApiAccess(owner, application, false) {
		return
	}
	catalogs, err := object.GetBusinessApiCatalogs(owner, application)
	if err != nil {
		c.businessApiError(err)
		return
	}
	c.ResponseOk(catalogs)
}

func (c *ApiController) GetBusinessApiCatalog() {
	owner, application, environment := c.Ctx.Input.Query("owner"), c.Ctx.Input.Query("application"), c.Ctx.Input.Query("environment")
	if !c.requireBusinessApiAccess(owner, application, false) {
		return
	}
	catalog, err := object.GetBusinessApiCatalog(owner, application, environment)
	if err != nil {
		c.businessApiError(err)
		return
	}
	c.ResponseOk(catalog)
}

func (c *ApiController) SyncBusinessApiCatalog() {
	var request object.BusinessApiSyncRequest
	if !c.readBusinessApiBody(&request) || !c.requireBusinessApiAccess(request.Owner, request.Application, false) {
		return
	}
	result, err := object.SyncBusinessApiCatalog(&request)
	if err != nil {
		c.businessApiError(err)
		return
	}
	c.ResponseOk(result)
}

type businessApiManagementRequest struct {
	Owner        string                    `json:"owner"`
	Application  string                    `json:"application"`
	Environment  string                    `json:"environment"`
	Role         string                    `json:"role"`
	BaseRevision int64                     `json:"baseRevision"`
	Apis         []string                  `json:"apis"`
	Grants       []object.BusinessApiGrant `json:"grants"`
}

func (c *ApiController) ApproveBusinessApis() {
	var request businessApiManagementRequest
	if !c.readBusinessApiBody(&request) || !c.requireBusinessApiAccess(request.Owner, request.Application, true) {
		return
	}
	catalog, err := object.ApproveBusinessApis(request.Owner, request.Application, request.Environment, request.BaseRevision, request.Apis)
	if err != nil {
		c.businessApiError(err)
		return
	}
	c.ResponseOk(catalog)
}

func (c *ApiController) GetRoleApiPermissions() {
	owner, application, environment := c.Ctx.Input.Query("owner"), c.Ctx.Input.Query("application"), c.Ctx.Input.Query("environment")
	if !c.requireBusinessApiAccess(owner, application, true) {
		return
	}
	result, err := object.GetBusinessApiRolePermissions(owner, application, environment, c.Ctx.Input.Query("role"), c.Ctx.Input.Query("user"))
	if err != nil {
		c.businessApiError(err)
		return
	}
	c.ResponseOk(result)
}

func (c *ApiController) UpdateRoleApiPermissions() {
	var request businessApiManagementRequest
	if !c.readBusinessApiBody(&request) || !c.requireBusinessApiAccess(request.Owner, request.Application, true) {
		return
	}
	result, err := object.SaveBusinessApiRolePermissions(request.Owner, request.Application, request.Environment, request.Role, request.BaseRevision, request.Grants)
	if err != nil {
		c.businessApiError(err)
		return
	}
	c.ResponseOk(result)
}

// Called before the existing generic single/batch enforcer branches.
func (c *ApiController) enforceBusinessApis(enforcerId string, requests [][]interface{}, batch bool) bool {
	catalog, err := object.GetBusinessApiCatalogByEnforcer(enforcerId)
	if err != nil {
		c.businessApiError(err)
		return true
	}
	if catalog == nil {
		return false
	}
	if !c.requireBusinessApiAccess(catalog.Owner, catalog.Application, false) {
		return true
	}
	results := make([]bool, 0, len(requests))
	for _, request := range requests {
		allowed, _, err := object.EnforceManagedBusinessApi(enforcerId, request)
		if err != nil {
			c.businessApiError(err)
			return true
		}
		results = append(results, allowed)
	}
	if batch {
		c.ResponseOk([][]bool{results}, []string{catalog.Enforcer})
	} else {
		c.ResponseOk(results, []string{catalog.Enforcer})
	}
	return true
}

func (c *ApiController) requireBusinessApiEnforcerTarget(id string) bool {
	app, err := object.GetBusinessApiCredentialApplication(c.GetSessionUsername())
	if err != nil {
		c.businessApiError(err)
		return false
	}
	if app == nil || !app.BusinessApiSyncOnly {
		return true
	}
	catalog, err := object.GetBusinessApiCatalogByEnforcer(id)
	if err != nil {
		c.businessApiError(err)
		return false
	}
	if catalog == nil || catalog.Owner != app.Organization || catalog.Application != app.Name {
		c.Ctx.Output.SetStatus(403)
		c.ResponseError("Sync-only credentials can enforce only their own managed business API enforcer")
		return false
	}
	return true
}
