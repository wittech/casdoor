package object

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/casdoor/casdoor/util"
	xormadapter "github.com/casdoor/xorm-adapter/v3"
	"github.com/xorm-io/xorm"
)

// Business API authorization deliberately does not use the built-in API model.
const BusinessApiModel = `[request_definition]
r = sub, obj, act
[policy_definition]
p = sub, obj, act, eft
[role_definition]
g = _, _
[policy_effect]
e = some(where (p.eft == allow)) && !some(where (p.eft == deny))
[matchers]
m = g(r.sub, p.sub) && r.obj == p.obj && r.act == p.act`

type BusinessApi struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Description string `json:"description"`
	Module      string `json:"module"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	Public      bool   `json:"public"`
	State       string `json:"state"`
}

// A single versioned row is the complete catalog snapshot, not an authorization.
type BusinessApiCatalog struct {
	Owner       string         `xorm:"varchar(100) notnull pk" json:"owner"`
	Application string         `xorm:"varchar(100) notnull pk" json:"application"`
	Environment string         `xorm:"varchar(100) notnull pk" json:"environment"`
	Enforcer    string         `xorm:"varchar(220) unique" json:"enforcer"`
	RuleTable   string         `xorm:"varchar(100)" json:"ruleTable"`
	Version     int64          `json:"version"`
	Revision    int64          `json:"revision"`
	Digest      string         `xorm:"varchar(64)" json:"digest"`
	UpdatedTime string         `xorm:"varchar(100)" json:"updatedTime"`
	Apis        []*BusinessApi `xorm:"mediumtext" json:"apis"`
}

type BusinessApiSyncRequest struct {
	Owner        string         `json:"owner"`
	Application  string         `json:"application"`
	Environment  string         `json:"environment"`
	Version      int64          `json:"version"`
	BaseRevision int64          `json:"baseRevision"`
	Complete     bool           `json:"complete"`
	AllowEmpty   bool           `json:"allowEmpty"`
	Apis         []*BusinessApi `json:"apis"`
}

type BusinessApiSyncResult struct {
	Catalog   *BusinessApiCatalog `json:"catalog"`
	Added     int                 `json:"added"`
	Updated   int                 `json:"updated"`
	Retired   int                 `json:"retired"`
	Review    int                 `json:"review"`
	Unchanged int                 `json:"unchanged"`
}

type BusinessApiGrant struct {
	Api    string `json:"api"`
	Effect string `json:"effect"`
}

type BusinessApiPermissionRow struct {
	*BusinessApi
	Direct    string   `json:"direct"`
	Effective string   `json:"effective"`
	Sources   []string `json:"sources"`
}

type BusinessApiRolePermissions struct {
	Catalog *BusinessApiCatalog         `json:"catalog"`
	Rows    []*BusinessApiPermissionRow `json:"rows"`
}

var businessApiIdentifier = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,100}$`)

func validateBusinessApiScope(owner, application, environment string) error {
	for _, value := range []string{owner, application, environment} {
		if !businessApiIdentifier.MatchString(value) {
			return errors.New("organization, application and environment must be non-empty identifiers of at most 100 characters")
		}
	}
	return nil
}

func businessApiScopeNames(owner, application, environment string) (string, string) {
	hash := sha256.Sum256([]byte(owner + "\x00" + application + "\x00" + environment))
	suffix := hex.EncodeToString(hash[:])[:24]
	return "business-api-" + suffix, "casbin_business_api_" + suffix
}

func GetBusinessApiCatalog(owner, application, environment string) (*BusinessApiCatalog, error) {
	if err := validateBusinessApiScope(owner, application, environment); err != nil {
		return nil, err
	}
	catalog := &BusinessApiCatalog{Owner: owner, Application: application, Environment: environment}
	found, err := ormer.Engine.Get(catalog)
	if err != nil || !found {
		return nil, err
	}
	return catalog, nil
}

func GetBusinessApiCatalogs(owner, application string) ([]*BusinessApiCatalog, error) {
	if !businessApiIdentifier.MatchString(owner) {
		return nil, errors.New("organization is required")
	}
	catalogs := []*BusinessApiCatalog{}
	query := ormer.Engine.Where("owner = ?", owner)
	if application != "" {
		query = query.And("application = ?", application)
	}
	err := query.Asc("application", "environment").Find(&catalogs)
	return catalogs, err
}

