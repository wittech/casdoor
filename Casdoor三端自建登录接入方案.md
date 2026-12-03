# Casdoor 三端自建登录接入方案

## 1. 方案结论与实施状态

本项目作为统一用户认证中心，直接为 Android、iOS、HarmonyOS 提供登录接口。三端自行构建账号密码、短信验证码和微信登录页面，直接调用本项目新增的 `/api/mobile/auth/` 接口。无需新建认证服务，也无需由其他业务系统代理登录或签发另一套 Token。

三种登录方式最终关联同一个 Casdoor 用户，使用同一 Application 下的 Casdoor Access Token 和 Refresh Token。用户、凭证、微信身份绑定、登录策略、签发、刷新和撤销统一由本项目管理。

**接口代码已按本方案加入当前项目，尚未部署或完成三端真机联调。** 启用配置、数据库迁移和实际请求示例见 [移动端接口接入说明](docs/mobile-auth.md)。下文保留设计与验收要求；具体已实现行为以该接入说明和源码为准。

```text
Android / iOS / HarmonyOS 自建登录页
                 ↓ HTTPS
Casdoor：/api/mobile/auth/*（本项目新增）
  ├─ 密码、验证码认证：复用现有实现
  ├─ 微信原生登录：服务端换取身份、验证并绑定已有用户
  ├─ 用户与组织：统一 Casdoor 人员主档
  └─ Token：统一签发、刷新、撤销及状态核验
                 ↓ Access Token
各业务 API：验证 Casdoor Token，执行各自业务权限
```

业务 API 仍需鉴权，但不负责登录、微信换码或另行签发登录 Token。统一认证中心不意味着不同业务应用可以无条件共用 Token；每个接入系统仍应明确 Application、受众和权限边界。

## 2. 职责与身份约定

| 参与方 | 职责 |
| --- | --- |
| 三端登录页 | 采集凭证、调用认证中心、维护登录状态；不保存密码和验证码 |
| 平台微信适配层 | 唤起微信原生授权、校验本次授权回调关联、获取一次性 code |
| 本项目移动端认证模块 | 校验应用和登录方式、编排认证、管理微信绑定、统一响应 |
| Casdoor 现有核心 | 用户、组织、密码、验证码、证书、Token 记录、认证策略与审计 |
| 各业务 API | 校验 Token 签名、签发方、受众、时效和必要的撤销状态，执行业务授权 |

- 对外 `user.id` 使用稳定的 Casdoor `User.Id`，同时返回组织标识。不要将可变用户名作为跨系统唯一键。
- Token 的 `sub` 等声明需按实际 Token 格式核对，与稳定用户身份建立明确对应关系。
- `clientId` 是公开应用标识，不是权限证明；由服务端解析 Application 和 Organization，不能由客户端覆盖组织归属。
- App 不携带 Casdoor Client Secret、微信 AppSecret、管理账号密钥或签名私钥。
- 用户身份、角色、openid、unionid 和认证结果由服务端验证，不能信任客户端上报的“已验证”标记。

## 3. 现有能力与新增边界

| 能力 | 已有实现 | 本次改造 |
| --- | --- | --- |
| 密码认证 | `object/token_oauth.go` 的 `GetPasswordToken` | 新接口检查应用准入，复用认证及签发 |
| 短信发送 | `controllers/verification.go` 的 `SendVerificationCode` | 提取可复用服务逻辑，保留图形验证、频控和模板选择 |
| 验证码认证 | `object/token_verification_code.go` 的 `GetVerificationCodeToken` | 统一参数与响应，保留验证码消费及人员准入 |
| Token 签发 | `object/token_oauth.go` 等 | 复用证书、格式及存储，补齐微信认证后受控签发入口 |
| 刷新、撤销 | `object/token_oauth_util.go` 的 `RefreshToken`、`RevokeToken` | 包装移动端接口，核验应用归属与会话边界 |
| 用户信息 | `controllers/account.go` 的 `GetUserinfo` 等 | 验证 Bearer Token，输出最小用户视图 |
| 原生微信登录及绑定 | 已有微信 Provider、另有微信小程序流程 | 新增移动应用流程及绑定约束，不能直接使用小程序登录分支 |

