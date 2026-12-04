# 移动端对接 Privchat 与 Casdoor

更新日期：2026-12-04。适用 Android、iOS，以及使用同一移动端直登接口的客户端。

本文对应 Privchat `CASDOOR_REDIS` 认证模式，按当前本地源码整理。服务端必须部署包含该模式的新镜像、完成迁移并启用配置；本文不代表线上链路已完成真机验收。

## 1. 接入地址

| 用途 | 地址 | 说明 |
| --- | --- | --- |
| Casdoor 认证中心 | `https://jarwin.aigjy.com` | 登录、刷新、退出、个人信息 |
| Privchat IM WebSocket | `wss://im.aigjy.com/gate` | 首期推荐的 IM 入口 |
| Privchat 文件 API 前缀 | `https://im.aigjy.com/api/app/files` | 上传及分片接口 |
| 可选 TLS/TCP | `im.aigjy.com:9001` | 需另行开放 TCP 并配置网关证书 |
| 可选 QUIC | `im.aigjy.com:9001` | 需另行开放 UDP 并配置网关证书 |

认证中心地址已调整为 **`jarwin.aigjy.com`**；IM 入口仍为 **`im.aigjy.com`**。客户端分别配置这两个地址。

当前应用参数：

```text
组织：organization_hn
应用名称：app-mobile
Client ID：b57b8f375cb55c5498423212be543d0f
```

Client ID 可以放在客户端配置中。Client Secret、服务端 Service Key、Redis 连接密码不下发到客户端。

## 2. 整体流程

```mermaid
sequenceDiagram
    participant App as 移动端
    participant Auth as Casdoor
    participant Redis as Casdoor认证Redis
    participant IM as Privchat
    App->>Auth: 移动端登录接口 + deviceId
    Auth->>Redis: 写入Access Token哈希对应的有效记录
    Auth-->>App: accessToken + refreshToken
    App->>IM: WSS连接并发送AuthorizationRequest
    IM->>Redis: 查询Token有效记录
    IM->>IM: 校验应用、设备、用户状态并映射IM用户
    IM-->>App: AuthorizationResponse
    App->>App: 准备本地数据及同步状态
    App->>IM: sync/session_ready
    IM-->>App: 开启补差和实时消息推送
```

此流程不使用授权码回调，不调用 `/api/service/auth/oidc/exchange`，也不让客户端直接访问 Redis。只有 Casdoor 移动端接口签发且存在对应 Redis 记录的 Access Token 才适用；普通 Web/OIDC Token 不能自动替代。

## 3. 设备 ID

客户端首次安装运行时生成一个 UUID v4，使用小写、带连字符的标准形式并持久保存，例如：

```text
550e8400-e29b-41d4-a716-446655440000
```

- Casdoor 登录的 `deviceId` 与 Privchat 授权的 `device_info.device_id` 必须完全一致。
- 不要每次启动、刷新或重连都重新生成；不要使用用户名、手机号或 `android`/`ios` 代替。
- 清除应用数据或重装后按新的安装实例处理。
- `deviceType` 填 `android` 或 `ios`；它与设备唯一 ID 是不同字段。
- 即使 Casdoor 允许省略 `deviceId`，本对接流程也必须显式传入，避免其自动生成的格式与 IM 要求不一致。

## 4. Casdoor 登录接口

POST 请求使用 HTTPS 和 `Content-Type: application/json`。请求字段为 camelCase，未知字段会被拒绝。成功结构为 `{"code":"OK","data":...}`，失败结构为 `{"code":"错误码","message":"说明"}`；应同时处理 HTTP 状态和业务 `code`。

### 4.1 密码登录

```http
POST https://jarwin.aigjy.com/api/mobile/auth/login/password
Content-Type: application/json
```

```json
{
  "clientId": "b57b8f375cb55c5498423212be543d0f",
  "username": "alice",
  "password": "<用户输入的密码>",
  "deviceId": "550e8400-e29b-41d4-a716-446655440000",
  "deviceType": "android"
}
```

如应用启用图形验证码，按其规则补充 `captchaType`、`captchaToken`；Default 类型还需 `captchaId`。不要把 Client Secret 加入请求。

### 4.2 短信验证码登录

先请求发送：

```http
POST https://jarwin.aigjy.com/api/mobile/auth/verification-code/send
Content-Type: application/json
```

