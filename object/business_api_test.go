package object

import (
	"strings"
	"testing"

	"github.com/xorm-io/xorm"
)

func businessApiFixture(t *testing.T) {
	t.Helper()
	engine, err := xorm.NewEngine("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	engine.SetMaxOpenConns(1)
	if err = engine.Sync2(new(BusinessApiCatalog), new(User), new(ThirdPartyLink), new(Role), new(Application), new(Model), new(Adapter), new(Enforcer), new(Permission)); err != nil {
		t.Fatal(err)
	}
	previous := ormer
	ormer = &Ormer{Engine: engine}
	t.Cleanup(func() { ormer = previous; _ = engine.Close() })
	_, err = engine.Insert(&Application{Owner: "admin", Name: "service", Organization: "org"}, &User{Owner: "org", Name: "alice"}, &User{Owner: "org", Name: "bob"})
	if err != nil {
		t.Fatal(err)
	}
}

func businessApiRequest(version, revision int64, apis ...*BusinessApi) *BusinessApiSyncRequest {
	return &BusinessApiSyncRequest{Owner: "org", Application: "service", Environment: "production", Version: version, BaseRevision: revision, Complete: true, Apis: apis}
}

func TestBusinessApiSnapshotLifecycle(t *testing.T) {
	businessApiFixture(t)
	first, err := SyncBusinessApiCatalog(businessApiRequest(1, 0, &BusinessApi{Name: "orders.list", Method: "GET", Path: "/orders", DisplayName: "Orders"}))
	if err != nil {
		t.Fatal(err)
	}
	if first.Added != 1 || first.Catalog.Revision != 1 || first.Catalog.Apis[0].State != "active" {
		t.Fatalf("unexpected first sync: %+v", first)
	}
	if first.Catalog.Enforcer == "built-in/api-enforcer-built-in" {
		t.Fatal("must not use built-in enforcer")
	}
	second, err := SyncBusinessApiCatalog(businessApiRequest(2, 1, &BusinessApi{Name: "orders.list", Method: "get", Path: "/v2/orders", DisplayName: "Updated", Description: "Pagination"}))
	if err != nil {
		t.Fatal(err)
	}
	if second.Updated != 1 || second.Catalog.Apis[0].State != "active" {
		t.Fatalf("metadata update: %+v", second)
	}
	retire := businessApiRequest(3, 2)
	retire.AllowEmpty = true
	third, err := SyncBusinessApiCatalog(retire)
	if err != nil {
		t.Fatal(err)
	}
	if third.Retired != 1 || third.Catalog.Apis[0].State != "inactive" {
		t.Fatalf("retirement: %+v", third)
	}
	fourth, err := SyncBusinessApiCatalog(businessApiRequest(4, 3, &BusinessApi{Name: "orders.list", Method: "get", Path: "/orders"}))
	if err != nil {
		t.Fatal(err)
	}
	if fourth.Catalog.Apis[0].State != "review" {
		t.Fatal("reintroduced APIs must require review")
	}
	if _, err = ApproveBusinessApis("org", "service", "production", 4, []string{"orders.list"}); err != nil {
		t.Fatal(err)
	}
}

func TestBusinessApiSyncRejectsStalePartialAndDuplicateSnapshots(t *testing.T) {
	businessApiFixture(t)
	api := &BusinessApi{Name: "orders.list", Method: "get", Path: "/orders"}
	first, err := SyncBusinessApiCatalog(businessApiRequest(10, 0, api))
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []*BusinessApiSyncRequest{
		businessApiRequest(9, 1, api),
		businessApiRequest(11, 0, api),
		businessApiRequest(11, 1),
		businessApiRequest(11, 1, api, api),
		businessApiRequest(11, 1, &BusinessApi{Name: "other", Method: "get", Path: "/orders"}, api),
		businessApiRequest(11, 1, &BusinessApi{Name: "invalid", Method: "unknown", Path: "/orders"}),
	} {
		if _, err = SyncBusinessApiCatalog(request); err == nil {
			t.Fatalf("accepted invalid snapshot: %+v", request)
		}
	}
	partial := businessApiRequest(11, 1, api)
	partial.Complete = false
	if _, err = SyncBusinessApiCatalog(partial); err == nil {
		t.Fatal("accepted partial snapshot")
	}
	stored, err := GetBusinessApiCatalog("org", "service", "production")
	if err != nil || stored.Revision != first.Catalog.Revision {
		t.Fatalf("failed sync changed catalog: %+v %v", stored, err)
	}
	idempotent, err := SyncBusinessApiCatalog(businessApiRequest(10, 1, api))
	if err != nil || idempotent.Catalog.Revision != 1 {
		t.Fatalf("idempotent sync: %+v %v", idempotent, err)
	}
}

func TestBusinessApiMethodChangeNeedsReview(t *testing.T) {
	businessApiFixture(t)
	if _, err := SyncBusinessApiCatalog(businessApiRequest(1, 0, &BusinessApi{Name: "orders.list", Method: "get", Path: "/orders"})); err != nil {
		t.Fatal(err)
	}
	result, err := SyncBusinessApiCatalog(businessApiRequest(2, 1, &BusinessApi{Name: "orders.list", Method: "delete", Path: "/orders"}))
	if err != nil {
		t.Fatal(err)
	}
	if result.Catalog.Apis[0].State != "review" {
		t.Fatal("method change silently reused authorization")
	}
}

func TestBusinessApiRolesDenyRevocationAndIsolation(t *testing.T) {
	businessApiFixture(t)
	_, err := ormer.Engine.Insert(&Role{Owner: "org", Name: "reader", Users: []string{"org/alice"}, IsEnabled: true}, &Role{Owner: "org", Name: "restricted", Users: []string{"org/alice"}, IsEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	first, err := SyncBusinessApiCatalog(businessApiRequest(1, 0, &BusinessApi{Name: "orders.list", Method: "get", Path: "/orders"}))
	if err != nil {
		t.Fatal(err)
	}
	if allowed, _, err := EnforceManagedBusinessApi(first.Catalog.Enforcer, []interface{}{"org/alice", "orders.list", "get"}); err != nil || allowed {
		t.Fatalf("new API should deny: %v %v", allowed, err)
	}
	if _, err = SaveBusinessApiRolePermissions("org", "service", "production", "org/reader", 1, []BusinessApiGrant{{Api: "orders.list", Effect: "allow"}}); err != nil {
		t.Fatal(err)
	}
	if allowed, handled, err := EnforceManagedBusinessApi(first.Catalog.Enforcer, []interface{}{"org/alice", "orders.list", "get"}); err != nil || !handled || !allowed {
		t.Fatalf("role allow: %v %v %v", allowed, handled, err)
	}
	if _, err = SaveBusinessApiRolePermissions("org", "service", "production", "org/restricted", 2, []BusinessApiGrant{{Api: "orders.list", Effect: "deny"}}); err != nil {
		t.Fatal(err)
	}
	if allowed, _, err := EnforceManagedBusinessApi(first.Catalog.Enforcer, []interface{}{"org/alice", "orders.list", "get"}); err != nil || allowed {
		t.Fatalf("deny should override allow: %v %v", allowed, err)
	}
	if _, err = SaveBusinessApiRolePermissions("org", "service", "production", "org/restricted", 3, nil); err != nil {
		t.Fatal(err)
	}
	reader, _ := GetRole("org/reader")
	reader.IsEnabled = false
	if _, err = ormer.Engine.Where("owner = ? AND name = ?", "org", "reader").Cols("is_enabled").Update(reader); err != nil {
		t.Fatal(err)
	}
	if allowed, _, err := EnforceManagedBusinessApi(first.Catalog.Enforcer, []interface{}{"org/alice", "orders.list", "get"}); err != nil || allowed {
		t.Fatalf("disabled role retained access: %v %v", allowed, err)
	}
	if _, _, err = EnforceManagedBusinessApi(first.Catalog.Enforcer, []interface{}{"other/alice", "orders.list", "get"}); err == nil {
		t.Fatal("accepted cross-organization user")
	}
	if _, err = SaveBusinessApiRolePermissions("org", "service", "production", "other/reader", 4, nil); err == nil {
		t.Fatal("accepted cross-organization role")
	}
	if _, err = SaveBusinessApiRolePermissions("org", "service", "production", "org/reader", 0, nil); err == nil {
		t.Fatal("accepted stale role save")
	}
}

func TestBusinessApiMetadataSyncPreservesRulesAndRetiredApisDeny(t *testing.T) {
	businessApiFixture(t)
	if _, err := ormer.Engine.Insert(&Role{Owner: "org", Name: "reader", Users: []string{"org/alice"}, IsEnabled: true}); err != nil {
		t.Fatal(err)
	}
	first, err := SyncBusinessApiCatalog(businessApiRequest(1, 0, &BusinessApi{Name: "orders.list", Method: "get", Path: "/orders"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = SaveBusinessApiRolePermissions("org", "service", "production", "org/reader", 1, []BusinessApiGrant{{Api: "orders.list", Effect: "allow"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = SyncBusinessApiCatalog(businessApiRequest(2, 2, &BusinessApi{Name: "orders.list", Method: "get", Path: "/orders", Description: "Updated docs"})); err != nil {
		t.Fatal(err)
	}
	if allowed, _, err := EnforceManagedBusinessApi(first.Catalog.Enforcer, []interface{}{"org/alice", "orders.list", "get"}); err != nil || !allowed {
		t.Fatalf("metadata sync lost grants: %v %v", allowed, err)
	}
	request := businessApiRequest(3, 3)
	request.AllowEmpty = true
	if _, err = SyncBusinessApiCatalog(request); err != nil {
		t.Fatal(err)
	}
	if allowed, _, err := EnforceManagedBusinessApi(first.Catalog.Enforcer, []interface{}{"org/alice", "orders.list", "get"}); err != nil || allowed {
		t.Fatalf("retired API allowed: %v %v", allowed, err)
	}
}

func TestBusinessApiUserRoleNamespaceCollision(t *testing.T) {
	businessApiFixture(t)
	if _, err := ormer.Engine.Insert(&User{Owner: "org", Name: "reader"}, &Role{Owner: "org", Name: "reader", Users: []string{"org/alice"}, IsEnabled: true}); err != nil {
		t.Fatal(err)
	}
	first, err := SyncBusinessApiCatalog(businessApiRequest(1, 0, &BusinessApi{Name: "orders.list", Method: "get", Path: "/orders"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = SaveBusinessApiRolePermissions("org", "service", "production", "org/reader", 1, []BusinessApiGrant{{Api: "orders.list", Effect: "allow"}}); err != nil {
		t.Fatal(err)
	}
	allowed, _, err := EnforceManagedBusinessApi(first.Catalog.Enforcer, []interface{}{"org/reader", "orders.list", "get"})
	if err != nil || allowed {
		t.Fatalf("same-named user bypassed membership: allowed=%v error=%v", allowed, err)
	}
}

func TestBusinessApiManagedStorageCannotBeEditedThroughGenericApis(t *testing.T) {
	businessApiFixture(t)
	first, err := SyncBusinessApiCatalog(businessApiRequest(1, 0, &BusinessApi{Name: "orders.list", Method: "get", Path: "/orders"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = AddPolicy(first.Catalog.Enforcer, "p", []string{"role:org/reader", "orders.list", "get", "allow"}); err == nil {
		t.Fatal("raw AddPolicy bypassed managed CAS")
	}
	name, _ := businessApiScopeNames("org", "service", "production")
	if err = checkPermissionValid(&Permission{Owner: "org", Name: "bypass", Adapter: "org/" + name}); err == nil {
		t.Fatal("Permission API can write managed table")
	}
	if err = CheckSameDbAdapterTable(&Adapter{Owner: "org", Name: "alias", UseSameDb: true, Table: first.Catalog.RuleTable}); err == nil {
		t.Fatal("allowed a managed table alias")
	}
	upperTable := strings.ToUpper(first.Catalog.RuleTable)
	if err = CheckSameDbAdapterTable(&Adapter{Owner: "org", Name: "upper-alias", UseSameDb: true, Table: upperTable}); err == nil {
		t.Fatal("allowed a case-insensitive managed table alias")
	}
	if _, err = AddAdapter(&Adapter{Owner: "org", Name: "upper-alias", UseSameDb: true, Table: upperTable}); err != nil {
		t.Fatal(err)
	}
	if _, err = AddEnforcer(&Enforcer{Owner: "org", Name: "upper-alias", Model: "org/" + name, Adapter: "org/upper-alias"}); err != nil {
		t.Fatal(err)
	}
	if _, err = AddPolicy("org/upper-alias", "p", []string{"role:org/reader", "orders.list", "get", "allow"}); err == nil {
		t.Fatal("generic policy write bypassed uppercase managed alias")
	}
	if err = checkPermissionValid(&Permission{Owner: "org", Name: "upper-bypass", Adapter: "org/upper-alias"}); err == nil {
		t.Fatal("permission write bypassed uppercase managed alias")
	}
	model, err := GetModel("org/" + name)
	if err != nil {
		t.Fatal(err)
	}
	model.ModelText += "\n# drift"
	if _, err = ormer.Engine.Where("owner = ? AND name = ?", "org", name).Cols("model_text").Update(model); err != nil {
		t.Fatal(err)
	}
	if _, _, err = EnforceManagedBusinessApi(first.Catalog.Enforcer, []interface{}{"org/alice", "orders.list", "get"}); err == nil {
		t.Fatal("ignored managed model drift")
	}
}

func TestBusinessApiRoleRenameIsAtomicAndPreservesRetiredGrants(t *testing.T) {
	businessApiFixture(t)
	if _, err := ormer.Engine.Insert(&Role{Owner: "org", Name: "reader", Users: []string{"org/alice"}, IsEnabled: true}, &Role{Owner: "org", Name: "existing", IsEnabled: true}); err != nil {
		t.Fatal(err)
	}
	first, err := SyncBusinessApiCatalog(businessApiRequest(1, 0, &BusinessApi{Name: "orders.list", Method: "get", Path: "/orders"}, &BusinessApi{Name: "orders.detail", Method: "get", Path: "/orders/:id"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = SaveBusinessApiRolePermissions("org", "service", "production", "org/reader", 1, []BusinessApiGrant{{Api: "orders.list", Effect: "allow"}}); err != nil {
		t.Fatal(err)
	}
	role, _ := GetRole("org/reader")
	role.Name = "existing"
	if _, err = UpdateRole("org/reader", role, false, "en"); err == nil {
		t.Fatal("accepted duplicate role name")
	}
	rules, err := businessApiRules(first.Catalog)
	if err != nil || len(rules) != 1 || rules[0].V0 != businessApiRoleSubject("org/reader") {
		t.Fatalf("failed rename moved grants: %+v %v", rules, err)
	}
	role.Name = "renamed"
	if _, err = UpdateRole("org/reader", role, false, "en"); err != nil {
		t.Fatal(err)
	}
	catalog, _ := GetBusinessApiCatalog("org", "service", "production")
	if _, err = SyncBusinessApiCatalog(businessApiRequest(2, catalog.Revision, &BusinessApi{Name: "orders.detail", Method: "get", Path: "/orders/:id"})); err != nil {
		t.Fatal(err)
	}
	catalog, _ = GetBusinessApiCatalog("org", "service", "production")
	if _, err = SaveBusinessApiRolePermissions("org", "service", "production", "org/renamed", catalog.Revision, []BusinessApiGrant{{Api: "orders.detail", Effect: "allow"}}); err != nil {
		t.Fatal(err)
	}
	rules, err = businessApiRules(catalog)
	if err != nil || len(rules) != 2 {
		t.Fatalf("saving active APIs removed historical grants: %d %v", len(rules), err)
	}
	if ok, err := DeleteRole(role); err != nil || !ok {
		t.Fatalf("delete role: %v %v", ok, err)
	}
	rules, err = businessApiRules(catalog)
	if err != nil || len(rules) != 0 {
		t.Fatalf("deleted role retained policies: %d %v", len(rules), err)
	}
}

func TestBusinessApiPreviewResolvesInheritanceAndDisabledUsers(t *testing.T) {
	businessApiFixture(t)
	if _, err := ormer.Engine.Insert(&Role{Owner: "org", Name: "child", Users: []string{"org/alice"}, IsEnabled: true}, &Role{Owner: "org", Name: "parent", Roles: []string{"org/child"}, IsEnabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncBusinessApiCatalog(businessApiRequest(1, 0, &BusinessApi{Name: "orders.list", Method: "get", Path: "/orders"})); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveBusinessApiRolePermissions("org", "service", "production", "org/parent", 1, []BusinessApiGrant{{Api: "orders.list", Effect: "allow"}}); err != nil {
		t.Fatal(err)
	}
	preview, err := GetBusinessApiRolePermissions("org", "service", "production", "org/child", "org/alice")
	if err != nil || preview.Rows[0].Effective != "allow" || len(preview.Rows[0].Sources) != 1 {
		t.Fatalf("inheritance: %+v %v", preview, err)
	}
	if _, err := ormer.Engine.Where("owner = ? AND name = ?", "org", "alice").Cols("is_forbidden").Update(&User{IsForbidden: true}); err != nil {
		t.Fatal(err)
	}
	preview, err = GetBusinessApiRolePermissions("org", "service", "production", "org/child", "org/alice")
	if err != nil || preview.Rows[0].Effective != "deny" {
		t.Fatalf("disabled user preview allowed: %+v %v", preview, err)
	}
}