新增控制器调用同进程服务函数，不通过 HTTP 请求本机接口。旧控制器中的可复用逻辑应抽取为服务函数，同时保持旧接口兼容，避免复制两套认证实现。

源码核查修正：当前 `password` 分支调用的 `GetPasswordToken()` 不接收或校验 Client Secret，因此原文“密码 grant 必须提供 Client Secret”不适用于当前这条实现路径。不能将 App 持有 Secret 作为新接口的设计前提。

## 4. 应用与平台配置

### 4.1 Casdoor

1. 为 App 配置 Application 和 Organization，三端原则上共用同一逻辑应用；需要平台隔离时使用不同 Application，并明确身份与受众映射。
2. 明确允许调用移动端接口的应用范围，开启对应登录方式、grant 和所需 scope。包装接口必须保留原上层入口的检查，不能直接调用底层函数而绕过 grant 或应用策略。
3. 配置短信 Provider、模板、区号、图形验证、发送频率及失败次数限制；发送和认证使用一致的规范化手机号。
4. 首期按“已有人员登录”设计，禁止未注册手机号自动注册。开放注册时另行确定人员准入与资料补全规则。
5. 配置签名证书、Token 格式和有效期；确认业务 API 认可的签发方、受众和 scope。
6. MFA、强制改密、锁定、停用等约束继续生效。尚未提供补充认证页面时明确拒绝并返回相应状态，不能绕过后签发。

### 4.2 微信移动应用

- 在认证中心配置微信移动应用 AppID、AppSecret 及各平台授权配置。服务端按允许的 `clientId + platform` 映射选择 Provider，不接受客户端任意传入 AppID、Secret 或换码地址。
- 原生 App、PC 扫码、公众号网页授权和小程序应分别验证。现有 `wechat_miniprogram` 分支不是原生 App 登录的现成实现。
- SDK、签名、回调、Universal Link、Flutter 插件及 HarmonyOS 支持须在实施时依据官方资料和目标设备验证。本仓库不能证明 App 插件已安装或鸿蒙微信能力已可用。
- 同意隐私协议后初始化相关 SDK；该平台能力通过验证后才展示微信入口。

## 5. 新增接口契约

以下接口已在本项目注册。使用 HTTPS，POST 默认使用 `application/json`；新旧参数转换由服务层负责，不依赖浏览器 Cookie。

| 接口 | 主要输入 | 认证要求及输出 |
| --- | --- | --- |
| `POST /api/mobile/auth/login/password` | `clientId`、`username`、`password` | 凭证认证成功后返回统一 Token 响应 |
| `POST /api/mobile/auth/verification-code/send` | `clientId`、`phone`、`countryCode`、图形验证凭据 | 返回 `retryAfter`（秒），不暴露账号是否存在 |
| `POST /api/mobile/auth/login/verification-code` | `clientId`、`phone`、`countryCode`、`code` | 验证码认证后返回统一 Token 响应 |
| `POST /api/mobile/auth/login/wechat` | `clientId`、`platform`、微信一次性 `code` | 已绑定则签发；未绑定返回 `BIND_REQUIRED` 与短期绑定票据 |
| `POST /api/mobile/auth/wechat/bind` | `bindingTicket`，Authorization 中的近期登录 Access Token | 验证微信身份与当前账号后原子绑定，继续使用当前会话 |
| `POST /api/mobile/auth/token/refresh` | `clientId`、`refreshToken` | 以 Refresh Token 认证并轮换，不要求有效 Access Token |
| `POST /api/mobile/auth/logout` | `clientId`、`refreshToken` | 验证会话凭证并撤销当前会话；幂等，不默认退出全部设备 |
| `GET /api/mobile/auth/me` | Authorization 中的 Access Token | 校验 Token 与当前账号状态，返回最小用户信息 |

