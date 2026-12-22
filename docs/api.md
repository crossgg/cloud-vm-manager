# HTTP API 文档

本文档基于后端路由定义整理（见 [internal/server/routes.go](../internal/server/routes.go) 与 [internal/auth/auth.go](../internal/auth/auth.go)）。

## 认证与安全要求

- **首次初始化门禁**：当 `config.conf` 中尚未配置有效的 bcrypt `password_hash` 时（`setup_required=true`），除 `/api/auth` 与 `/api/setup` 外的全部 `/api/*` 接口均返回 `401`，需先完成首次管理员密码设置。
- 当 `auth.enabled=true` 时，除 `/api/auth`、`/api/login`、`/api/logout` 及登录页静态资源外，其余 `/api/*` 接口（含 WebSocket `/api/ws/*`）均需携带有效的 `vm_manager_session` 会话 Cookie 才可访问。
- 开启认证或待初始化期间，所有非只读方法（`POST` / `PUT` / `PATCH` / `DELETE`）及 WebSocket 握手均会校验同源请求头（`Origin` / `Referer` 与 `Host` / `X-Forwarded-Proto`）。通过 Nginx / 宝塔等反向代理部署时，请务必透传 `Host` 与 `X-Forwarded-Proto`。
- 所有响应均带 `Cache-Control: no-store`，敏感字段（如密码、SSH 私钥、Cloudflare Token、代理密码）不会在列表接口明文返回。

---

## 1. 认证与概览

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/auth` | 查询初始化状态（`setup_required` / `configured`）、认证开关与登录状态 |
| POST | `/api/setup` | 首次部署初始化管理员用户名与密码（至少 4 个非空字符、二次确认；已初始化后返回 `409`） |
| POST | `/api/login` | 登录（触发连续失败限速保护） |
| POST | `/api/logout` | 退出登录并清除会话 Cookie |
| GET | `/api/overview` | 获取运行概览统计（基于后端持久化缓存） |

## 2. 配置、系统设置与在线更新

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/config/status` | 查询配置文件路径及加载状态 |
| POST | `/api/config/reload` | 手动热重载配置文件 |
| POST | `/api/config/upload-key` | 上传云厂商密钥文件至 `config/keys/` |
| GET | `/api/settings/auth` | 查询登录认证配置状态 |
| POST | `/api/settings/auth` | 修改并热重载登录认证配置（自动 bcrypt 加密；支持 `confirm_password` 校验；关闭认证时保留原密码哈希） |
| GET | `/api/settings/ssh` | 查询 WebSSH 目标安全策略（`allow_custom_targets` / `allow_private_targets`） |
| POST | `/api/settings/ssh` | 更新 WebSSH 目标安全策略（开启认证时放宽权限需校验 `current_password`） |
| POST | `/api/settings/update` | 保存更新下载加速源 |
| GET | `/api/update/status` | 检查 GitHub Release 最新版本与更新说明 |
| POST | `/api/update/apply` | 下载对应平台压缩包、校验并应用更新重启 |
| POST | `/api/update/reset` | 重置更新状态并回退到内置版本 |

## 3. 云账号与代理池管理

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/accounts` | 获取已配置的云账号列表 |
| GET | `/api/accounts/:provider/:account` | 获取指定云账号详情（供编辑回显） |
| POST | `/api/accounts` | 新增或更新云账号并自动写入配置与热重载 |
| DELETE | `/api/accounts/:provider/:account` | 删除指定云账号 |
| GET | `/api/proxies` | 获取代理池列表与账号代理绑定 |
| POST | `/api/proxies` | 添加单条代理 |
| POST | `/api/proxies/import` | 逐行批量导入 HTTP / HTTPS / SOCKS5 代理 |
| PUT | `/api/proxies/:id` | 修改代理地址或备注 |
| DELETE | `/api/proxies/:id` | 删除代理 |
| POST | `/api/proxies/:id/test` | 测试代理连通性 |
| PUT | `/api/proxy-bindings` | 新增或更新账号的主代理 / Fallback 代理绑定 |
| DELETE | `/api/proxy-bindings` | 删除账号代理绑定（Query：`provider`、`account`） |

## 4. 通用实例操作（Azure / GCP / OCI）

> 实例标识 `:name` 说明：Azure 为 VM 名称；GCP 为 `zone|instance-name`；OCI 为 Instance OCID。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/vms` | 加载指定账号下的虚拟机列表（Query：`provider`、`account`） |
| GET | `/api/vm/:provider/:account/:name` | 获取单台虚拟机详情 |
| GET | `/api/refresh/:provider/:account/:name` | 实时刷新单台虚拟机详情 |
| POST | `/api/vm/:provider/:account/:name/start` | 实例开机 |
| POST | `/api/vm/:provider/:account/:name/stop` | 实例关机 |
| POST | `/api/vm/:provider/:account/:name/restart` | 实例重启 |
| POST | `/api/vm/:provider/:account/:name/change-ip` | 更换实例公网 IP（支持按选项同步更新 DNS） |
| POST | `/api/vm/:provider/:account/:name/update-dns` | 使用当前公网 IP 手动更新已绑定 DNS |

