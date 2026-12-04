# Casdoor 三端移动端登录接口文档

适用客户端：Android、iOS、HarmonyOS。客户端自建登录页面，直接调用 Casdoor 认证中心。本文按当前代码实现编写，供移动端联调；认证中心部署、数据库迁移和服务商配置见 [服务端接入说明](docs/mobile-auth.md)，Redis 鉴权细节见 [移动端 Redis Access Token 校验](docs/mobile-redis-access.md)。

## 1. 接入信息与环境状态

| 项目 | 值 |
| --- | --- |
| Base URL | `https://jarwin.aigjy.com` |
| Client ID | `b57b8f375cb55c5498423212be543d0f` |
| 应用 | `app-mobile`，所属组织 `organization_hn` |
| 请求格式 | POST 使用 `Content-Type: application/json; charset=utf-8`；GET 不需要请求体 |
| 认证方式 | 需要 Access Token 的接口使用 `Authorization: Bearer <accessToken>` |
| 设备标识 | 三种登录均传同一安装实例的 `deviceId`；`deviceType` 传 `android`、`ios` 或 `harmonyos` |
| 当前线上状态 | 域名、路由、应用准入及密码登录已验证；阿里云短信 Provider 已关联应用，`liuhao` 已绑定手机号，移动端发送验证码接口返回 `OK` 且生成发送记录；验证码登录待用户输入短信 code 联调；微信 Provider 尚未配置 |

所有请求使用 HTTPS。POST 请求体上限 16 KiB，只接受本文列出的 JSON 字段，多余字段会被拒绝。客户端无需、也不应保存 Casdoor Client Secret、微信 AppSecret。`clientId` 在需要它的每个请求中都传同一个值。错误码以响应体 `code` 为准，不根据 `message` 文本判断业务状态。

接口不使用浏览器 Cookie，也不接受 URL 参数中的 Access Token。登录、刷新得到的 Token 应放入设备安全存储，不写入日志、埋点或普通偏好设置。

## 2. 通用响应

密码、短信和已绑定微信登录，以及刷新成功时，HTTP 200：

```json
{
  "code": "OK",
  "data": {
    "accessToken": "<accessToken>",
    "refreshToken": "<refreshToken>",
    "tokenType": "Bearer",
    "expiresIn": 3600,
    "user": {
      "id": "<稳定的 Casdoor 用户 ID>",
      "organization": "organization_hn",
      "username": "<用户名>",
      "displayName": "<显示名称>"
    }
  }
}
```

`expiresIn` 是 Access Token 的剩余有效秒数，示例值并非所有环境的固定值。`user.id` 是稳定身份标识；`username` 可以修改，业务端不要用它作永久用户主键。错误响应示例：

登录响应目前不返回 `deviceId`。客户端应自行生成并持久保存它，重新登录时继续传相同值；刷新和退出只传原会话的 Refresh Token，不重新提交设备标识。

```json
{"code":"INVALID_CREDENTIALS","message":"INVALID_CREDENTIALS"}
```

成功响应包含 `code`、`data`；失败包含 `code`、`message`，微信待绑定失败还包含 `data`。认证响应带 `Cache-Control: no-store`。

## 3. 接口一览

| 功能 | 方法和路径 | 当前环境 |
| --- | --- | --- |
| 账号密码登录 | `POST /api/mobile/auth/login/password` | 已可联调 |
| 发送短信验证码 | `POST /api/mobile/auth/verification-code/send` | 已完成线上发送验证 |
| 短信验证码登录 | `POST /api/mobile/auth/login/verification-code` | 已配置，待用户输入短信 code 联调 |
| 微信登录 | `POST /api/mobile/auth/login/wechat` | 待微信 Provider 和真机配置 |
| 微信首次绑定 | `POST /api/mobile/auth/wechat/bind` | 待微信 Provider 和真机配置 |
| 刷新 Token | `POST /api/mobile/auth/token/refresh` | 可用密码登录所得 Token 联调 |
| 退出当前设备 | `POST /api/mobile/auth/logout` | 可用密码登录所得 Token 联调 |
| 查询当前用户 | `GET /api/mobile/auth/me` | 可用密码登录所得 Token 联调 |

### 3.1 三端设备参数

密码、短信验证码和微信登录请求都支持以下字段：