func GetBusinessApiCatalogByEnforcer(id string) (*BusinessApiCatalog, error) {
	catalog := &BusinessApiCatalog{}
	found, err := ormer.Engine.Where("enforcer = ?", id).Get(catalog)
	if err != nil || !found {
		return nil, err
	}
	return catalog, nil
}

func businessApiRoleSubject(id string) string {
	if len("role:"+id) <= 100 {
		return "role:" + id
	}
	hash := sha256.Sum256([]byte(id))
	return "role:sha256:" + hex.EncodeToString(hash[:])
}

func GetBusinessApiCredentialApplication(id string) (*Application, error) {
	if !strings.HasPrefix(id, "app/") {
		return nil, nil
	}
	app := &Application{Owner: "admin", Name: strings.TrimPrefix(id, "app/")}
	found, err := ormer.Engine.Get(app)
	if err != nil || !found || app.IsDynamicClient() {
		return nil, err
	}
	return app, nil
}

func validateBusinessApiBinding(catalog *BusinessApiCatalog) error {
	name, table := businessApiScopeNames(catalog.Owner, catalog.Application, catalog.Environment)
	if catalog.RuleTable != table || catalog.Enforcer != catalog.Owner+"/"+name {
		return errors.New("invalid managed enforcer binding")
	}
	e, err := GetEnforcer(catalog.Enforcer)
	if err != nil {
		return err
	}
	if e == nil || e.Model != catalog.Owner+"/"+name || e.Adapter != catalog.Owner+"/"+name {
		return errors.New("managed business API enforcer was changed or removed")
	}
	m, err := GetModel(e.Model)
	if err != nil {
		return err
	}
	if m == nil || m.ModelText != BusinessApiModel {
		return errors.New("managed business API model was changed or removed")
	}
	a, err := GetAdapter(e.Adapter)
	if err != nil {
		return err
	}
	if a == nil || !a.UseSameDb || a.Table != table {
		return errors.New("managed business API adapter was changed or removed")
	}
	return nil
}

func normalizeBusinessApis(entries []*BusinessApi) ([]*BusinessApi, string, error) {
	if len(entries) > 10000 {
		return nil, "", errors.New("a catalog supports at most 10000 APIs")
	}
	result := make([]*BusinessApi, 0, len(entries))
	names, paths := map[string]bool{}, map[string]bool{}
	for _, entry := range entries {
		if entry == nil {
			return nil, "", errors.New("API cannot be null")
		}
		api := *entry
		api.Method = strings.ToLower(api.Method)
		if !businessApiIdentifier.MatchString(api.Name) || len(api.Path) > 1000 || !strings.HasPrefix(api.Path, "/") || strings.ContainsAny(api.Path, "?#\r\n") || len(api.DisplayName) > 500 || len(api.Description) > 20000 || len(api.Module) > 500 {
			return nil, "", fmt.Errorf("invalid API metadata: %s", api.Name)
		}
		if !util.InSlice([]string{"get", "post", "put", "patch", "delete", "head", "options"}, api.Method) {
			return nil, "", fmt.Errorf("unsupported HTTP method: %s", api.Method)
		}
		pathKey := api.Method + " " + api.Path
		if names[api.Name] || paths[pathKey] {
			return nil, "", fmt.Errorf("duplicate API name or route: %s", api.Name)
		}
		names[api.Name], paths[pathKey] = true, true
		api.State = "" // Lifecycle state is owned by Casdoor, never by the sync client.
		result = append(result, &api)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, "", err
	}
	digest := sha256.Sum256(encoded)
	return result, hex.EncodeToString(digest[:]), nil
}