登录、刷新成功的统一响应示例：

```json
{
  "code": "OK",
  "data": {
    "accessToken": "<Casdoor access token>",
    "refreshToken": "<Casdoor refresh token>",
    "tokenType": "Bearer",
    "expiresIn": 3600,
    "user": {
      "id": "<Casdoor User.Id>",
      "organization": "<organization>",
      "username": "<username>",
      "displayName": "<display name>"
    }
  }
}
```

`expiresIn` 单位为秒，示例值不是固定配置。刷新后原子替换两个 Token。敏感响应设置 `Cache-Control: no-store`，用户信息使用字段白名单，禁止直接序列化完整 User 对象。

错误响应统一为 `code`、安全的 `message`、可选 `requestId` 及必要的流程数据。HTTP 400 表示参数错误，401 表示认证失败或会话失效，403 表示策略拒绝，409 表示绑定流程或冲突，429 表示限流，502/503 表示上游异常。未绑定返回 409、`BIND_REQUIRED` 及 `data.bindingTicket`、`data.expiresIn`。

建议错误码包括 `INVALID_CREDENTIALS`、`INVALID_VERIFICATION_CODE`、`TOO_MANY_ATTEMPTS`、`ACCOUNT_DISABLED`、`MFA_REQUIRED`、`PASSWORD_CHANGE_REQUIRED`、`BIND_REQUIRED`、`BIND_CONFLICT`、`BIND_TICKET_EXPIRED`、`WECHAT_NOT_AVAILABLE`、`SESSION_EXPIRED`。

旧实现部分错误只有文本描述，开发时应补充结构化错误映射，不能依赖中文或英文错误字符串匹配状态。未知账号与错误密码保持一致的对外表现；充分确认账号归属后再暴露细分账号状态。

## 6. 登录与绑定流程

### 6.1 密码登录

```text
App → 新增密码登录接口
    → 解析允许的 Application / Organization，检查登录方式、grant、scope
    → 复用密码认证、账号状态及登录策略检查
    → 通过现有签发链路生成并记录 Casdoor Token
    → 返回统一响应
```

保留 LDAP 等现有认证分支。MFA、强制改密、无本地密码等状态不能降级为普通密码成功，也不能通过管理 API 修改用户密码来适配登录。

### 6.2 手机验证码登录

```text
App → 验证码发送接口 → 图形验证、频控、现有短信发送
App → 验证码登录接口 → 验证并消费验证码、检查人员准入
                    → 检查账号状态及登录策略 → 签发 Casdoor Token
```

发送逻辑内部对应现有 `type=phone`、`method=login`、`dest`、`countryCode`、`applicationId` 及图形验证字段；`applicationId` 由服务端从 `clientId` 解析为 `owner/name`。旧 Token 接口使用 `country_code`，新 JSON 接口统一为 `countryCode`，由服务层转换。

不能因包装新接口而关闭图形验证、验证码消费、失败次数或 IP 策略。只信任受控反向代理传递的来源 IP；客户端设备标识仅用于辅助频控。

### 6.3 微信已绑定登录

```text
App 微信 SDK 授权 → 获取一次性 code → 新增微信登录接口
    → 认证中心按允许的平台配置向微信换取身份
    → 查找同一组织边界内的绑定
    → 检查用户、应用准入、MFA 和其他策略
    → 使用现有证书及 Token 存储签发 Casdoor Token
```

现有 Provider 换码逻辑需验证移动应用适用性。上游请求设置超时，区分失效 code、授权失败与网络异常，不直接透传上游原始响应。

微信签发入口只接受服务端验证过的身份，不提供“传 userId 即签发”的公共接口。复用内部签发函数时补齐认证前置条件、scope 和应用校验，并确认 grant 标记、刷新、撤销及审计兼容性。

### 6.4 首次微信登录与绑定