| JSON 字段 | 类型 | 规则 | 说明 |
| --- | --- | --- | --- |
| `deviceId` | string | 建议始终传；启用同设备 Token 数量限制时必填，去首尾空白后最多 100 字符 | 客户端安装实例的稳定标识，同一安装实例每次登录保持一致；建议使用并安全保存小写 UUID v4，以兼容后续 PrivChat IM 接入 |
| `deviceType` | string | 可选，最多 20 字符 | `android`、`ios` 或 `harmonyos`，用于设备类型展示；微信登录未传时沿用 `platform` |

`deviceId` 不能只填 `android`、`ios`、`harmonyos`，也不要使用手机号或用户 ID；它是会话分组信息，不是身份凭证。不同安装实例使用不同值。用户卸载重装后若本机标识已丢失，应生成新值。若未传 `deviceId` 且服务端允许不限量登录，Casdoor 会生成内部标识，但不会在登录响应中返回，因此客户端无法用它维持固定设备分组。`deviceType` 不决定设备唯一性。

服务端通过 `mobileAuthApplications` 中该 Client ID 的 `maxActiveTokensPerDevice` 控制**同一用户、同一应用、同一 `deviceId`**允许保留的有效 Access Token 数量：`0` 为默认值，不限制；`1` 为同设备仅保留一个；也可设为 `2` 至 `20`。不同 `deviceId` 的设备可同时登录。超过限制时，较早的 Access Token 会失效；客户端应保存最新一次登录返回的 Token。启用大于 `0` 的限制要求 Casdoor 同时启用 Redis Access Token 记录，旧会话应在切换后重新登录或等旧 Access Token 过期。

## 4. 密码登录

`POST https://jarwin.aigjy.com/api/mobile/auth/login/password`

| JSON 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `clientId` | string | 是 | 上述 Client ID |
| `username` | string | 是 | `organization_hn` 下的已有账号 |
| `password` | string | 是 | 密码 |
| `deviceId`、`deviceType` | string | 见 3.1 节 | 安装实例标识及设备类型 |
| `captchaType`、`captchaToken`、`captchaId` | string | 按需 | 应用要求图形验证码时提供；Default 类型需挑战 ID `captchaId` |

```json
{"clientId":"b57b8f375cb55c5498423212be543d0f","username":"<用户名>","password":"<密码>","deviceId":"<安装实例 UUID v4>","deviceType":"android"}
```

成功返回第 2 节的 Token 响应。账号不存在或密码错误返回 HTTP 401、`INVALID_CREDENTIALS`；应用不允许登录返回 HTTP 403、`SIGNIN_NOT_ALLOWED` 或 `APPLICATION_NOT_ALLOWED`。需要图形验证时返回 HTTP 403、`CAPTCHA_REQUIRED`，客户端按认证中心已有验证码能力获取挑战后重试。只允许已有用户，接口不会自动注册。

## 5. 短信验证码

### 5.1 发送验证码

`POST https://jarwin.aigjy.com/api/mobile/auth/verification-code/send`

```json
{"clientId":"b57b8f375cb55c5498423212be543d0f","phone":"+8613800000000","countryCode":"CN"}
```

`clientId`、`phone` 必填；`countryCode` 是 ISO 地区代码，例如 `CN`，不是电话区号 `86`。传完整 E.164 国际号码时可以省略 `countryCode`。如果应用要求图形验证码，也传 `captchaType`、`captchaToken`；Default 类型再传 `captchaId`。响应：

```json
{"code":"OK","data":{"retryAfter":60}}
```

`retryAfter` 单位为秒，按返回值倒计时。为避免暴露账号存在性，未知、停用或不允许登录的手机号也可能返回受理成功，但不会发送短信。无短信服务商时可能返回 HTTP 503、`SMS_NOT_AVAILABLE`；短时间重复发送或受限时返回 HTTP 429。

### 5.2 验证码登录

`POST https://jarwin.aigjy.com/api/mobile/auth/login/verification-code`

```json
{"clientId":"b57b8f375cb55c5498423212be543d0f","phone":"+8613800000000","countryCode":"CN","code":"<短信验证码>","deviceId":"<安装实例 UUID v4>","deviceType":"ios"}
```

`clientId`、`phone`、`code` 必填，手机号规则同发送接口。成功返回第 2 节的 Token 响应。验证码一次性使用；错误、过期或账号不符合条件返回 HTTP 401、`INVALID_VERIFICATION_CODE`。当前环境已配置阿里云短信 Provider，测试账号也已绑定手机号；联调时需输入手机收到的一次性验证码。

## 6. 微信登录与首次绑定

### 6.1 微信登录

客户端通过**原生微信 SDK** 获取本次授权的一次性 `code`，然后请求：

