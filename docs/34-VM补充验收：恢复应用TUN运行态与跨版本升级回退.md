# 34 VM 补充验收：恢复应用、TUN 运行态、跨版本升级回退与 GUI 发现

2027-01-01 · Windows 10 专业版 x64（VMware 虚拟机）· [实机用例说明 33](33-剩余实机验收用例与运行说明.md) · [VM 记录 31](31-VM实机验收执行记录.md) · [管理员记录 32](32-VM管理员路径验收补充记录.md)

**在隔离 VM 中，真实 Throne 1.5.0 下 ApplyRestore 重启/重认证、管理员 TUN 运行态、1 分钟只读长测、0.1.0→0.1.1 MSI 升级/降级拒绝/回退重装与标准路径 GUI 发现全部通过。** 本轮由协调者操作 VM（VMware 控制台 + 隔离临时任务代理）；仓库仅包含 `docs/33` 新增的验收用例与 `docs/34` 本记录，未改产品代码/候选包。

## 1. `ApplyRestore` 与重启重认证（普通用户，Medium）

命令：`host-acceptance.test.exe -test.run '^TestRealThroneRestoreApply$' -test.v -test.count=1 -test.timeout=12m`（`throneacceptance` 标签构建，`THRONE_ACCEPTANCE_EXE` 指向隔离目录 Throne.exe）。

- 身份/预检：非管理员、Medium；`--check` 9 通过 / 2 警告 / 0 失败；启动 `phase=ready version=1.5.0`、健康 0、`api=listening`、认证/核心正常；状态 idle。
- 备份与检查：`CreateBackup(profiles,routes)` `verified=true bytes=94806`；`InspectRestore` 先 `inspecting/pending`，1 次复查后 `complete`；归档 `platform=winnt parts=[profiles routes]`。
- 应用确认：`confirmed=false` → `confirmation_required`、`dispatched=false`；`confirmed=true` 仅一次 → `dispatched=true state=applied`、无顶层错误、`restarting=true`、`needsVerification=true`、`readback=rejected`、`outcome=applied`、`parts=2 skippedRules=0`。
- 旧代写保护：`CancelRestore` 返回 `discarded=false`、`restore_already_applied`。
- 重启/重新认证：`old=1 new=3 authenticated=true ready=true`；重开后业务 `Full`、`groups=2 profiles=0 routes=1 routesMatch=true settings=17 running=false restoredInventory=true`。
- 收尾：`Shutdown phase=stopped alive=false portReleased=true`；测试结果 **PASS**（3.80s）。

## 2. 管理员 TUN 运行态（已提升 High）

命令：`host-admin.test.exe -test.run '^TestRealThroneTunRuntime$' -test.v -test.count=1 -test.timeout=8m`（`throneadmin` 标签）。

- 身份/预检：`adminMember=true integrity=high elevatedFlag=true`；`--check` 11 通过 / 0 警告 / 0 失败；启动 `tun=true killSwitch=true`；网卡基线 `known=true up=false`。
- 本地模拟出站：测试内 SOCKS5 自检 `noAuth=true connect=true echo=true`。
- 导入与连接：`socks://` 分享链接导入成功（空错误）；`Profiles` `count=1 type=socks`；`Connect` → `state=running running=true profileMatch=true`。
- TUN 启用：`TunStatus capability=available conflict=false enableIssue` 空、`active=false nodeTun=false`；`SetTun(true)` 后回读 `active=true nodeTun=true statusTun=true running=true profileMatch=true`；系统网卡证据 `known=true newlyUp=true`。
- 禁用与断开：`SetTun(false)` → `active=false nodeTun=false statusTun=false running=true`；网卡 `up=false`；`Disconnect` → `idle running=false statusTun=false proxy=false`。
- 出站流量证据：SOCKS 服务记录 `otherConnects=1`（核心实际使用本地 SOCKS 出站）。
- 收尾：`Shutdown phase=stopped alive=false portReleased=true`；测试结果 **PASS**（1.85s）。

## 3. 只读长测

1 分钟预演（`THRONE_SOAK_MINUTES=1`）：**PASS**（60.82s）。

- 事件流：`callbacks=1 full=1 errors=0 reconnects=0`，主题 status/groups/profiles/tests/routes/routeDetail/warp/settings 各 1；日志流 `callbacks=1 lines=5 dropped=0 evicted=0 errors=0`。
- 只读轮次 13：`status/tun/live/traffic` 错误均为 0，`liveDisabled=0 trafficDisabled=0`。
- 内存/协程样本：`HeapInuse` 2.17MB → 2.89MB、`HeapAlloc` 0.90MB → 1.73MB、`Sys` 12.99MB 持平、`goroutines` 3 → 5 → 3。
- 正常关闭：`phase=stopped alive=false portReleased=true`。

30 分钟正式观察：另见后续记录（已在 VM 启动）。

## 4. 跨版本安装/升级/降级拒绝/回退（perUser MSI，普通用户）

0.1.1 MSI 在临时副本仅将版本改为 0.1.1（其余代码与当前 HEAD 相同；ProductVersion 0.1.1、ProductCode 更新、UpgradeCode 保持、保留降级拒绝条件）。

| 步骤 | `msiexec` 退出码 | 观察状态 |
| --- | --- | --- |
| 安装 0.1.0 | 0 | 注册版本 `0.1.0`；exe FileVersion `0.1.0.0`；大小 12,576,256 |
| 升级到 0.1.1 | 0 | 注册版本 `0.1.1`；exe FileVersion `0.1.1.0`；大小不变 |
| 尝试降级到 0.1.0 | 1603（被拒） | 状态保持 `0.1.1`，未被覆盖 |
| 卸载 0.1.1 | 0 | 安装目录/注册项/exe 已移除 |
| 回退重装 0.1.0 | 0 | 注册版本 `0.1.0`；FileVersion `0.1.0.0` |
| 再卸载 0.1.0 | 0 | 安装目录/注册项/exe 已移除 |

## 5. GUI 发现真实 Throne（标准候选路径）

将官方 Throne 1.5.0 便携包解压到用户标准安装候选目录 `%LOCALAPPDATA%\Programs\Throne` 后安装并启动 0.1.1 MSI 程序：窗口标题 `juejuncn VPN`，首页显示 **「Throne 尚未启动」** 及「启动 / 停止 / 更换安装 / 重新发现」按钮（不再显示未找到 Throne）；侧栏 10 项导航正常。

## 6. 清理与仍未验证

- 已卸载安装版、移除 `%LOCALAPPDATA%\Programs\Throne` 与 `AppData\Local\juejuncn_vpn` 测试数据、清除临时 MSI/ZIP 缓存；TUN 测试后网络、代理与连接状态已恢复空闲。
- 仍未验证：真实 `kill_switch` 阻断效果；GUI 内实际点击启动/连接/订阅和真实订阅服务器；注销后登录自启动；30 分钟观察结果；托盘、签名/公证、macOS 与 Linux 原生桌面。