```json
{
  "clientId": "b57b8f375cb55c5498423212be543d0f",
  "phone": "+8613800000000",
  "countryCode": "CN"
}
```

再提交验证码：

```http
POST https://jarwin.aigjy.com/api/mobile/auth/login/verification-code
Content-Type: application/json
```

```json
{
  "clientId": "b57b8f375cb55c5498423212be543d0f",
  "phone": "+8613800000000",
  "countryCode": "CN",
  "code": "<用户收到的验证码>",
  "deviceId": "550e8400-e29b-41d4-a716-446655440000",
  "deviceType": "android"
}
```

`countryCode` 是地区代码 `CN`，不是电话区号 `86`。遵守发送响应的 `retryAfter`。短信能力需 Casdoor 已配置短信提供商；接口受理不代表短信一定发送，也不会自动注册新手机号。

### 4.3 登录响应

响应结构示例，有效期以实际返回为准：

```json
{
  "code": "OK",
  "data": {
    "accessToken": "<access-token>",
    "refreshToken": "<refresh-token>",
    "tokenType": "Bearer",
    "expiresIn": 3600,
    "user": {
      "id": "<Casdoor字符串用户ID>",
      "organization": "organization_hn",
      "username": "alice",
      "displayName": "Alice"
    }
  }
}
```

Access Token 用于 IM 授权；Refresh Token 只用于 Casdoor 刷新和退出。凭据使用平台安全存储，刷新时原子替换整对 Token。

**Casdoor `user.id` 是字符串身份，不能直接当作 Privchat 数字用户 ID。** IM 用户 ID 由授权响应返回，聊天、群组等业务使用该值。跨语言处理 `u64` 时避免转换为会丢失精度的浮点数。

### 4.4 获取当前用户

```http
GET https://jarwin.aigjy.com/api/mobile/auth/me
Authorization: Bearer <accessToken>
```

### 4.5 可选微信登录

客户端调用微信原生 SDK，取得本次授权的 code 后提交：

```http
POST https://jarwin.aigjy.com/api/mobile/auth/login/wechat
Content-Type: application/json
```

```json
{
  "clientId": "b57b8f375cb55c5498423212be543d0f",
  "platform": "android",
  "code": "<微信SDK返回的code>",
  "deviceId": "550e8400-e29b-41d4-a716-446655440000",
  "deviceType": "android"
}
```

仅在服务端已配置相应微信移动应用和 Provider 后使用。返回 `BIND_REQUIRED` 时，先通过密码/短信登录已有账号，再携带该 Access Token 调用 `/api/mobile/auth/wechat/bind`，JSON 为 `{"bindingTicket":"<票据>"}`。详见同目录的 [移动端认证接口说明](mobile-auth.md)。

## 5. 连接 IM

### 5.1 传输与编码

默认入口：

```text
wss://im.aigjy.com/gate
```

使用与部署版本匹配的 Privchat SDK/`privchat-protocol` 和 msgtrans 传输封装。当前授权消息使用 FlatBuffers 编码，并经传输层封装；不要把下面的字段说明直接序列化为 JSON 发到 WebSocket，也不要仅把 Token 放在 WebSocket URL 或握手头中就认为完成授权。

若无现成 Android/iOS 适配，需实现或复用协议编解码、消息封装、请求响应关联及重连机制。本文不假设某个尚未确认的 SDK 方法名。

### 5.2 授权请求

连接成功后，发送协议消息 `AuthorizationRequest`。关键字段：

| 字段 | 填写方式 |
| --- | --- |
| `auth_type` | 使用协议构造器的 `AuthType::JWT` 默认类型；此实例实际按 Redis 记录校验 |
| `auth_token` | Casdoor 移动端 `accessToken` 原文，不加 `Bearer ` 前缀 |
| `protocol_version` | 由匹配版本的协议库填充，不自行猜测常量 |
| `client_info` | 客户端类型、版本、操作系统等 |
| `device_info.device_id` | 与 Casdoor 登录一致的 UUID v4 |
| `device_info.device_type` | 协议枚举 Android 或 IOS |
| `device_info.app_id` | `android` 或 `ios`，不是 Casdoor Client ID |
| `device_info.device_name` | 设备展示名 |
| `properties` | 无扩展需求时为空 |

字段赋值示意（伪代码，不是线上报文）：