## 5. 集中式 IP 管理与 OCI 实例编辑、安全规则

> `/api/vm/:provider/:account/:name/ips*` 接口已支持跨云厂商（`oci` / `azure` / `gcp`）集中式 IPv4 / IPv6 管理。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/vm/:provider/:account/:name/edit-options` | 获取 OCI 实例可选规格与 OCPU/内存约束范围 |
| POST | `/api/vm/:provider/:account/:name/edit` | 保存 OCI 实例名称或规格/配置修改 |
| POST | `/api/vm/:provider/:account/:name/terminate` | 删除 OCI 实例（支持 `preserveBootVolume` 参数） |
| GET | `/api/vm/:provider/:account/:name/security-lists` | 获取实例主 VNIC 关联的安全列表 |
| POST | `/api/vm/:provider/:account/:name/security-lists/:listID/rules` | 保存安全列表入站/出站规则 |
| GET | `/api/vm/:provider/:account/:name/network-security-groups` | 获取实例主 VNIC 关联及可用的网络安全组 (NSG) |
| POST | `/api/vm/:provider/:account/:name/network-security-groups` | 新建并关联网络安全组 |
| POST | `/api/vm/:provider/:account/:name/network-security-groups/attach` | 为实例关联已有网络安全组 |
| POST | `/api/vm/:provider/:account/:name/network-security-groups/:groupID/detach` | 解绑实例上的指定网络安全组 |
| POST | `/api/vm/:provider/:account/:name/network-security-groups/:groupID/rules` | 保存网络安全组规则 |
| GET | `/api/vm/:provider/:account/:name/ips` | 获取 VNIC 下所有 IPv4/IPv6、保留 IP 与子网 IPv6 就绪状态 |
| POST | `/api/vm/:provider/:account/:name/ips/change-ipv4` | 更换指定私有 IP 的公网 IPv4 |
| POST | `/api/vm/:provider/:account/:name/ips/attach-ipv4` | 附加辅助私有 IP / 临时公网 IPv4 |
| POST | `/api/vm/:provider/:account/:name/ips/delete-ipv4` | 删除辅助私有 IP 或解绑/释放公网 IPv4 |
| POST | `/api/vm/:provider/:account/:name/ips/attach-reserved` | 为私有 IP 分配或绑定保留公网 IPv4 |
| POST | `/api/vm/:provider/:account/:name/ips/attach-ipv6` | 为 VNIC 分配 IPv6 地址（`/80`–`/128`） |
| POST | `/api/vm/:provider/:account/:name/ips/change-ipv6` | 先删再建更换 `/128` IPv6 地址 |
| POST | `/api/vm/:provider/:account/:name/ips/delete-ipv6` | 移除指定 IPv6 地址 |
| POST | `/api/vm/:provider/:account/:name/ips/enable-ipv6` | 一键为 VCN/子网启用 IPv6 并按需补充路由与出站规则 |

## 6. OCI 创建实例、抢购任务与流量监控

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/oci/:account/create-options` | 获取可用域、Shape 列表、VCN/子网/NSG 选项 |
| GET | `/api/oci/:account/create-images` | 根据 Shape 获取兼容系统镜像列表 |
| POST | `/api/oci/:account/default-network` | 一键创建默认 VCN、公有子网、IGW（可选启用 IPv6） |
| POST | `/api/oci/:account/launch-instance` | 单次立即发起 OCI 实例创建 |
| GET | `/api/oci/create-tasks` | 获取持久化抢购任务列表 |
| POST | `/api/oci/create-tasks` | 新建后台自动抢购任务 |
| PUT | `/api/oci/create-tasks/:taskID` | 修改抢购任务配置 |
| DELETE | `/api/oci/create-tasks/:taskID` | 删除抢购任务 |
| POST | `/api/oci/create-tasks/:taskID/start` | 启动或恢复抢购任务 |
| POST | `/api/oci/create-tasks/:taskID/stop` | 手动停止抢购任务 |
| GET | `/api/oci/:account/data-transfer` | 手动查询 OCI 当月 VCN 数据传输用量 |
| GET | `/api/oci/:account/data-transfer/config` | 查询 OCI 数据传输监控配置 |
| POST | `/api/oci/:account/data-transfer/config` | 保存 OCI 数据传输监控配置 |
| POST | `/api/oci/:account/data-transfer/start` | 启动 OCI 数据传输周期监控 |
| POST | `/api/oci/:account/data-transfer/stop` | 停止 OCI 数据传输周期监控 |
| GET | `/api/oci/:account/data-transfer/status` | 查询 OCI 数据传输监控运行状态 |
| GET | `/api/oci/:account/resources` | 扫描 OCI 账号闲置资源 |
| POST | `/api/oci/:account/resources/cleanup` | 清理选中的 OCI 闲置资源 |

