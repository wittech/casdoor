# 移动端统一认证接口

本项目直接提供以下接口，不需要其他业务系统代理登录。密码、短信和微信登录签发 Casdoor Token；不创建另一套业务 Token。

## 启用与数据库

2026-12-03 升级补充：上游默认存储 Provider 功能新增了 `setting.default_storage_provider varchar(100)`。当前数据库已通过 [增量迁移](migrations/setting-default-storage-postgres.sql) 补齐，并验证所有 Setting 字段可查询、提交后的字段结构正确。其他旧库升级时也需执行该脚本；否则关闭自动同步的实例会在 `InitSetting()` 启动阶段报缺列错误。数据库补齐后重启现有容器即可，不需要为此重新构建镜像。

默认关闭。在 `conf/app.conf` 中配置以下一行，或设置同名环境变量（也支持 `mobileAuthApplications_FILE`）：

```ini
mobileAuthApplications = {"YOUR_CLIENT_ID":{"scope":"openid profile","wechatProviders":{"android":"admin/wechat-mobile","ios":"admin/wechat-mobile"}}}
```

`YOUR_CLIENT_ID` 必须是已存在的 Application Client ID。`wechatProviders` 值为已配置的 Casdoor WeChat OAuth Provider ID，该 Provider 还必须出现在 Application 的 Providers 列表并允许登录。微信 AppSecret 仅保存在 Provider 服务端配置中。未配置的平台不能调用微信登录；鸿蒙通过真机验证后再加入 `harmonyos` 映射。仅密码/短信接入时可省略 `wechatProviders`。

应用必须满足：

- Application 和 Organization 未停用登录；对应密码/短信登录方式可见并启用。
- 密码登录允许 `password` grant；验证码登录允许 `urn:casdoor:params:oauth:grant-type:verification-code` grant。
- Access Token 和 Refresh Token 有效期大于零，`disableRefreshRotation=false`。
- scope 合法；配置签名证书及短信 Provider、模板、区号和图形验证。
- 配置固定的公开 `origin`（例如 `https://auth.example.com`），并让业务 API 使用对应签发方和该应用受众验证 Token。
- 仅允许已有人员登录。新接口不会自动注册手机号；MFA 或强制改密用户需要先完成现有认证中心的补充流程。

新增表：`mobile_session`、`mobile_wechat_binding`、`mobile_binding_ticket`、`mobile_rate_limit`。默认数据库同步会创建它们。当前仓库配置使用外部管理的数据库并关闭自动同步时，请先审阅、执行 [PostgreSQL 建表脚本](migrations/mobile-auth-postgres.sql)，不要为此打开全库自动同步。配置了表名前缀时，需要相应修改脚本中的表名及索引名。其他数据库可在隔离测试库中通过 Xorm 同步生成对应 DDL。

已核对当前 PostgreSQL 数据库：现有表位于 `public`，未使用表名前缀。2026-12-02 已按用户授权执行新增四张表的迁移并提交，独立只读连接复查通过。建表脚本与代码映射已对齐以下约定：

- `client_id` 使用 `varchar(100)`，与 `application.client_id` 一致。
- 新表的 `casdoor_user_id` 使用 `varchar(100)`，保存现有 `user.id`；现有扩展字段 `user.user_id` 为 `bigint`，两者不能混用。
- `provider_id` 保存 `owner/name`，长度为 201，容纳两个最长 100 字符的字段和分隔符。
- 索引使用现有 Xorm 的 `IDX_` / `UQE_` 命名约定；字段空值、默认值与 ORM 定义一致。现有用户标识采用组织范围的部分唯一索引，因此没有对 `user.id` 添加外键。

当前数据库已完成建表：共 29 个字段、4 个主键、7 个普通或唯一索引，迁移未修改原有用户、应用和 Token 表。后续可用 `go run ./scripts/mobile-schema-inspect` 再次只读检查结构，不启动应用或自动同步表。该工具只有显式传入 `-apply-mobile-schema` 时才执行上述迁移；提交前会验证字段、默认值、主键和索引，校验失败会回滚事务。其他环境仍需单独执行迁移。