func planBusinessApiSync(current *BusinessApiCatalog, request *BusinessApiSyncRequest) (*BusinessApiSyncResult, error) {
	if request == nil {
		return nil, errors.New("snapshot is required")
	}
	if err := validateBusinessApiScope(request.Owner, request.Application, request.Environment); err != nil {
		return nil, err
	}
	if !request.Complete || request.Version < 1 || (len(request.Apis) == 0 && !request.AllowEmpty) {
		return nil, errors.New("a complete snapshot, positive version and explicit approval of an empty snapshot are required")
	}
	entries, digest, err := normalizeBusinessApis(request.Apis)
	if err != nil {
		return nil, err
	}
	result := &BusinessApiSyncResult{}
	if current != nil {
		if request.BaseRevision != current.Revision {
			return nil, errors.New("catalog revision conflict; reload and retry")
		}
		if request.Version < current.Version || (request.Version == current.Version && digest != current.Digest) {
			return nil, errors.New("snapshot version must increase when APIs change")
		}
		if request.Version == current.Version && digest == current.Digest {
			result.Catalog = current
			result.Unchanged = len(entries)
			return result, nil
		}
	} else if request.BaseRevision != 0 {
		return nil, errors.New("catalog revision conflict")
	}
	name, table := businessApiScopeNames(request.Owner, request.Application, request.Environment)
	next := &BusinessApiCatalog{Owner: request.Owner, Application: request.Application, Environment: request.Environment, Enforcer: request.Owner + "/" + name, RuleTable: table, Version: request.Version, Revision: 1, Digest: digest, UpdatedTime: util.GetCurrentTime()}
	previous := map[string]*BusinessApi{}
	if current != nil {
		next.Revision = current.Revision + 1
		for _, api := range current.Apis {
			previous[api.Name] = api
		}
	}
	for _, api := range entries {
		old := previous[api.Name]
		if old == nil {
			api.State = "active"
			result.Added++
		} else {
			api.State = old.State
			if old.State == "inactive" || old.Method != api.Method || (old.Public && !api.Public) {
				api.State = "review"
				result.Review++
			}
			copyOld := *old
			copyOld.State = ""
			copyNew := *api
			copyNew.State = ""
			if copyOld == copyNew && old.State == api.State {
				result.Unchanged++
			} else {
				result.Updated++
			}
		}
		next.Apis = append(next.Apis, api)
		delete(previous, api.Name)
	}
	for _, old := range previous {
		api := *old
		if api.State != "inactive" {
			result.Retired++
		}
		api.State = "inactive"
		next.Apis = append(next.Apis, &api)
	}
	sort.Slice(next.Apis, func(i, j int) bool { return next.Apis[i].Name < next.Apis[j].Name })
	result.Catalog = next
	return result, nil
}

func ensureBusinessApiInfrastructure(catalog *BusinessApiCatalog) error {
	name, table := businessApiScopeNames(catalog.Owner, catalog.Application, catalog.Environment)
	if catalog.RuleTable != table || catalog.Enforcer != catalog.Owner+"/"+name {
		return errors.New("invalid managed enforcer binding")
	}
	app := &Application{Owner: "admin", Name: catalog.Application}
	found, err := ormer.Engine.Get(app)
	if err != nil {
		return err
	}
	if !found || app.Organization != catalog.Owner || app.IsDynamicClient() {
		return errors.New("application does not belong to the organization")
	}
	if _, err = xormadapter.NewAdapterByEngineWithTableName(ormer.Engine, table, ""); err != nil {
		return err
	}
	m, err := GetModel(catalog.Owner + "/" + name)
	if err != nil {
		return err
	}
	if m == nil {
		_, err = AddModel(&Model{Owner: catalog.Owner, Name: name, CreatedTime: util.GetCurrentTime(), DisplayName: catalog.Application + " API roles (" + catalog.Environment + ")", ModelText: BusinessApiModel})
	} else if m.ModelText != BusinessApiModel {
		return errors.New("managed business API model was changed")
	}
	if err != nil {
		return err
	}
	a, err := GetAdapter(catalog.Owner + "/" + name)
	if err != nil {
		return err
	}
	if a == nil {
		_, err = AddAdapter(&Adapter{Owner: catalog.Owner, Name: name, CreatedTime: util.GetCurrentTime(), Table: table, UseSameDb: true})
	} else if !a.UseSameDb || a.Table != table {
		return errors.New("managed business API adapter was changed")
	}
	if err != nil {
		return err
	}
	e, err := GetEnforcer(catalog.Enforcer)
	if err != nil {
		return err
	}
	if e == nil {
		_, err = AddEnforcer(&Enforcer{Owner: catalog.Owner, Name: name, CreatedTime: util.GetCurrentTime(), DisplayName: catalog.Application + " APIs (" + catalog.Environment + ")", Description: "Managed business API catalog; role membership is resolved from Casdoor at enforcement time.", Model: catalog.Owner + "/" + name, Adapter: catalog.Owner + "/" + name})
	} else if e.Model != catalog.Owner+"/"+name || e.Adapter != catalog.Owner+"/"+name {
		return errors.New("managed business API enforcer was changed")
	}
	return err
}