## 7. OCI 控制台：概览、IAM 与对象存储

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/oci/:account/overview` | 获取 Tenancy 信息、当月开销及 Limits 配额 |
| GET | `/api/oci/:account/iam` | 查询 IAM 用户、用户组、成员关系与可用区间 |
| POST | `/api/oci/:account/iam/users` | 创建 IAM 用户 |
| DELETE | `/api/oci/:account/iam/users/:userID` | 删除 IAM 用户 |
| POST | `/api/oci/:account/iam/users/:userID/password` | 重置用户控制台一次性密码 |
| GET | `/api/oci/:account/iam/users/:userID/api-keys` | 查看用户已绑定的 API Key 列表 |
| POST | `/api/oci/:account/iam/users/:userID/api-keys` | 为用户上传 API 公钥 |
| DELETE | `/api/oci/:account/iam/users/:userID/api-keys/:fingerprint` | 删除用户 API Key |
| POST | `/api/oci/:account/iam/groups` | 创建 IAM 用户组 |
| DELETE | `/api/oci/:account/iam/groups/:groupID` | 删除 IAM 用户组 |
| POST | `/api/oci/:account/iam/memberships` | 将用户添加到用户组 |
| DELETE | `/api/oci/:account/iam/memberships/:membershipID` | 移除用户组成员关系 |
| GET | `/api/oci/:account/iam/policies` | 按区间列出 IAM Policy |
| POST | `/api/oci/:account/iam/policies` | 创建 IAM Policy |
| PUT | `/api/oci/:account/iam/policies/:policyID` | 更新 IAM Policy 语句或描述 |
| DELETE | `/api/oci/:account/iam/policies/:policyID` | 删除 IAM Policy |
| GET | `/api/oci/:account/os/buckets` | 获取对象存储 Bucket 列表 |
| POST | `/api/oci/:account/os/buckets` | 创建 Bucket |
| DELETE | `/api/oci/:account/os/buckets/:bucket` | 删除 Bucket |
| GET | `/api/oci/:account/os/buckets/:bucket/objects` | 列出对象/目录（支持 `?includeBucket=1` 获取当前 Bucket 统计） |
| POST | `/api/oci/:account/os/buckets/:bucket/folder` | 在 Bucket 中新建文件夹占位对象 |
| POST | `/api/oci/:account/os/buckets/:bucket/upload` | 上传文件到 Bucket |
| GET | `/api/oci/:account/os/buckets/:bucket/download` | 下载 Bucket 中的对象 |
| DELETE | `/api/oci/:account/os/buckets/:bucket/objects` | 删除对象 |
| POST | `/api/oci/:account/os/buckets/:bucket/par` | 创建对象预认证访问链接 (PAR) |
| GET | `/api/vm/:provider/:account/:name/boot-volume` | 获取指定 OCI 实例的启动盘及同可用域可附加启动盘 |
| GET | `/api/oci/:account/boot-volumes` | 列出 OCI 账号全部启动盘及实例挂载信息 |
| PUT | `/api/oci/:account/boot-volumes/:bootVolumeID` | 调整启动盘大小 (`sizeInGBs`) 或性能单元 (`vpusPerGB`) |
| DELETE | `/api/oci/:account/boot-volumes/:bootVolumeID` | 删除已卸载的启动盘 |
| POST | `/api/oci/:account/boot-volumes/:bootVolumeID/attach` | 将未挂载的启动盘附加到指定实例 |
| POST | `/api/oci/:account/boot-volume-attachments/:attachmentID/detach` | 从已停止实例卸载启动盘 |

## 8. 账号级防火墙管理（OCI / GCP / Azure）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/oci/:account/security-lists` | 获取 OCI 账号下所有安全列表 |
| PUT | `/api/oci/:account/security-lists/:listID/rules` | 保存 OCI 安全列表规则 |
| GET | `/api/oci/:account/network-security-groups` | 获取 OCI 账号下所有网络安全组 |
| PUT | `/api/oci/:account/network-security-groups/:groupID` | 重命名 OCI 网络安全组 |
| DELETE | `/api/oci/:account/network-security-groups/:groupID` | 删除 OCI 网络安全组 |
| PUT | `/api/oci/:account/network-security-groups/:groupID/rules` | 保存 OCI 网络安全组规则 |
| GET | `/api/oci/:account/route-tables` | 获取 OCI 账号下所有路由表及可用网关实体 |
| PUT | `/api/oci/:account/route-tables/:routeTableID/rules` | 保存 OCI 路由表规则 |
| GET | `/api/gcp/:account/firewalls` | 获取 GCP VPC 防火墙规则列表 |
| POST | `/api/gcp/:account/firewalls` | 创建 GCP 防火墙规则 |
| PUT | `/api/gcp/:account/firewalls/:name` | 更新 GCP 防火墙规则 |
| PATCH | `/api/gcp/:account/firewalls/:name/toggle` | 启用/禁用 GCP 防火墙规则 |
| DELETE | `/api/gcp/:account/firewalls/:name` | 删除 GCP 防火墙规则 |
| GET | `/api/azure/:account/security-groups` | 获取 Azure 网络安全组 (NSG) 列表 |
| POST | `/api/azure/:account/security-groups/:nsg/rules` | 新增或更新 Azure NSG 规则 |
| DELETE | `/api/azure/:account/security-groups/:nsg/rules/:rule` | 删除 Azure NSG 规则 |

