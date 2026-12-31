# 03 API 覆盖与缺口清单

日期 2026-12-31 ｜ 状态 草案 ｜ [返回索引](00-README.md)

**评审结论**　v1 能完成从订阅到连接的主流程。主要缺口集中在既有分组编辑、桌面专用工具和系统集成。官方 SDK 已覆盖归档、规则集及地理文件更新等容易遗漏的操作。提供接口不等于第一版就启用。

## 口径与出处

- 对照 [v0.4.0 的 spec/api.md](https://github.com/throneproj/Throne-api/blob/v0.4.0/spec/api.md) 全部 **51 个请求条目**。下表分段对应同名章节。`C` 为 control，`A` 为 admin，按 Scope 划分，和操作系统管理员身份无直接关系。两类共用认证材料。项目仅接入本机回环实例。
- 方法名核对 [api.go](https://github.com/throneproj/Throne-api/blob/v0.4.0/api.go) 与 [admin.go](https://github.com/throneproj/Throne-api/blob/v0.4.0/admin.go)。`admin.go` 也包含 control 方法。线协议见 [protocol.md](https://github.com/throneproj/Throne-api/blob/v0.4.0/spec/protocol.md)，路径表示加密 TCP 请求中的逻辑路径。
- **覆盖** 表示有公开操作能满足该行目的。**部分** 表示只提供子集、有版本限制或需要 UI 另做一部分。**缺失** 表示此版无相应 headless 能力。`二期` 是产品取舍，不代表接口缺失。
- 以下 49 条保留可核对的完整方法和路径。两条 POST 的路径在资料中已脱敏，按规范章节顺序、行号与官方库方法定位，不推断原文。编号只用于本表追踪。

## 01–12　Status、Groups and profiles

| 编号 | 请求 | 权限 | Go 方法 | 覆盖与产品处理 |
| --- | --- | --- | --- | --- |
| 01 | `GET /v1/status` | C | `Status` | 覆盖。回读运行节点、核心、入口、TUN、版本、能力、路由、待重启与降级 |
| 02 | `GET /v1/groups` | C | `Groups` | 部分。按上游顺序列组、订阅标记、归档、数量和更新时间，不返回订阅地址 |
| 03 | `GET /v1/profiles` | C | `Profiles` | 覆盖。组、名称表达式、ID 过滤，列表不带完整认证配置 |
| 04 | `GET /v1/profiles/{id}` | C | `Profile` | 覆盖。显示单条摘要和测试结果，节点地址仍按敏感信息处理 |
| 05 | `GET /v1/profiles/{id}/config` | A | `ProfileConfig` | 部分。返回敏感配置和可编辑标记，二期仅按需读取，禁止用于列表预取 |
| 06 | `PUT /v1/profiles/{id}/config` | A | `SetProfileConfig` | 部分。替换同类型且可编辑的配置，处理 `not_editable`、校验警告与 `restart_needed`，二期 |
| 07 | `POST /v1/import` | A | `Import` | 覆盖。指定普通目标组，按文本或一次性下载导入。展示成功数、失败数和警告 |
| 08 | `POST /v1/groups` | A | `AddGroup` | 覆盖。创建普通组或带订阅地址的组。首次更新失败时组仍可能已创建 |
| 09 | `POST /v1/groups/{id}/update` | C | `UpdateGroup` | 覆盖。更新单个订阅，区分已归档、非订阅、下载失败和未导入任何项 |
| 10 | `POST /v1/groups/update` | C | `UpdateGroups` | 覆盖。依次更新未归档订阅，逐组解释结果和排队状态 |
| 11 | `DELETE /v1/groups/{id}` | A | `DeleteGroup` | 覆盖。删除整组和节点，可能先停机并影响订阅生成的路由，最后一组受保护 |
| 12 | `DELETE /v1/profiles` | A | `DeleteProfiles` | 覆盖。显示所选范围和运行依赖，部分删除也可能返回错误，必须重新拉取 |

**导入分流**　持续更新走 `AddGroup`，一次导入走 `Import`。导入内容交给上游识别。订阅组的 `auto_update` 仅决定是否参加自动更新，实际周期还受全局 `sub_auto_update` 约束。`import_route` 可能建立由订阅更新重写的路由，默认不主动开启。`Update result` 的 `added`、`updated`、`removed`、`kept` 要分别展示。首次更新即使响应 200 也要看嵌套的 `update.ok`，全部更新逐项判断。

## 13–25　Connection、Modes and routing

| 编号 | 请求 | 权限 | Go 方法 | 覆盖与产品处理 |
| --- | --- | --- | --- | --- |
| 13 | `PUT /v1/connection` | C | `Connect`、`ConnectLast`、`ConnectLowestLatency` | 覆盖。首版指定节点，可请求重启当前节点。上次与最低延迟选择按需开放 |
| 14 | `DELETE /v1/connection` | C | `Disconnect` | 覆盖。未运行时可安全返回当前状态，切换中可能 `busy` |
| 15 | `PUT /v1/modes` | C | `SetModes` | 部分。只提交 TUN 字段，可能重启节点。headless 缺失系统代理设置，交给 [04](04-系统集成与权限.md) |
| 16 | `GET /v1/routes` | C | `Routes` | 覆盖。区分 `active` 与 `in_use`，识别组覆盖与订阅来源 |
| 17 | `PUT /v1/routes/active` | C | `SetRoute` | 覆盖。改变全局选择，有独立路由的组可能仍用旧路由 |
| 18 | `GET /v1/routes/schema` | C | `RouteSchema` | 覆盖。规则属性、类型及非节点出站元数据，用于二期表单 |
| 19 | `GET /v1/routes/{id}` | C | `RouteDetail` | 覆盖。显示结构化规则、DNS 或原始路由的受限摘要 |
| 20 | `POST /v1/routes` | A | `AddRoute` | 部分。可新建 `rules`、`raw`，不能用此操作创建 `remote`，二期 |
| 21 | `PUT /v1/routes/{id}` | A | `UpdateRoute` | 部分。按路由类型修改字段，规则列表整体替换，需保留顺序、未知属性和警告，二期 |
| 22 | `DELETE /v1/routes/{id}` | A | `DeleteRoute` | 覆盖。最后一条受保护，先显示受影响组与回退到全局路由的影响，二期 |
| 23 | `GET /v1/warp` | C | `Warp` | 覆盖。读取模式、注册状态，二期 |
| 24 | `PUT /v1/warp` | A | `SetWarp` | 覆盖。切换已配置模式，未注册或需重启时给出提示，二期 |
| 25 | `POST /v1/warp/register` | A | `RegisterWarp` | 覆盖。外部注册需用户明确同意。202 后以 `registering` 和 WARP 回读跟踪，二期 |

**模式边界**　[Throne 1.5.0 的 Router.cpp](https://github.com/throneproj/Throne/blob/1.5.0/src/api/remote/Router.cpp) 和规范 Headless Throne 均指明，请求启用 `system_proxy` 会返回 409 `system_proxy_unsupported`。只改变 TUN 时省略该字段。权限不足是 412 `needs_privileges`，同机冲突是 409 `tun_conflict`，两个错误的修复路径不同。

## 26–39　Tests、Statistics、Settings、Rule-sets and geo files

| 编号 | 请求 | 权限 | Go 方法 | 覆盖与产品处理 |
| --- | --- | --- | --- | --- |
| 26 | `POST /v1/tests` | C | `StartTest`、`RunTest` | 覆盖。标签版含延迟、出口 IP、速度。首版仅延迟，一次只运行一个测试，跳过自动选择器 |
| 27 | `GET /v1/tests` | C | `Jobs` | 覆盖。最近 32 个任务，重启清空，列表不带结果 |
| 28 | `GET /v1/tests/{id}` | C | `Job` | 覆盖。响应 200 时仍可能运行中，按 `state` 判断，结束后读取结果 |
| 29 | `DELETE /v1/tests/{id}` | C | `CancelJob` | 覆盖。取消可能仍在进行，回读至 `cancelled` 或 `done` |
| 30 | `DELETE /v1/results` | C | `ClearResults` | 覆盖。清除选定配置的测试结果，和取消运行中任务分开，二期 |
| 31 | `GET /v1/stats/live` | C | `LiveStats` | 覆盖。最近一秒代理和直连速率，单位字节每秒。测速是比特每秒 |
| 32 | `GET /v1/stats/traffic` | C | `Traffic` | 覆盖。按配置或应用汇总，默认近 24 小时，区分统计关闭与零流量，二期 |
| 33 | `GET /v1/connections` | A | `Connections` | 覆盖。最多 2,000 条，时间为毫秒，首帧可能陈旧，页面可见时每秒回读 |
| 34 | `DELETE /v1/connections` | A | `CloseConnections`、`CloseAllConnections` | 部分。使用字符串 ID。全部关闭基于最近读取列表，先刷新且再次确认，二期 |
| 35 | `GET /v1/settings` | C | `Settings` | 部分。仅列规范白名单，本平台缺少的字段不会返回，已存的值也可能无效 |
| 36 | `PUT /v1/settings` | A | `SetSettings` | 部分。仅提交可编辑的变化项。先整体校验，未知设置会报错，核对 `changed` 和 `restart_needed` |
| 37 | POST 规则集更新，规范第 1377 行 | C | `UpdateRuleSets` | 部分。重新下载运行节点的远程规则集，非任意文件管理。核对失败项，二期 |
| 38 | `GET /v1/geo-assets` | C | `GeoAssets` | 覆盖。查看 geoip、geosite 文件是否存在、大小和更新时间 |
| 39 | POST 地理文件更新，规范第 1402 行 | C | `UpdateGeoAssets` | 覆盖。可仅补缺失文件，逐项区分下载、跳过和失败，首版需用户确认 |

表中两处行号指 `v0.4.0` 脱敏快照（含来源行），以章节和 SDK 方法为稳定定位。规则集与地理文件的 202 表示更新仍在进行，规范没有提供统一的任务查询接口。地理文件可复查清单，规则集不能取得最终逐项结果时提示“结果待核对”，提供脱敏日志。

### 设置页的字段范围与生效时机

以下按 `v0.4.0` 规范 Settings 表的 Restart 列整理。首版只把经验证的字段映射为控件，`GET` 缺失的键一律不提交。未纳入表格的上游桌面偏好和本产品的窗口、外观偏好分别管理。

| 功能 | 上游字段 | 生效时机与首版建议 |
| --- | --- | --- |
| 测试 | `test_url`、`test_concurrency`、`test_timeout_ms` | 即时。首版允许调整并发和超时，测试目标只展示脱敏摘要 |
| 更新 | `sub_auto_update`、`sub_respect_server_interval`、`route_auto_update` | 即时。首版开放订阅周期和是否遵循服务商间隔。周期为零代表关闭 |
| 启动与保护 | `remember_enable`、`kill_switch` | 即时。前者不能控制 headless 自动恢复。后者有独立权限与网络影响，首版只展示状态和修复说明 |
| 日志与混合入口 | `log_level`、`xray_log_level`、`inbound_enabled`、`inbound_address`、`inbound_port` | 重启运行节点后生效。首版只开放受限日志级别和本机入口端口，换端口前先撤销自有代理 |
| TUN | `tun_strict_route`、`tun_auto_redirect`、`tun_mtu`、`tun_ipv6`、`tun_ipv4_cidr`、`tun_ipv6_cidr` | 启用 TUN 时需重启节点。首版主要用于诊断，自动重定向仅 Linux 提供。开关本身走模式请求 |
| DNS | `dns_in_port`、`dns_in_lan`、`remote_dns`、`direct_dns` | 重启节点后生效。首版提示冲突与实际可见项，不自动向局域网开放 DNS |
| 其他 API 与时间同步 | `clash_api_port`、`clash_listen_addr`、`singbox_api_port`、`ntp_enabled`、`ntp_server`、`ntp_interval` | 重启节点后生效。首版不提供新增监听入口，高级时间设置延期 |

**等待预算**　对支持等待的普通变更，规范默认等待 30 秒，可选范围为 1 至 300 秒。首次订阅更新及一次性导入默认 60 秒。测试默认不等待，选择等待时默认 300 秒。客户端截止时间应覆盖相应等待和传输耗时。接到 202 后使用各自回读路径，调用方超时只结束本地等待。

## 40–51　Backup and restore、Logs and events、Program

| 编号 | 请求 | 权限 | Go 方法 | 覆盖与产品处理 |
| --- | --- | --- | --- | --- |
| 40 | `POST /v1/backups` | A | `Backup` | 覆盖。选择归档部分，在上游构建，202 时库继续等待 |
| 41 | `GET /v1/backups/{id}` | A | `Backup` | 覆盖。库分块下载、核对大小与 SHA-256，失败的部分文件不可发布 |
| 42 | `DELETE /v1/backups/{id}` | A | `Backup` | 覆盖。库尽力清理服务端临时归档，和用户已保存文件区分 |
| 43 | `POST /v1/restores` | A | `UploadRestore` | 覆盖。按大小和校验信息开传，归档上限 1 GiB |
| 44 | `PUT /v1/restores/{id}` | A | `UploadRestore` | 覆盖。遵从 `chunk_limit` 和 `offset`，最后一块触发校验，尚未覆盖数据 |
| 45 | `GET /v1/restores/{id}` | A | `RestoreStatus` | 覆盖。跟踪上传、检查、完成或失败，`complete` 只表示通过检查 |
| 46 | `POST /v1/restores/{id}/apply` | A | `ApplyRestore` | 部分。替换指定部分，可能先断开再重启。受设备设置、归档安全限制和规则跳过影响 |
| 47 | `DELETE /v1/restores/{id}` | A | `CancelRestore` | 覆盖。丢弃尚未应用的上传，不可用来撤销已经应用的恢复 |
| 48 | `GET /v1/logs` | A | `Logs` | 覆盖。按游标追踪，`more` 继续取，`dropped` 提示缺失，不默认落盘 |
| 49 | `GET /v1/events` | C | `Events` | 覆盖。长轮询返回变化主题，刷新对应资源，不视作完整对象流 |
| 50 | `POST /v1/restart` | A | `Restart` | 覆盖。程序级重启，需要监督者配合。与重新启动节点的 `restart` 分开 |
| 51 | `POST /v1/shutdown` | A | `Shutdown` | 覆盖。202 后等待进程退出，仅控制自有实例，注意外部服务的重启策略 |

## 版本差异与回读规则

| 对照点 | `v0.4.0` | [main 快照](https://github.com/throneproj/Throne-api/blob/main/spec/api.md) | UI 决策 |
| --- | --- | --- | --- |
| Tests / Service checks | 仅三类测试 | 新增 `services`、`compound` 和 `service_checks` 等语义 | 不从 v1 字样推断可用，等待已验证的服务端和库组合 |
| Profiles | 按组、名称、ID 过滤 | 新增 `fields` 精简返回，旧端可能忽略 | 对接层始终主动裁剪，不依赖服务端缩减 |
| Import / Errors | 向订阅组导入可能报 `subscription_group` | 该错误标为旧版行为 | 首版固定普通目标组，持续订阅单独创建 |
| Profile / Rule | 标签版的测试负值和规则限制 | 扩充失败原因、测速方向说明和出站限制 | 未知负值显示不可用，交由上游校验规则，不自行补值 |

写请求默认等待行为按各节规定，测试默认异步。202、局部失败和传输中断分开处理。仅测试有明确的 Job 生命周期，不能给导入、订阅或恢复套用同一任务接口。遇到 `busy` 先刷新并提示占用，`superseded` 以新意图为准，`not_found` 先区分对象已删除和端点不可用。

事件和日志分别保存 `instance` 与 `cursor`，下一次以 `instance` 和 `after` 续读。实例变化重新建立快照。`status` 触发状态和相关路由、WARP 刷新，`groups`、`profiles`、`tests` 各刷新同名资源，`settings` 刷新设置与 WARP。连接、实时速率和测试中的中间结果需要独立读取。

## 旧桌面功能差距

下表依据 [1.5.0 的 include/ui 文件清单](https://github.com/throneproj/Throne/tree/1.5.0/include/ui)、[dev 的 core/gen/libcore.proto](https://github.com/throneproj/Throne/blob/dev/core/gen/libcore.proto) 和规范公开请求对照。文件名只用于定位旧功能，不证明该能力已通过 v1 暴露。

| 桌面能力及定位 | v1 结论 | 处理方式 |
| --- | --- | --- |
| 编辑组、重排、归档、改订阅地址，`group/dialog_edit_group.h` | 缺失既有组通用写接口 | 显示现状。用户可另建并确认新组，不自动删旧组或伪造成功 |
| 逐协议表单、链、自动选择器，`profile/profile_editor.h`、`stats/dialog_auto_selector.h` | 部分。受配置可编辑性约束，无完整选择器控制面 | 摘要优先，二期受限编辑，不在 UI 生成协议配置 |
| IP 列表管理、扫描、WARP 地址查找，`scanner/ScannerUi.h`、`scanner/dialog_warp_finder.h` | 缺失。备份含 IP 列表不代表可执行扫描 | 不实现。出口 IP 测试与 WARP 设备注册独立保留 |
| OTP 管理、托盘验证码、VPN 挑战，`setting/dialog_otp_manager.h`、`profile/dialog_vpn_auth.h` | 缺失交互接口。headless 可使用已有条目 | 显示认证失败或等待提示，建议用上游桌面端独立处理，不收集验证码 |
| 完整诊断采集，`setting/DiagnosticsTab.h`、`CaptureDiagnostics` | 部分。能读状态、受限日志和 CLI 自检 | UI 做最小诊断，内核专用采集等待上游开放 |
| 规则测试器，`setting/dialog_rule_tester.h`、`TestRoute` | 缺失。Schema 和保存校验不能预测命中 | 不模拟执行，不以保存请求试算。二期跟踪公开接口 |
| 自启动、托盘、深链、二维码、更新，`widget/TrayIcon.hpp`、`utils/ScreenQrScanner.h`、`app/dialog_update.h` | 缺失或由桌面环境提供 | UI 实现基础桌面行为，深链和二维码二期，更新走安装渠道 |
| 系统代理、提权对话框 | 缺失。模式端点只承担 TUN 意图 | 三端平台适配，拒绝权限时仍可手动使用本地入口 |

更多行为来源见 [Headless Throne 的桌面差异](https://throneproj.github.io/headless/) 和 [订阅更新说明](https://throneproj.github.io/guides/subscriptions/)。