func businessApiCatalogQuery(session *xorm.Session, catalog *BusinessApiCatalog) *xorm.Session {
	return session.Where("owner = ? AND application = ? AND environment = ?", catalog.Owner, catalog.Application, catalog.Environment)
}

func updateBusinessApiCatalog(session *xorm.Session, catalog *BusinessApiCatalog, previousRevision int64) error {
	affected, err := businessApiCatalogQuery(session, catalog).And("revision = ?", previousRevision).AllCols().Update(catalog)
	if err != nil {
		return err
	}
	if affected != 1 {
		return errors.New("catalog revision conflict; reload and retry")
	}
	return nil
}

func SyncBusinessApiCatalog(request *BusinessApiSyncRequest) (*BusinessApiSyncResult, error) {
	if request == nil {
		return nil, errors.New("snapshot is required")
	}
	current, err := GetBusinessApiCatalog(request.Owner, request.Application, request.Environment)
	if err != nil {
		return nil, err
	}
	result, err := planBusinessApiSync(current, request)
	if err != nil || result.Catalog == current {
		return result, err
	}
	if err = ensureBusinessApiInfrastructure(result.Catalog); err != nil {
		return nil, err
	}
	if current == nil {
		_, err = ormer.Engine.Insert(result.Catalog)
	} else {
		session := ormer.Engine.NewSession()
		defer session.Close()
		err = updateBusinessApiCatalog(session, result.Catalog, current.Revision)
	}
	return result, err
}