`POST https://jarwin.aigjy.com/api/mobile/auth/login/wechat`

```json
{"clientId":"b57b8f375cb55c5498423212be543d0f","platform":"android","code":"<微信授权 code>","deviceId":"<安装实例 UUID v4>","deviceType":"android"}
```

`platform` 取值为 `android`、`ios` 或 `harmonyos`，必须与服务端配置的平台一致；`deviceId` 和 `deviceType` 按 3.1 节提供。不要提交 openid、unionid、微信 AppSecret 或自定义换码 URL。已绑定时返回第 2 节的 Token 响应。首次未绑定时返回 HTTP 409：

```json
{
  "code":"BIND_REQUIRED",
  "message":"Verify an existing account to link WeChat",
  "data":{"bindingTicket":"<一次性票据>","expiresIn":300}
}
```

### 6.2 首次绑定已有账号

收到 `BIND_REQUIRED` 后，客户端保存短期 `bindingTicket`，引导用户使用密码或短信验证码登录**已有账号**。在该次登录后的 5 分钟内请求：

`POST https://jarwin.aigjy.com/api/mobile/auth/wechat/bind`

```http
Authorization: Bearer <刚获得的 accessToken>
Content-Type: application/json
```

```json
{"bindingTicket":"<上一步的票据>"}
```

成功返回 `{"code":"OK","data":{"bound":true}}`。绑定后继续使用刚才密码或短信登录得到的 Token；下次微信登录可直接获得 Token。票据过期或已用返回 HTTP 409、`BIND_TICKET_EXPIRED`；登录时间超过 5 分钟返回 HTTP 401、`RECENT_LOGIN_REQUIRED`；身份已绑定到其他账号可能返回 HTTP 409、`BIND_CONFLICT`。当前环境未配置微信 Provider，需完成 SDK 和服务端配置后真机验收。

## 7. 查询、刷新与退出

### 7.1 查询当前用户

`GET https://jarwin.aigjy.com/api/mobile/auth/me`

```http
Authorization: Bearer <accessToken>
```

成功：

```json
{"code":"OK","data":{"id":"<用户 ID>","organization":"organization_hn","username":"<用户名>","displayName":"<显示名称>"}}
```

Token 无效、过期或会话撤销时返回 HTTP 401、`SESSION_EXPIRED`。此接口只接受该移动端接口体系签发的会话，不使用浏览器 Cookie。

### 7.2 刷新 Token

`POST https://jarwin.aigjy.com/api/mobile/auth/token/refresh`

```json
{"clientId":"b57b8f375cb55c5498423212be543d0f","refreshToken":"<当前 refreshToken>"}
```

不要求 Access Token。成功返回第 2 节格式的**新** Access Token 和 Refresh Token；客户端应一次性替换安全存储中的两者。单个会话的刷新请求要串行执行，旧 Refresh Token 不应重复提交。失败或会话失效时返回 HTTP 401、`SESSION_EXPIRED`，引导用户重新登录。移动端 Token 必须使用此接口刷新，不能调用旧 OAuth 刷新接口。

### 7.3 退出当前设备

`POST https://jarwin.aigjy.com/api/mobile/auth/logout`

```json
{"clientId":"b57b8f375cb55c5498423212be543d0f","refreshToken":"<当前 refreshToken>"}
```

成功返回 `{"code":"OK","data":{"loggedOut":true}}`。接口对已失效或不存在的会话凭据也按幂等退出处理。客户端随后清除本机保存的 Token。退出只针对该会话，不默认退出其他设备；服务端使用原会话保存的设备标识，无需请求体再传 `deviceId`。业务 API 若按第 8 节查询 Redis，有效记录删除后即可拒绝旧 Access Token；已建立的 IM 长连接仍须自行复核登录态或处理撤销事件。

## 8. Redis 登录态与业务系统校验

服务端启用 `mobileAccessRedisEnabled = true` 后，为这些移动端接口签发的每个有效 Access Token 写入 Redis；刷新时撤销旧记录并发布新记录，退出或撤销时删除对应记录。Web/OIDC 原有 Token 不会自动写入这个命名空间。业务系统使用独立的只读 Redis 连接，并保留自己的业务 Redis 连接。