生产环境设 `showSql=false`，因为 SQL 参数可能包含凭证或 Token。也应关闭反向代理、APM 对认证请求体、响应体和 Authorization 的采集。新增控制器只记录路由和结果码，不记录凭证。此次实现不自动修改现有数据库连接、密钥或部署配置。

## 协议

POST 使用 `Content-Type: application/json`，请求体上限 16 KiB，未知字段会被拒绝。所有接口使用 HTTPS；忽略 Cookie，不接受 URL 中的 Access Token。成功返回 `{"code":"OK","data":...}`；错误返回 `{"code":"...","message":"..."}`，绑定流程额外返回 `data`。

| 方法与路径 | JSON 请求或认证方式 |
| --- | --- |
| POST `/api/mobile/auth/login/password` | `clientId`, `username`, `password`，按需加 CAPTCHA 字段 |
| POST `/api/mobile/auth/verification-code/send` | `clientId`, `phone`, `countryCode`，按需加 CAPTCHA 字段 |
| POST `/api/mobile/auth/login/verification-code` | `clientId`, `phone`, `countryCode`, `code` |
| POST `/api/mobile/auth/login/wechat` | `clientId`, `platform`（android/ios/harmonyos）, `code` |
| POST `/api/mobile/auth/wechat/bind` | `bindingTicket`；同时提供近期密码/短信登录的 Bearer Token |
| POST `/api/mobile/auth/token/refresh` | `clientId`, `refreshToken` |
| POST `/api/mobile/auth/logout` | `clientId`, `refreshToken` |
| GET `/api/mobile/auth/me` | `Authorization: Bearer <accessToken>` |

CAPTCHA 字段为 `captchaType`、`captchaToken`，Default 类型额外提供 `captchaId`（验证码挑战 ID，不是客户端密钥）。CAPTCHA 的获取/展示继续对接现有 Provider 能力；本模块不新增图形验证码生成接口。

手机号建议传完整 E.164 格式（如 `+8613800000000`）。`countryCode` 使用 ISO 地区代码，例如中国为 `CN`，不是电话前缀 `86`；完整国际号码可以省略该字段，服务端会规范化。发送返回 `retryAfter` 秒；未知、停用或不允许登录的人员同样返回受理响应但不发送短信。发送频控保留现有规则，并增加数据库共享的应用/IP/接口分钟窗口限制：短信发送 6 次，登录接口 30 次；另对规范化手机号施加发送窗口限制。现有用户级失败锁定继续生效。限流不把客户端设备 ID 当可信身份。

密码登录示例：

```json
{"clientId":"YOUR_CLIENT_ID","username":"alice","password":"<password>"}
```

登录/刷新响应：

```json
{
  "code":"OK",
  "data":{
    "accessToken":"<Casdoor access token>",
    "refreshToken":"<Casdoor refresh token>",
    "tokenType":"Bearer",
    "expiresIn":3600,
    "user":{"id":"<stable User.Id>","organization":"org","username":"alice","displayName":"Alice"}
  }
}
```

有效期取应用配置。App 使用安全存储，刷新串行执行并原子替换两个 Token。这些移动端 Token 必须调用新增刷新接口；旧 OAuth 刷新入口会拒绝它们，以防绕过并发消费保护。旧方式签发的 Token 不受此规则影响，也不能直接调用移动端 `me`、绑定和刷新接口。

## 微信首次绑定

微信原生 SDK 在客户端关联并验证本次授权回调后，将一次性 code 提交给认证中心。服务端只向固定微信 HTTPS 换码地址请求，不接受客户端的换码 URL、openid、unionid 或用户 ID。

未绑定时返回 HTTP 409：

