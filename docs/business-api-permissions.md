# 业务接口目录与角色权限

本功能将业务接口的说明与角色授权分开管理。Casdoor 的内置 `api-model-built-in`、`api-adapter-built-in` 和 `casbin_api_rule` 不变；文件资源模块不参与此流程。

## 首次接入

1. 构建并启动包含这些变更的 Casdoor。原有数据库初始化会新增 `business_api_catalog` 表和应用的 `business_api_sync_only` 字段。
2. 在应用的“安全”页启用“应用凭据仅用于接口同步与鉴权”，保存。该选项保留 OIDC Token 操作，以及应用自己的接口目录同步和业务鉴权；禁止用 Client ID/Secret 修改用户、角色、策略或应用。没有开启该选项时，应用凭据仍保留 Casdoor 原有的组织管理权限。
3. 使用此应用的 Client ID/Secret 在 Midway 执行接口同步。首次同步会为“组织 + 应用 + 环境”创建独立模型、同库适配器和执行器。策略表名为 `casbin_business_api_<scope hash>`，同步结果返回执行器 ID。
4. 管理员在“授权 → 业务接口”查看目录，在“角色 → 编辑角色 → 接口权限”配置允许、拒绝或未配置。
5. 在 Midway 启用自动接口鉴权。新增接口默认没有授权；公开接口按业务服务自己的白名单放行。

## 数据与执行器

`BusinessApiCatalog` 每条记录保存一个应用/环境的完整接口快照、单调递增发布版本、配置 revision，以及受管执行器和策略表绑定。接口具有稳定 `name`、名称、描述、模块、HTTP 方法、路由模板、公开标记和生命周期状态。

接口说明更新不会改写角色授权。标准 Casbin 表只保存 `p` 规则，其模型为：

```ini
[request_definition]
r = sub, obj, act
[policy_definition]
p = sub, obj, act, eft
[role_definition]
g = _, _
[policy_effect]
e = some(where (p.eft == allow)) && !some(where (p.eft == deny))
[matchers]
m = g(r.sub, p.sub) && r.obj == p.obj && r.act == p.act
```

请求为 `[组织/用户, 接口标识, 小写 HTTP 方法]`。策略角色使用 `role:组织/角色` 命名空间，以避免同名用户获得角色权限；特别长的角色 ID 使用确定性的哈希标识。角色页面仍展示原始角色名。

受管执行器的单次和批量 `/api/enforce` 会实时调用 Casdoor 的角色解析器，处理直接成员、用户组、启用状态和角色继承。用户→角色的 `g` 关系只在内存中生成；不接收客户端传来的角色列表，也不持久化第二份角色成员关系。禁用/删除用户、禁用角色后，不会继续使用旧 JWT 中的角色授权。

这些执行器的原始策略表只供诊断查看。修改授权使用角色页面或专用角色 API；普通策略 CRUD、Permission 引用以及适配器别名不能写入受管表。执行器、模型或适配器被修改/移除时，鉴权失败，不会静默继续使用与界面不符的配置。

## API

| 方法与路径 | 用途 |
| --- | --- |
| `GET /api/get-business-api-catalogs?owner=...` | 管理员列出组织的目录；应用凭据还必须指定自己的 application |
| `GET /api/get-business-api-catalog?owner=...&application=...&environment=...` | 读取当前完整快照和 revision；首次同步前 data 为 null |
| `POST /api/sync-business-api-catalog` | 原子新增或替换接口快照 |
| `POST /api/approve-business-apis` | 管理员确认待检查接口重新启用 |
| `GET /api/get-role-api-permissions?owner=...&application=...&environment=...&role=组织/角色` | 查看直接配置、角色继承结果及来源 |
| 同上再增加 `user=组织/用户` | 预览该用户所有有效角色叠加后的结果 |
| `POST /api/update-role-api-permissions` | 管理员原子保存当前角色、应用和环境的直接授权 |

返回仍采用 Casdoor 的 `{status, msg, data}` 格式。版本/revision 冲突返回 HTTP 409，参数错误返回 400，身份或范围不足返回 403。所有管理操作要求本组织管理员或全局管理员；应用凭据可同步自己应用的目录，但专用角色授权接口不接受应用凭据。

同步请求示例：

```json
{
  "owner": "example-org",
  "application": "service-midway",
  "environment": "production",
  "version": 2026113001,
  "baseRevision": 0,
  "complete": true,
  "allowEmpty": false,
  "apis": [
    {
      "name": "order.list",
      "displayName": "订单列表",
      "description": "分页查询订单",
      "module": "订单管理",
      "method": "get",
      "path": "/orders",
      "public": false
    }
  ]
}
```

保存角色授权示例：

```json
{
  "owner": "example-org",
  "application": "service-midway",
  "environment": "production",
  "role": "example-org/order-reader",
  "baseRevision": 1,
  "grants": [{"api": "order.list", "effect": "allow"}]
}
```

角色提交中的 grants 是当前角色对正常、非公开接口的完整直接配置，未提交项变为未配置。其他角色、其他应用及已下线/待检查条目的历史规则保留。角色改名和删除会迁移/清理相应规则；不能把有受管授权的角色直接迁移到另一个组织。

## 同步与变更规则

- 第一次同步要求 `baseRevision: 0`；后续先读取当前 revision 再提交。
- 每次变更接口清单必须增大发布 `version`。同一版本、同一内容可重复提交；旧版本、同版本不同内容和过期 revision 被拒绝。
- `complete` 必须为 true；空清单只有同时显式设置 `allowEmpty: true` 才能下线全部接口。每个快照上限 10000 个接口，请求体上限 5 MiB。
- 新增接口登记为正常，但不会生成任何允许规则。
- 名称、说明、模块和 URL 更新保留既有授权；使用稳定 name 才能识别同一个接口。
- HTTP 方法变化、下线后重新出现，以及公开接口变成受保护接口，进入待检查状态；管理员确认后启用。
- 下线接口保留说明和历史规则，但鉴权不放行。重新启用后的旧方法规则不会自动变成新方法规则。
- 目录同步、接口审批、角色授权都会增加配置 revision。并发保存发生冲突时页面保留未保存内容，需刷新后重新确认；不会自动覆盖他人的配置。

接口标识应在改变 URL 时保持稳定，但改变操作含义时使用新标识或新方法，不要把一个已授权的“查询”标识复用于“删除”。同一应用不同环境的目录、执行器和策略表完全分开。

## 验证

后端测试使用隔离 SQLite，不访问部署数据库：

```sh
go test ./object ./controllers ./authz -run 'TestBusinessApi|TestGetPoliciesIncludesGroups|TestUserCreationDefaults' -count=1
go build -o /tmp/casdoor-business-api-check .
```

前端复用现有 TypeScript/ESLint/Vite 检查。`web/scripts/test-business-api.mjs` 使用本机 Chrome、独立临时浏览器目录与模拟响应，验证真实组件的授权保存、冲突保留、离开确认、用户预览、重新启用和移动布局；不访问真实 Casdoor：

```sh
cd web
yarn typecheck
yarn test:business-api
yarn build
```

Linux 等环境可通过 `CHROME_BIN` 指定 Chrome/Chromium 可执行文件。