1. 微信换码成功但未绑定时生成高熵、不透明的 `bindingTicket`，建议有效期 5 分钟。服务端保存摘要，关联已验证微信身份、应用、组织、平台及到期时间。
2. App 引导用户通过密码或短信验证码登录已有 Casdoor 账号。
3. App 携带该次近期认证的 Access Token 和绑定票据调用绑定接口。用户 ID 只从已验证 Token 和服务端会话获取。
4. 服务端确认会话有效且未撤销、应用和组织相符、原始认证发生在规定的近期窗口内。刷新不能重置原始认证时间；现有模型不足时补充认证时间记录。
5. 通过事务或等效原子操作检查唯一约束、写入绑定并消费票据，阻止并发绑定同一身份到不同用户。
6. 返回绑定结果，App 继续使用刚才获得的会话，无需仅为绑定再次签发 Token。

绑定记录至少包含组织、Casdoor 稳定用户 ID、Provider/开放平台作用域、AppID、openid、可选 unionid 和创建时间。openid 在组织及 AppID 范围内唯一；unionid 只在已验证的同一开放平台作用域内关联，不用于跨组织自动合并账号。

票据存储须支持多实例共享、到期和原子消费，不能仅存单进程内存。不得凭昵称、头像或客户端手机号自动绑定已有人员。首期不提供自动创建人员、换绑或解绑；这些需求需增加明确的二次认证流程及接口。

## 7. Token、退出与统一认证边界

### 7.1 一套 Token

三种登录复用 Casdoor Token、证书及持久化体系，不新增业务 Token 密钥或第二套刷新令牌存储。微信绑定票据只是临时流程凭据。

刷新复用现有 `RefreshToken`，保留应用归属、scope、受众、账号状态和有效期约束。实施时验证轮换与并发消费是否满足防重放要求；存在缺口则在核心层补齐并测试，不能增加新路由后就视为已经满足。

### 7.2 当前设备退出

退出接口以 Refresh Token 定位并验证当前应用会话，复用撤销逻辑使它及其关联访问凭证失效。已撤销或不存在的凭证返回统一幂等结果。不应只删除 App 本地 Token，也不默认撤销用户全部设备。

**外部业务服务只做离线 JWT 验签和过期检查，无法感知服务端撤销。** 若要求即时退出或即时停用，业务 API 需采用服务端 introspection、撤销状态查询或有明确缓存时效的状态同步；相关服务凭证仅保留在业务服务。允许短暂延迟的场景采用短有效期 Access Token，并明确延迟上限。

### 7.3 与浏览器 SSO 的区别

这些 JSON 接口统一人员与 Token，不自动建立浏览器 Cookie 会话。网页跨系统免登录继续使用 Casdoor 标准 OAuth/OIDC 授权流程，单独验证回调、浏览器会话和单点退出。App 持有 Token 不等于浏览器 SSO 已经完成。

## 8. 当前 Casdoor 仓库改造位置

下列新增文件名为建议，实施时遵循仓库现有结构。

| 位置 | 改造内容 |
| --- | --- |
| `routers/router.go` | 注册 8 个移动端认证路由 |
| `controllers/mobile_auth.go`（新增） | 请求解析、参数校验、HTTP 状态与统一响应 |
| `form/mobile_auth.go`（新增） | 请求结构和字段约束 |
| `object/mobile_auth.go`（新增） | 应用准入、策略检查、认证与 Token 编排 |
| `object/mobile_wechat_binding.go`（新增） | 身份映射、唯一约束、绑定事务和票据消费 |
| `controllers/verification.go` 及相关服务 | 抽取短信发送复用逻辑，保持旧接口兼容 |
| `object/token_oauth.go`、`object/token_oauth_util.go` | 复用签发、刷新、撤销，补充必要的受控入口 |
| `idp/wechat.go` | 评估并适配移动应用换码，保持其他微信场景兼容 |
| `object/ormer.go` 等模型注册位置 | 注册新增模型及索引，设计现有数据迁移 |
| `authz/authz.go`、`routers/authz_filter.go` 等 | 精确配置匿名入口和 Token 保护 |
| CORS、来源检查与自动登录过滤器 | 核对新增路径兼容性，不开放无关管理接口 |

