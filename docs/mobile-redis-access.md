# 移动端 Redis Access Token 校验

本方案只覆盖 `/api/mobile/auth/*` 签发的移动端 Access Token。认证中心继续在数据库中保存 Token、Refresh Token 和 `mobile_session`；业务系统只读 Redis 中的 Access Token 有效记录。Web/OIDC 原有 Token 不会自动写入此命名空间。

## 部署顺序

1. 在关闭数据库自动同步的环境，先执行 [增量迁移](migrations/mobile-device-postgres.sql)，为 `mobile_session` 增加 `device_id` 和 `device_type`。不要重新执行旧版全量建表脚本。
2. 所有 Casdoor 实例使用同一个单节点或主从高可用的 Redis 服务入口，启用持久化和可用性监控。当前实现的按设备原子保留规则不支持 Redis Cluster 多地址配置；业务系统使用只读 Redis 账号，仅允许读取 `casdoor:mobile:access:v1:*`。
3. 设置 `mobileAccessRedisEnabled = true` 并重启全部 Casdoor 实例。Redis 连接失败时实例拒绝启动；运行时写入失败会拒绝本次 Token 签发。
4. 旧版本已颁发的移动端 Token 没有 Redis 记录；切换到 Redis 鉴权的业务系统前，应安排旧会话重新登录，或等待旧 Access Token 全部过期。不要把缺失的 Redis key 当作有效 Token。

`mobileAuthApplications` 每个 Client ID 可以增加 `maxActiveTokensPerDevice`：

```ini
mobileAuthApplications = {"YOUR_CLIENT_ID":{"scope":"openid profile","maxActiveTokensPerDevice":0}}
```

`0` 是默认值，允许同一设备保留多个有效 Access Token；`1` 表示同一用户、应用、设备只保留一个；可设置 `2` 至 `20`。多台设备可同时登录。设置大于零时客户端登录必须传 `deviceId`，且 Redis 镜像必须启用。`deviceId` 是由客户端稳定保存的安装实例标识，不能只用 `android` 或 `ios`；它是会话分组信息，不能作为可信身份凭证。`deviceType` 可填 `web`、`android`、`ios`、`harmonyos` 等展示值。刷新和退出通过原会话继承设备信息，不应变更设备标识。

默认不限数量时只保存每个有效 Access Token 的 key，不创建设备索引。运行中从 `0` 改为有限数量时，旧会话没有设备索引；应让旧 Access Token 过期或重新登录后再依赖新限制。

## 业务系统校验契约

收到 `Authorization: Bearer <accessToken>` 后，业务系统计算完整 Access Token 字符串的 SHA-256 小写十六进制摘要，再读取：

```text
GET casdoor:mobile:access:v1:<sha256(accessToken)>
```

值为 JSON，例如：

```json
{
  "userId": "stable-casdoor-user-id",
  "organization": "organization_hn",
  "clientId": "YOUR_CLIENT_ID",
  "scope": "openid profile",
  "roles": ["member"],
  "permissions": ["read-profile"],
  "deviceId": "installation-identifier",
  "deviceType": "android",
  "sessionId": "casdoor-mobile-session-id",
  "expiresAt": 1800000000
}
```

只有 key 存在、JSON 可解析、`expiresAt` 晚于当前时间，并且 `organization`、`clientId`、`scope`、`roles`、`permissions` 符合该业务 API 的预期时，才接受请求。`roles` 和 `permissions` 是签发或刷新时的 Casdoor 权限快照；权限修改后若要求立刻生效，应撤销该用户已签发的 Token。业务自己的菜单、角色和资源权限仍由业务系统判定；`openid profile` 不代表所有业务操作都被授权。不要信任客户端另外传来的 `userId` 或 `deviceId`。Redis 不可用、key 缺失或字段异常时拒绝请求。业务系统不要访问 `casdoor:mobile:device:v1:*` 管理索引，不要写入或续期认证记录。

认证中心签发时在数据库创建 Token 和会话，再发布 Redis 记录，TTL 为 Access Token 剩余有效时间。刷新时删除旧记录、发布新记录；退出、按用户或应用撤销时删除对应记录。限流窗口在启用本功能后也改用 Redis，继续保持原有的应用/IP/接口与手机号窗口规则。Redis 是在线鉴权记录，数据库仍是 Refresh Token 轮换和账号资料的来源。若 Redis 数据被清空，已有 Access Token 需要重新登录才能在业务系统通过校验。

回滚时先让业务系统停止依赖 Redis key，再关闭 `mobileAccessRedisEnabled`。不要在业务系统仍依赖 Redis 鉴权时单独关闭认证中心的 Redis 发布。

部署前核对 Redis 内存容量、活动 Token 数量、TTL、业务系统读连接数、实例间时钟和数据库连接池。此改造没有给出并发承诺，容量以真实峰值下的观测结果确定。