## 9. 多云 DNS 管理

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/dns/accounts` | 获取全部多云 DNS 账号（CF/阿里云/腾讯云/DNSPod，密钥脱敏） |
| POST | `/api/dns/accounts` | 新增、编辑或删除多云 DNS 账号并重载配置 |
| GET | `/api/dns/console/domains` | 获取指定账号下已配置的域名列表（不枚举账号全量域名） |
| GET | `/api/dns/console/records` | 查询指定账号与配置域名的解析记录 |
| POST | `/api/dns/console/records` | 在指定域名下新增解析记录 |
| PUT | `/api/dns/console/records` | 修改指定解析记录 |
| DELETE | `/api/dns/console/records` | 删除指定解析记录 |
| PATCH | `/api/dns/console/records/status` | 启用或暂停解析记录（阿里云 / 腾讯云 / DNSPod 支持） |
| GET | `/api/dns/console/export` | 导出当前域名为 `.zone` BIND Zone 文本 |
| POST | `/api/dns/console/import-preview` | 解析 `.zone`/`.txt` 并对比现网生成导入预览（标记新增/冲突/跳过） |
| POST | `/api/dns/console/import` | 执行批量导入（默认跳过冲突，支持 `overwrite=true` 覆盖） |
| GET | `/api/dns/cloudflare` | 兼容旧版：获取 Cloudflare 账号列表（敏感字段脱敏） |
| POST | `/api/dns/cloudflare` | 兼容旧版：保存 Cloudflare 账号 |
| GET | `/api/dns/bindings` | 获取所有 VM DNS 绑定记录 |
| POST | `/api/dns/bindings` | 批量保存 VM DNS 绑定记录（严格校验不可为空通配） |
| POST | `/api/dns/delete-binding` | 删除指定 DNS 绑定 |
| GET | `/api/vm/:provider/:account/:name/dns` | 获取指定 VM 的 DNS 绑定及可用 DNS 账号列表 |
| POST | `/api/vm/:provider/:account/:name/dns` | 保存指定 VM 的 DNS 绑定（`A` / `AAAA`） |

## 10. Azure / GCP 创建实例、资源清理与成本监控

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/azure/:account/create-options` | 获取 Azure 创建实例可用资源组、区域、规格与镜像选项 |
| POST | `/api/azure/:account/default-network` | 初始化 Azure 默认虚拟网络与子网 |
| POST | `/api/azure/:account/launch-instance` | 创建 Azure 虚拟机实例 |
| GET | `/api/azure/:account/cost-overview` | 查询 Azure 当月费用与赠金概览 |
| GET | `/api/azure/:account/resources` | 扫描 Azure 闲置或计费资源 |
| POST | `/api/azure/:account/resources/cleanup` | 按模式清理 Azure 孤立或计费资源 |
| GET | `/api/azure/:account/monitor/config` | 获取 Azure 赠金/费用监控配置 |
| POST | `/api/azure/:account/monitor/config` | 保存 Azure 赠金/费用监控配置并写入 `config.conf` |
| POST | `/api/azure/:account/monitor/start` | 启动 Azure 赠金/费用周期监控 |
| POST | `/api/azure/:account/monitor/stop` | 停止 Azure 赠金/费用周期监控 |
| GET | `/api/azure/:account/monitor/status` | 查询 Azure 赠金/费用监控运行状态与触发日志 |
| GET | `/api/gcp/:account/create-options` | 获取 GCP 创建实例可用区域、机型与镜像选项 |
| POST | `/api/gcp/:account/launch-instance` | 创建 GCP 虚拟机实例 |
| GET | `/api/gcp/:account/resources` | 扫描 GCP 闲置资源（静态 IP、未挂载磁盘等） |
| POST | `/api/gcp/:account/resources/cleanup` | 清理选中的 GCP 闲置资源 |