```text
request = AuthorizationRequest 的默认构造器
request.auth_token = storedAccessToken
request.device_info.device_id = persistentDeviceId
request.device_info.device_type = 当前平台对应枚举
request.device_info.app_id = "android" 或 "ios"
request.device_info.device_name = 设备展示名
request.client_info = 当前客户端版本和系统信息
通过 SDK/协议编码发送 request
```

### 5.3 授权响应与 READY

解析 `AuthorizationResponse`：

- `success=false`：读取 `error_code`、`error_message`，不要进入消息收发状态。
- `success=true`：保存 `user_id`、`session_id`、`connection_id`，按 `heartbeat_interval` 维护协议心跳。
- 心跳使用 SDK/协议规定的消息，不以任意文本或仅 WebSocket Ping 代替应用协议心跳。

**授权成功后还有 READY 步骤。** 当前服务端此时不会立刻推送离线和实时消息：

1. 完成本地用户数据、频道列表及同步游标等 bootstrap 准备。
2. 在已授权的连接上调用 RPC `sync/session_ready`，请求体为 `{}`。
3. 成功后开启补差与实时推送。该 RPC 幂等，每次重连授权后都需完成对应准备流程。

RPC 的 `{}` 是协议承载的业务请求体，并不是直接发送到 WebSocket 的裸 JSON。

## 6. 刷新、退出与重连

### 6.1 刷新 Token

```http
POST https://jarwin.aigjy.com/api/mobile/auth/token/refresh
Content-Type: application/json
```

```json
{
  "clientId": "b57b8f375cb55c5498423212be543d0f",
  "refreshToken": "<当前refreshToken>"
}
```

刷新继承原会话的设备信息。只允许一个刷新任务执行，其他业务等待其结果，不要并发消费同一个 Refresh Token。

刷新成功后：

1. 原子保存新的 Access Token 和 Refresh Token。
2. 关闭旧 IM 连接。
3. 使用原 deviceId、新 Access Token 重新授权并完成 READY。
4. 后续需要 Bearer 的接口改用新 Token。

不要假定旧 Access Token 在刷新后仍可使用。刷新失败且服务端明确返回会话失效时，转入重新登录；请求结果不确定时，不无限重试旧 Refresh Token。

### 6.2 退出登录

```http
POST https://jarwin.aigjy.com/api/mobile/auth/logout
Content-Type: application/json
```

```json
{
  "clientId": "b57b8f375cb55c5498423212be543d0f",
  "refreshToken": "<当前refreshToken>"
}
```

退出时主动关闭 IM、停止自动重连并清理本地凭据。仅本地清理不能代替服务端撤销；断网退出时不得把服务端撤销状态标为已确认成功。

### 6.3 自动重连

- 普通网络断开：采用带随机抖动、设有上限的退避重连，重新执行授权和 READY。
- Token 过期：串行刷新后再重连。
- 已退出、账号禁用、设备被撤销：停止盲目重连，提示重新登录或联系管理员。
- 服务暂不可用：展示连接中断状态，避免快速循环登录或刷新。

Privchat 当前配置每 30 秒启动一次长连接复核；Redis、数据库和批处理耗时会增加延迟，不能承诺退出后精确 30 秒内断开。客户端主动退出仍应立即关闭连接。

## 7. 文件上传：单独的上传凭据

**当前 `/api/app/files/*` 上传路由使用 `X-Upload-Token`。仅传 Casdoor Bearer Token 不够，不能把 Access Token 填到 `X-Upload-Token` 中。**

常规步骤：

1. 先完成 IM 授权。
2. 通过已授权 RPC `file/request_upload_token` 申请上传许可，字段使用匹配版本协议库的 `FileRequestUploadTokenRequest`。
3. 按返回的上传模式、地址和凭据调用文件接口；文件摘要、大小、类型及加密元数据按附件协议生成。
4. 通过返回的文件引用发送消息，不拼接本地服务器文件路径。

| 接口 | 方法 | 用途 |
| --- | --- | --- |
| `/api/app/files/upload` | POST | 整文件上传，multipart 的文件字段名为 `file` |
| `/api/app/files/chunk` | PUT | 分片数据上传 |
| `/api/app/files/status` | GET | 查询分片上传状态 |
| `/api/app/files/complete` | POST | 完成分片上传 |
| `/api/app/files/abort` | POST | 取消分片上传 |
| `/api/app/files/part-url` | POST | 适用模式下申请对象存储分片预签名地址 |