func ApproveBusinessApis(owner, application, environment string, revision int64, names []string) (*BusinessApiCatalog, error) {
	catalog, err := GetBusinessApiCatalog(owner, application, environment)
	if err != nil {
		return nil, err
	}
	if catalog == nil || catalog.Revision != revision || len(names) == 0 {
		return nil, errors.New("catalog revision conflict or no APIs selected")
	}
	for _, name := range names {
		found := false
		for _, api := range catalog.Apis {
			if api.Name == name && api.State == "review" {
				api.State = "active"
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("API is not awaiting review: %s", name)
		}
	}
	catalog.Revision++
	catalog.UpdatedTime = util.GetCurrentTime()
	session := ormer.Engine.NewSession()
	defer session.Close()
	return catalog, updateBusinessApiCatalog(session, catalog, revision)
}

func businessApiRules(catalog *BusinessApiCatalog) ([]*xormadapter.CasbinRule, error) {
	if err := validateBusinessApiBinding(catalog); err != nil {
		return nil, err
	}
	_, table := businessApiScopeNames(catalog.Owner, catalog.Application, catalog.Environment)
	if catalog.RuleTable != table {
		return nil, errors.New("invalid policy table binding")
	}
	rules := []*xormadapter.CasbinRule{}
	err := ormer.Engine.Table(table).Find(&rules)
	return rules, err
}

func SaveBusinessApiRolePermissions(owner, application, environment, roleId string, revision int64, grants []BusinessApiGrant) (*BusinessApiCatalog, error) {
	catalog, err := GetBusinessApiCatalog(owner, application, environment)
	if err != nil {
		return nil, err
	}
	if catalog == nil || catalog.Revision != revision {
		return nil, errors.New("catalog revision conflict; reload and retry")
	}
	if err = validateBusinessApiBinding(catalog); err != nil {
		return nil, err
	}
	role, err := GetRole(roleId)
	if err != nil {
		return nil, err
	}
	if role == nil || role.Owner != owner {
		return nil, errors.New("role does not belong to the organization")
	}
	apiMap := map[string]*BusinessApi{}
	for _, api := range catalog.Apis {
		apiMap[api.Name] = api
	}
	seen := map[string]bool{}
	rules := make([]*xormadapter.CasbinRule, 0, len(grants))
	for _, grant := range grants {
		api := apiMap[grant.Api]
		if api == nil || api.State != "active" || api.Public || seen[grant.Api] || (grant.Effect != "allow" && grant.Effect != "deny") {
			return nil, fmt.Errorf("invalid API grant: %s", grant.Api)
		}
		seen[grant.Api] = true
		rules = append(rules, &xormadapter.CasbinRule{Ptype: "p", V0: businessApiRoleSubject(roleId), V1: api.Name, V2: api.Method, V3: grant.Effect})
	}
	catalog.Revision++
	catalog.UpdatedTime = util.GetCurrentTime()
	_, err = ormer.Engine.Transaction(func(session *xorm.Session) (interface{}, error) {
		if err := updateBusinessApiCatalog(session, catalog, revision); err != nil {
			return nil, err
		}
		editable := []string{}
		for _, api := range catalog.Apis {
			if api.State == "active" && !api.Public {
				editable = append(editable, api.Name)
			}
		}
		if len(editable) > 0 {
			if _, err := session.Table(catalog.RuleTable).Where("ptype = ? AND v0 = ?", "p", businessApiRoleSubject(roleId)).In("v1", editable).Delete(new(xormadapter.CasbinRule)); err != nil {
				return nil, err
			}
		}
		for _, rule := range rules {
			if _, err := session.Table(catalog.RuleTable).Insert(rule); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	return catalog, err
}

func newBusinessApiEvaluator(rules []*xormadapter.CasbinRule, subject string, roles []*Role) (*casbin.Enforcer, error) {
	m, err := model.NewModelFromString(BusinessApiModel)
	if err != nil {
		return nil, err
	}
	e, err := casbin.NewEnforcer(m)
	if err != nil {
		return nil, err
	}
	e.EnableAutoSave(false)
	for _, rule := range rules {
		if rule.Ptype != "p" || !strings.HasPrefix(rule.V0, "role:") {
			continue
		} // Casdoor is the sole source of role membership.
		if _, err = e.AddPolicy(rule.V0, rule.V1, rule.V2, rule.V3); err != nil {
			return nil, err
		}
	}
	for _, role := range roles {
		if role.IsEnabled {
			if _, err = e.AddGroupingPolicy(subject, businessApiRoleSubject(role.GetId())); err != nil {
				return nil, err
			}
		}
	}
	return e, nil
}

// EnforceManagedBusinessApi handles only catalog-owned enforcers. Unknown enforcers
// continue through the existing generic Casbin path. No supplied role list is trusted.
func EnforceManagedBusinessApi(enforcerId string, request []interface{}) (bool, bool, error) {
	catalog := &BusinessApiCatalog{}
	found, err := ormer.Engine.Where("enforcer = ?", enforcerId).Get(catalog)
	if err != nil || !found {
		return false, found, err
	}
	if len(request) != 3 {
		return false, true, errors.New("business API requests require [userId, apiId, method]")
	}
	userId, userOk := request[0].(string)
	apiId, apiOk := request[1].(string)
	methodName, methodOk := request[2].(string)
	if !userOk || !apiOk || !methodOk || !strings.HasPrefix(userId, catalog.Owner+"/") {
		return false, true, errors.New("invalid business API request subject or arguments")
	}
	var target *BusinessApi
	for _, api := range catalog.Apis {
		if api.Name == apiId {
			target = api
			break
		}
	}
	if target == nil || target.State != "active" || target.Method != methodName {
		return false, true, nil
	}
	user, err := GetUser(userId)
	if err != nil {
		return false, true, err
	}
	if user == nil || user.IsForbidden || user.IsDeleted {
		return false, true, nil
	}
	roles, err := GetRolesByUser(userId)
	if err != nil {
		return false, true, err
	}
	rules, err := businessApiRules(catalog)
	if err != nil {
		return false, true, err
	}
	e, err := newBusinessApiEvaluator(rules, userId, roles)
	if err != nil {
		return false, true, err
	}
	allowed, err := e.Enforce(userId, apiId, methodName)
	return allowed, true, err
}

func GetBusinessApiRolePermissions(owner, application, environment, roleId, userId string) (*BusinessApiRolePermissions, error) {
	catalog, err := GetBusinessApiCatalog(owner, application, environment)
	if err != nil {
		return nil, err
	}
	if catalog == nil {
		return nil, errors.New("business API catalog not found")
	}
	role, err := GetRole(roleId)
	if err != nil {
		return nil, err
	}
	if role == nil || role.Owner != owner {
		return nil, errors.New("role does not belong to the organization")
	}
	subject := "preview:" + roleId
	roles, err := GetAncestorRoles(roleId)
	if err != nil {
		return nil, err
	}
	if userId != "" {
		if !strings.HasPrefix(userId, owner+"/") {
			return nil, errors.New("user does not belong to the organization")
		}
		subject = userId
		roles, err = GetRolesByUser(userId)
		if err != nil {
			return nil, err
		}
		user, err := GetUser(userId)
		if err != nil {
			return nil, err
		}
		if user == nil || user.IsForbidden || user.IsDeleted {
			roles = nil
		}
	}
	rules, err := businessApiRules(catalog)
	if err != nil {
		return nil, err
	}
	e, err := newBusinessApiEvaluator(rules, subject, roles)
	if err != nil {
		return nil, err
	}
	activeRoles := map[string]string{}
	for _, item := range roles {
		if item.IsEnabled {
			activeRoles[businessApiRoleSubject(item.GetId())] = item.GetId()
		}
	}
	result := &BusinessApiRolePermissions{Catalog: catalog, Rows: []*BusinessApiPermissionRow{}}
	for _, api := range catalog.Apis {
		row := &BusinessApiPermissionRow{BusinessApi: api, Direct: "unset", Effective: "deny", Sources: []string{}}
		for _, rule := range rules {
			if rule.Ptype != "p" || rule.V1 != api.Name || rule.V2 != api.Method {
				continue
			}
			if rule.V0 == businessApiRoleSubject(roleId) {
				row.Direct = rule.V3
			}
			if source := activeRoles[rule.V0]; source != "" {
				row.Sources = append(row.Sources, source+":"+rule.V3)
			}
		}
		if api.State == "active" && (userId != "" || role.IsEnabled) {
			allowed, err := e.Enforce(subject, api.Name, api.Method)
			if err != nil {
				return nil, err
			}
			if allowed {
				row.Effective = "allow"
			}
			if api.Public {
				row.Effective = "public"
			}
		}
		result.Rows = append(result.Rows, row)
	}
	return result, nil
}

// Rename/remove grant subjects alongside the existing role lifecycle transaction.
func changeBusinessApiRolePolicies(session *xorm.Session, owner, oldId, newId string) error {
	exists, err := session.IsTableExist(new(BusinessApiCatalog))
	if err != nil || !exists {
		return err
	}
	oldId = businessApiRoleSubject(oldId)
	if newId != "" {
		newId = businessApiRoleSubject(newId)
	}
	catalogs := []*BusinessApiCatalog{}
	if err := session.Where("owner = ?", owner).Find(&catalogs); err != nil {
		return err
	}
	for _, catalog := range catalogs {
		_, table := businessApiScopeNames(catalog.Owner, catalog.Application, catalog.Environment)
		if catalog.RuleTable != table {
			return errors.New("invalid policy table binding")
		}
		query := session.Table(table).Where("ptype = ? AND v0 = ?", "p", oldId)
		var err error
		if newId == "" {
			_, err = query.Delete(new(xormadapter.CasbinRule))
		} else {
			_, err = query.Cols("v0").Update(&xormadapter.CasbinRule{V0: newId})
		}
		if err != nil {
			return err
		}
		if _, err = businessApiCatalogQuery(session, catalog).Incr("revision").Update(new(BusinessApiCatalog)); err != nil {
			return err
		}
	}
	return nil
}

// Managed tables have one write path so raw policy/permission edits cannot bypass CAS.
func checkBusinessApiPolicyWrite(enforcerId string) error {
	e, err := GetEnforcer(enforcerId)
	if err != nil || e == nil {
		return err
	}
	a, err := GetAdapter(e.Adapter)
	if err != nil || a == nil {
		return err
	}
	return checkBusinessApiPolicyTable(a.Table)
}

func checkBusinessApiPolicyTable(table string) error {
	exists, err := ormer.Engine.IsTableExist(new(BusinessApiCatalog))
	if err != nil || !exists {
		return err
	}
	catalog := &BusinessApiCatalog{}
	found, err := ormer.Engine.Where("LOWER(rule_table) = ?", strings.ToLower(table)).Get(catalog)
	if err != nil {
		return err
	}
	if found {
		return errors.New("managed business API policies must be changed through role API permissions")
	}
	return nil
}

func hasBusinessApiRolePolicies(owner, roleId string) (bool, error) {
	exists, err := ormer.Engine.IsTableExist(new(BusinessApiCatalog))
	if err != nil || !exists {
		return false, err
	}
	catalogs, err := GetBusinessApiCatalogs(owner, "")
	if err != nil {
		return false, err
	}
	for _, catalog := range catalogs {
		found, err := ormer.Engine.Table(catalog.RuleTable).Where("ptype = ? AND v0 = ?", "p", businessApiRoleSubject(roleId)).Exist(new(xormadapter.CasbinRule))
		if err != nil || found {
			return found, err
		}
	}
	return false, nil
}