```json
{"code":"BIND_REQUIRED","message":"Verify an existing account to link WeChat","data":{"bindingTicket":"<opaque ticket>","expiresIn":300}}
```

用户通过密码/短信登录已有人员账号，然后在 5 分钟内使用该次登录的 Bearer Token 提交票据。成功返回 `{"code":"OK","data":{"bound":true}}`，继续使用当前会话。

票据只存摘要，数据库事务原子消费；绑定以“组织 + 微信 AppID + openid”为唯一身份。unionid 仅记录，不自动跨平台/组织合并。更换 AppID 后需重新验证绑定。首期不提供自动注册、换绑或解绑。

## 会话与业务接口

- 密码、短信、微信都保留应用准入、账号停用、MFA 和强制改密限制。`me` 和刷新重新检查账号状态。
- 绑定的近期认证时间来自 `mobile_session.auth_time`，刷新不延长它。
- Refresh Token 用数据库条件更新抢占，只有一个并发请求能成功。抢占后进程崩溃或刷新异常会关闭这次会话，需要重新登录，不会恢复旧凭证以形成重放窗口。
- 退出幂等，只撤销当前会话。多个设备相互独立。客户端断网清理本地凭证不等于服务端已撤销。
- 业务 API 校验 Casdoor Token 签名、签发方、受众及有效期，执行自己的资源权限；需要即时撤销时使用服务端 introspection 或有明确缓存时效的状态同步。只离线验签无法立即感知退出。
- 本模块不建立浏览器 Cookie SSO；网页单点登录仍使用标准 OAuth/OIDC。

常见错误：400 `INVALID_REQUEST/INVALID_PHONE/INVALID_PLATFORM`；401 `INVALID_CREDENTIALS/INVALID_VERIFICATION_CODE/SESSION_EXPIRED/RECENT_LOGIN_REQUIRED`；403 `APPLICATION_NOT_ALLOWED/SIGNIN_NOT_ALLOWED/ACCOUNT_DISABLED/MFA_REQUIRED/PASSWORD_CHANGE_REQUIRED/CAPTCHA_REQUIRED`；409 `BIND_REQUIRED/BIND_CONFLICT/BIND_TICKET_EXPIRED`；429 `TOO_MANY_ATTEMPTS/SEND_NOT_ALLOWED`；502/503 上游或配置不可用。原始数据库和微信错误不对客户端公开。

## 验证与回滚

针对性测试命令：`go test ./object ./controllers ./routers -run 'TestMobile|TestTokenWrapperOmitsEmptyRefreshToken' -count=1`。

本次已通过 15 个 `TestMobile*` 测试，并通过 Token 响应和原有登录方式规则的针对性回归。结构测试使用 PostgreSQL ORM 映射逐项核对迁移脚本的列类型、长度、主键、默认值和索引。完整生命周期测试使用临时 SQLite、真实测试证书签发的 Token、预置短信验证码和模拟微信换码响应；覆盖三种登录返回同一用户、首次绑定、刷新轮换、退出、账号停用、跨应用隔离和并发消费。HTTP 测试覆盖请求格式、默认关闭以及拒绝 Cookie/URL Token 认证。PostgreSQL 建表脚本已在当前配置的线上 casdoor 数据库执行，并完成提交后的独立只读复查；移动端接口仍需部署新镜像及真机联调。

还需在测试部署中配置短信服务商、签名证书和微信移动应用，验证三端真实回调、短信发送、完整 Token 生命周期及业务服务撤销效果。不能用模拟微信返回替代正式签名包的真机验收。

回滚先从 `mobileAuthApplications` 移除应用，停止新登录，并撤销该应用的既有移动端 Token；再回滚代码。不要直接删表，保留微信绑定及会话元数据以便恢复。表结构均为新增，不修改现有业务字段。过期票据和限流窗口会清理；会话元数据可在确认关联 Token 已失效后由运维按保留策略归档清理。