整文件请求头示意：

```http
POST https://im.aigjy.com/api/app/files/upload
X-Upload-Token: <file/request_upload_token返回的上传凭据>
Content-Type: multipart/form-data; boundary=<由HTTP库生成>
```

不要手写 multipart boundary。大文件和分片请求字段使用项目附件协议；分片上传凭据与整文件上传凭据不可随意互换。上传模式为对象存储直传时，使用返回的预签名 URL，不强制改成 Nginx 地址。

此前沟通中的“文件接口带 Bearer 即可”过于宽泛，以这里核对后的路由要求为准。Casdoor `/me` 使用 Bearer；Privchat 上传接口使用上传许可凭据。

## 8. 常见问题

| 现象 | 排查方向 |
| --- | --- |
| HTTPS/WSS 证书错误 | 检查证书是否覆盖 `im.aigjy.com`，证书链是否完整 |
| 访问 `https://im.aigjy.com/` 返回 404 | 当前 Nginx 根路径默认就是 404，不代表 IM 故障 |
| `/gate` 返回 502 | 检查 Nginx 到 `192.168.1.77:9080` 的连通性及进程监听 |
| WebSocket 已连接但无法收消息 | 检查授权响应及 `sync/session_ready` 是否成功 |
| Casdoor 登录成功，IM 授权失败 | 检查服务端模式、Redis记录、组织/Client ID、设备ID、目录同步及迁移状态 |
| 刷新后旧连接被断开 | 换用新 Access Token 重连并完成 READY |
| 上传提示缺少 `X-Upload-Token` | 先通过已授权 RPC 申请上传许可 |
| `CAPTCHA_REQUIRED` | 完成应用要求的验证码流程 |
| `MFA_REQUIRED` / `PASSWORD_CHANGE_REQUIRED` | 先完成认证中心要求的补充流程 |
| `APPLICATION_NOT_ALLOWED` | 检查应用是否加入 Casdoor 移动端应用配置 |
| `SESSION_EXPIRED` | 清理失效会话并重新登录 |

## 9. 服务端上线前确认

- Casdoor 已启用移动端应用、对应登录方式和 `mobileAccessRedisEnabled=true`。
- Privchat 新镜像已完成编译和部署，模式为 `CASDOOR_REDIS`；迁移 008 已执行。
- 独立认证 Redis 连接指向 Casdoor 使用的同一个 Redis 数据库；IM 业务 Redis 配置独立保留。
- 原 Casdoor 目录同步保持运行，组织为 `organization_hn`。
- Nginx 原样转发 `/gate` 到 `192.168.1.77:9080`，`/api/app/files/` 到 `192.168.1.77:9083`。
- Privchat `[file].server_api_base_url` 为 `https://im.aigjy.com/api/app`；检查环境变量是否覆盖它。
- Android/iOS 使用可信证书建立 WSS；启用原生 TCP/QUIC 时另行配置证书及客户端 pins。

## 10. 功能联调顺序

1. 两端分别生成并保存 deviceId，完成已有账号的密码登录。
2. 获取 `/me`，建立 WSS，完成授权、bootstrap、READY。
3. 验证两个账号收发消息及断网后的消息同步。
4. 申请上传许可并完成文件上传和文件消息收发。
5. 刷新 Token，确认新 Token 可重连，旧会话按约定失效。
6. 退出登录，确认客户端停止重连、服务端结束对应会话。
7. 在约定测试账号上验证账号禁用、恢复和重新登录的业务流程。

本清单是交付后的功能验收步骤，不表示这些步骤已在当前线上环境执行。

## 11. 源码依据

- Casdoor：`form/mobile_auth.go`、`controllers/mobile_auth.go`、`object/mobile_auth.go`、`docs/mobile-auth.md`、`docs/mobile-redis-access.md`。
- Privchat：`src/auth/casdoor_redis.rs`、`src/handler/connect_message_handler.rs`、`src/rpc/sync/mod.rs`、`src/http/routes/upload.rs`、`src/rpc/file/request_upload_token.rs`。
- 协议：`privchat-protocol/src/protocol/auth.rs`、`privchat-protocol/src/rpc/sync.rs`。

客户端与服务端升级时，应核对上述协议及附件字段的版本，不按旧文档猜测编码格式。