业务系统收到 `Authorization: Bearer <accessToken>`，计算**完整 Token 字符串**的 SHA-256 小写十六进制摘要，读取 `casdoor:mobile:access:v1:<sha256(accessToken)>`。记录 JSON 包含 `userId`、`organization`、`clientId`、`scope`、`roles`、`permissions`、`deviceId`、`deviceType`、`sessionId`、`expiresAt`。只有 key 存在、记录字段符合预期且 `expiresAt` 未过期时才接受；Redis 不可用或记录缺失时拒绝请求。`openid profile` 不代表 IM 或其他业务权限，业务系统仍须按自己的用户映射和资源权限进行判断。不要把请求中另传的 `userId`、`deviceId` 当作可信身份信息。

`maxActiveTokensPerDevice` 的服务端配置示例（实际值由服务端按业务策略设置）：

```ini
mobileAccessRedisEnabled = true
mobileAuthApplications = {"b57b8f375cb55c5498423212be543d0f":{"scope":"openid profile","maxActiveTokensPerDevice":1}}
```

配置为 `1` 只是示例，不表示当前环境已经采用单 Token 策略。服务端还需配置 `redisEndpoint` 并完成 `mobile_session.device_id`、`mobile_session.device_type` 增量迁移，详见 [部署与校验契约](docs/mobile-redis-access.md)。当前仓库配置样例仍为 `mobileAccessRedisEnabled = false`，以实际部署配置为准。PrivChat 目前尚未实现直接读取上述 Redis 记录；移动端接入 PrivChat 前应先完成它的认证适配。

## 9. 错误码与客户端处理

| HTTP | `code` 示例 | 客户端处理 |
| --- | --- | --- |
| 400 | `INVALID_REQUEST`、`INVALID_PHONE`、`INVALID_PLATFORM` | 检查必填字段、手机号及平台值 |
| 400 | `INVALID_DEVICE` | 检查设备标识是否缺失或超长，以及设备类型长度 |
| 401 | `INVALID_CREDENTIALS`、`INVALID_VERIFICATION_CODE` | 提示凭证错误，不要自动重试 |
| 401 | `SESSION_EXPIRED` | 清理会话并重新登录；受保护业务请求最多串行刷新一次 |
| 401 | `RECENT_LOGIN_REQUIRED` | 重新完成密码或短信登录后绑定 |
| 403 | `APPLICATION_NOT_ALLOWED`、`SIGNIN_NOT_ALLOWED` | 核对 Client ID 与服务端应用配置 |
| 403 | `ACCOUNT_DISABLED`、`MFA_REQUIRED`、`PASSWORD_CHANGE_REQUIRED` | 引导用户走现有认证中心处理流程 |
| 403 | `CAPTCHA_REQUIRED` | 获取图形验证码挑战后重新提交 |
| 409 | `BIND_REQUIRED` | 保存票据，完成已有账号登录及绑定 |
| 409 | `BIND_CONFLICT`、`BIND_TICKET_EXPIRED` | 提示冲突或重新获取微信 code |
| 429 | `TOO_MANY_ATTEMPTS`、`SEND_NOT_ALLOWED` | 停止重复请求，稍后再试 |
| 502/503 | `WECHAT_NOT_AVAILABLE`、`SMS_NOT_AVAILABLE`、`SESSION_NOT_AVAILABLE` | 提示服务暂不可用，联系服务端 |

另外可能返回 HTTP 413 `REQUEST_TOO_LARGE`、415 `INVALID_CONTENT_TYPE`、500 `INTERNAL_ERROR`。不要向用户展示原始英文 `message`；由客户端按 `code` 映射文案。

## 10. 推荐联调顺序

1. 生成并保存安装实例的 UUID v4；用 `clientId`、`deviceId`、`deviceType` 和 `organization_hn` 下的联调账号执行密码登录，确认得到两种 Token。测试账号密码由服务端负责人单独提供，不写入应用代码或接口文档。
2. 带 Access Token 调用 `me`，核对 `user.id`、组织和用户名。
3. 用 Refresh Token 调用 `token/refresh`，保存新的两个 Token；再次调用 `me`。若业务端已接入 Redis 校验，还应确认旧 Access Token 不再被接受、新 Token 可用。
4. 用最新 Refresh Token 调用 `logout`，清除本机 Token。
5. 在移动端输入短信 code 完成验证码登录联调；微信 Provider 和三端 SDK 配好后联调已绑定登录、首次绑定及真机回调。

客户端统一维护一套会话状态。启动后从安全存储恢复 Token；受保护业务请求遇到会话失效时串行刷新并只重试一次。刷新失败则清空本机会话并展示登录页。网页 SSO 仍走 Casdoor 标准 OAuth/OIDC，与这些 JSON 接口分开。