## 11. 通知中心与 Telegram Bot

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/notify/config` | 获取脱敏后的通知与 TG Bot 配置、触发点定义、代理选项、Bot 状态及最近日志 |
| PUT | `/api/notify/config` | 校验并保存 `config/notify.conf`，同时热重载通知调度器与 Telegram Bot |
| POST | `/api/notify/test-channel` | 测试指定单向通知渠道连通性与推送（支持代理） |
| POST | `/api/notify/test-bot` | 检测 Telegram Bot 连通性（`getMe`）并按需发送测试消息 |
| GET | `/api/notify/logs` | 查询最近推送记录与 TG Bot 轮询状态 |

## 12. Web 终端、加密 SSH 密钥库与 OCI 串口控制台

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/terminal` | 独立新标签页 Web 终端页面（支持 WebSSH / OCI 串口 / OCI 启动日志） |
| GET | `/api/terminal/bootstrap` | 获取终端初始化信息（SSH 策略、命名密钥元数据、自定义主机、代理列表及目标 VM 实时 IP） |
| GET | `/api/terminal/keys` | 获取服务端加密 SSH 密钥库元数据列表（不含明文私钥与口令） |
| POST | `/api/terminal/keys` | 校验并以 AES-256-GCM 加密保存命名 SSH 私钥 |
| DELETE | `/api/terminal/keys/:id` | 删除指定命名 SSH 私钥并清理关联引用 |
| GET | `/api/terminal/profiles` | 获取已保存的 SSH 连接配置视图（不含明文密码/私钥） |
| POST | `/api/terminal/profiles` | 加密保存托管 VM 或自定义主机（需开启 `allow_custom_targets`）的连接配置 |
| DELETE | `/api/terminal/profiles/:id` | 删除指定已保存的 SSH 连接配置 |
| GET | `/api/vm/oci/:account/:name/console-history` | 捕获并拉取 OCI 实例启动日志（读取后自动清理临时快照） |
| GET | `/api/vm/oci/:account/:name/console-connections` | 列出 OCI 实例当前存在的串口连接 |
| POST | `/api/vm/oci/:account/:name/console-connections` | 手动创建 OCI 串口连接（返回官方本地 `ssh -o ProxyCommand=...` 命令与临时私钥） |
| DELETE | `/api/vm/oci/:account/:name/console-connections/:connID` | 删除指定 OCI 串口连接（用于清理残留连接） |
| GET (WS) | `/api/ws/ssh` | 通用 WebSSH WebSocket 通道（首帧 JSON 传入连接参数，支持代理与二进制 PTY 流、25s 心跳） |
| GET (WS) | `/api/ws/oci-serial` | OCI 交互式串口 WebSocket 通道（内存生成临时 RSA-2048 密钥、两跳直连、断开自动清理） |