登录、发送验证码和微信换码允许未登录请求，但仍需凭证、限流与应用校验。刷新和退出以会话凭证认证，`me` 和 `bind` 校验 Bearer Token；不能整个路径前缀无条件放行或依赖 Cookie 默认用户。

现有配置和代码可能含其他工作中的修改，实施时只合并必要变更，不覆盖无关改动。旧 OAuth/OIDC、Web 登录及管理接口保持兼容。

## 9. 三端客户端及业务 API

客户端共用 AuthRepository、SessionController 和 HTTP 协议，平台适配层负责微信与安全存储。启动恢复会话；收到认证失败后串行刷新一次并受控重试，登录及刷新请求不进入自动刷新循环。Token 不存普通偏好设置，不写日志或埋点。

退出先调用认证中心，再清理本地会话；断网时先清理本机状态，但不能宣称远端已撤销。公开内容保留访客访问，受保护操作登录成功后回到原页面。

业务 API 使用 `Authorization: Bearer <Casdoor access token>`，验证签名、签发方、受众、有效期及必要的账号状态，再执行资源权限判断。`me` 仅用于身份展示，不能代替业务端授权。公钥发现和 introspection 可复用现有端点，不需要业务端代理登录。

原文的 `lib/controllers/session_controller.dart`、`lib/services/response_interceptor.dart`、`pubspec.yaml` 等属于待核查的 Flutter 仓库，不在当前项目。不能据此断言插件版本、现有日志或安全存储状态。

## 10. 开发顺序与验收

### 第一阶段：密码、短信、会话闭环

- 完成密码登录、发送验证码、验证码登录、刷新、退出、用户信息 6 个接口。
- 确定 Application、人员准入、Token 格式、签发方、受众及撤销检查方式。
- 覆盖正常用户、错误凭证、未知用户、锁定、停用、MFA、强制改密、跨应用和跨组织请求。
- 验证手机号规范化、验证码重放、发送及认证频控、禁止自动注册。
- 验证刷新轮换、并发、旧凭证重放、当前会话退出、其他设备不误伤及业务 API 撤销生效。

### 第二阶段：微信登录及绑定

- 完成微信登录和绑定 2 个接口、Provider 配置、绑定模型与票据存储。
- 真机验证授权回调、取消、未安装微信、code 重放、上游超时及平台配置错误。
- 验证票据过期/重放、伪造用户 ID、跨组织/跨应用绑定、非近期会话、冲突与并发绑定。
- 验证微信登录执行停用、MFA 等策略，并获得可刷新、可撤销的 Casdoor Token。
- HarmonyOS 在目标系统与微信客户端单独验收，通过后开放微信入口。

### 发布门槛

- 密码、验证码、微信 code、绑定票据和 Token 在请求日志、响应日志、审计、埋点及崩溃上报中脱敏。
- 使用 HTTPS，秘密仅保留在认证中心。
- 三端协议一致，新接口测试及旧登录、OAuth/OIDC 回归通过。
- 提供配置、接口示例、错误码、数据库迁移与回滚说明。
- 实现及联调完成后再将本文的“待实施”更新为实际完成状态。

## 11. 本地核查依据

- `routers/router.go`：现有认证、验证码、Token 和发现接口。
- `controllers/token.go`、`object/token_oauth.go`：grant 分发、密码认证与签发。
- `form/verification.go`、`controllers/verification.go`：验证码发送字段及校验。
- `object/token_verification_code.go`：验证码认证、注册条件和 MFA 限制。
- `object/token_oauth_util.go`：刷新、应用归属校验与撤销。
- `controllers/account.go`：用户信息。
- `authz/authz.go`、`routers/`：授权及过滤链。

平台 SDK 与生产部署能力不在本次文档核查范围，实施时另行验证。本方案不再采用其他业务系统代理登录并签发业务 Token 的架构。

