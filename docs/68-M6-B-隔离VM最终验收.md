# M6-B 隔离 VM 最终验收

Item 497 · 接续 [M2 实测](58-M2-VM真实预检记录.md)、[M6-A](67-M6-A-归档导出恢复实现.md) 和 [设计 §9.2](47-自管内核客户端架构设计.md)

**结论：暂不放行。** 两个精确版本在测试注册表中通过托管启停和异常退出实测。WinINet 的 HTTP 请求与恢复通过，HTTPS 请求仍受来宾机证书吊销检查阻断。生产内核审批表仍为空，Windows TUN 缺少原生取证能力。以下记录不能用作生产审批、全量发布矩阵或桌面 UI 验收凭据。

## 环境与边界

- VMware Workstation 隔离 Windows 10 Pro x64，Build 19045。常规测试以普通权限运行。单独请求 UAC 启动只读门禁测试，先取消一次，再同意一次。宿主机只经指定控制台及 VM 专用接口上的临时只读文件服务交付程序，未改宿主机网络或系统配置。
- VM 经 M2 官方发布地址取得 sing-box 1.14.13 和 Xray 26.12.31 的 Windows x64 ZIP。按标签检查正式发行、官方地址和 SHA-256，再由测试注册表独立查询标签、核对资产、安装、核验版本并选用。只允许这两个测试版本，未放行 TUN。普通构建不包含 `m1real && m6real` 辅助代码。
- 实际调用 `OpenManaged`、私有目录和实例锁、受保护目录、`internal/render`、注册表、监督器、Windows 平台实现及部分 `ManagedService` 绑定。文件选择由测试传入临时路径。使用单份合成 Clash 数据和两个静态候选。公网地址仅用于 TCP 握手及固定策略路径检测，不向外部发送节点认证。回环目标检查实际转发，固定 HTTPS 检测目标有显式直连规则。未验证运营商节点、外部认证或不同公网出口 IP。
- 只保留分类摘要。整组 `TestM6VM` 首轮退出 1，唯一失败断言为 WinINet HTTPS 204。增加错误码和独立 HTTP 检查后仅重跑代理组，退出 0。两次结果分别列出，未将整组首轮改写为全绿。

## 逐项结果

| 项目 | VM 操作及证据 | 结果 |
| --- | --- | --- |
| 1 真实内核 | 两核分别执行导入、预览、确认、刷新、停止。各做 10 轮从停止启动、10 次运行中应用、10 次停止。核对当代就绪、进程和回环 HTTP/SOCKS 证据并在停止后试连。各终止一次已核验的专属作业，监督器均报 `process_exited`，旧代次和入口失效，运行文件收回。 | PASS，两个指定版本 |
| 2 WinINet | `TestWindowsRealPreflight` 退出 0。托管接管回读成功。用另一回环监听模拟手工改值，恢复被阻止且外部值保留。撤销该次模拟改动后显式恢复成功。停核、正常退出和下述强杀重开均核对原值。经 WinINet 默认设置请求固定目标，HTTPS 返回错误 12057，独立 HTTP 返回 204，Clash 接收计数增加。UAC 拒绝后普通会话继续可用。 | 接管、HTTP 与恢复 PASS，WinINet HTTPS FAIL。UAC 为独立启动操作，应用无自动提权入口 |
| 3 TUN | 两核运行中分别调用 `PreviewTun(true)`，sing-box 未审批拒绝，Xray 不支持拒绝。原生 `tun.Native.Inspect` 和 `tunRequirements` 单独实测，普通权限返回 `tun_permission`，管理员返回 `tun_driver_missing`，两次门禁测试退出 0。已提升但驱动和输入保护均未确认。 | 拒绝路径 PASS。预览签发、确认启用、真实流量、禁用、失败回退与网络对象清理阻塞 |
| 4 登录启动 | 确认 HKCU Run 初始无同名条目。调用 `SetAutostart`，回读类型及完整登记值，按已核验路径启动独立子进程并核对一次性标记。关闭后确认登记不存在。 | PASS，等效启动，未注销或验证卸载包 |
| 5 双出口、观测和测速 | 保存同源组内第二个成员并 `ApplyPlan`，核对运行节点集合、代次与修订。切回时在 `newReady` 写入点注入一次存储错误，返回 `storage_unavailable`，真实旧核运行修订回退成功。sing-box 通过 mixed 入口连接回环目标，在连接保持期间读 Clash 流量与连接页，至少一条记录，未见目标地址、域名或合成认证标记。Xray 预览返回 `stats_unavailable`。真实 TCP 建连 175 ms，内置 `proxy_https` 经本地入口验证 204，857 ms。 | PASS，限托管运行计划、DTO 与当前策略路径。未实测 WebView 展示及远端代理握手 |
| 6 归档恢复 | 脱敏及当前用户 DPAPI 导出、回读、截断拒绝且修订不变。脱敏预览缺失两份连接信息后取消。本机完整备份预览并确认、代次与修订更新，两个内核均能重新启动。VM 内另跑 `TestRestoreCommitBoundary`，包括指针切换后的单次读回故障及回切，退出 0。 | PASS。提交后回退使用故障注入，未做物理断电 |
| 7 启动恢复优先 | 在代理已接管、切换 `prepared` 已落盘时强制终止测试宿主，子进程退出 83。重开前核对代理改变及事务存在。重开后代理恢复、记录消失，保留旧成功修订，报告 `apply_interrupted` 及 `cleanup_pending`。未自动重连，未按目录名擅自处置旧明文。核对无活动进程后随专属测试根清理。 | 代理与中断事务 PASS。真实 TUN 残留恢复阻塞 |

## 问题和复现

1. **WinINet HTTPS**。在干净直连 VM 执行下述代理组。用默认 WinINet 设置访问 `https://cp.cloudflare.com/generate_204`，首轮无 204，复测返回 12057。Windows SDK `WinInet.h` 将该值定义为 `ERROR_INTERNET_SEC_CERT_REV_FAILED`。本次补采数值错误，另测同一主机的 HTTP 请求。没有关闭吊销检查、更换信任根或改变客户端 HTTPS 成功判据。需在能完成吊销检查的来宾网络中复跑 HTTPS 并独立确认 204。HTTP 成功不消除 HTTPS 失败。
2. **TUN 和恢复**。按下述门禁用例分别以普通权限、管理员权限执行，再从托管计划请求启用。生产审批为空，Windows 原生适配器仅报告提升标志，无法判断真实驱动是否存在。按 [M4-B](62-M4-B-TUN门禁与清理实现记录.md) 补齐驱动、输入保护、路由与 DNS 基线、独立对象归属和按对象清除后，另行评审版本并复测双栈、绕行、清理、切网和异常退出。未绕过门禁制造隧道或伪造残留。
3. **范围遗留**。未覆盖每核第二个版本、空目录与升级目录全矩阵、GUI 强杀与原生文件对话框、跨账户 DPAPI、PAC 与管理策略、30 分钟切页和休眠长测。启动测试使用验收版注册表，生产版仍不能安装启用未批准资产。没有修改生产版授权或恢复行为。

## 复现命令

在 Windows x64 工作副本编译。只把以下测试程序与已校验的官方原始 ZIP 放入隔离来宾机全新、可丢弃的 `%USERPROFILE%\M6B-Bin`。测试程序和内核不提交版本库。

```powershell
go test -c -tags m1real,m6real -o bin/m6b.exe ./internal/host
go test -c -tags sysproxyreal -o bin/proxy.exe ./internal/platform/sysproxy
go test -c -o bin/preflight.exe ./internal/catalog
```

仅在已获准的隔离 VMware Windows 10 x64 快照内执行。确认无同名登录项、其他内核、外来代理和待恢复事务，保存网络基线。ZIP 保持原名 `sing-box-1.14.13-windows-amd64.zip`、`Xray-windows-64.zip`。测试需要访问官方元数据和固定连通性目标。预检须看相应测试 PASS，跳过不能继续。

```powershell
Set-Location -LiteralPath (Join-Path $env:USERPROFILE M6B-Bin)
$env:M6_REAL = 'M6B-VM'
$env:M1_REAL_ROOT = Join-Path $pwd.Path vmstore
.\proxy.exe '-test.v' '-test.run' '^TestWindowsRealPreflight$'
.\preflight.exe '-test.v' '-test.run' '^TestRestoreCommitBoundary$'
.\m6b.exe '-test.v' '-test.run' '^TestM6Gate$'
.\m6b.exe '-test.v' '-test.count=1' '-test.timeout=15m' '-test.run' '^TestM6VM$'
```

提升后的独立只读会话只复跑 `TestM6Gate`，核对同一已校验程序。仅复测代理组时，在普通会话设置 `$env:M6_ONLY = 'proxy'` 后重跑最后一条。PowerShell 5.1 的带点测试参数需整体加引号。只记录阶段、分类、耗时和退出码。发现待恢复事务时先停止测试并核对原值与归属，禁止直接删除。

## 清理核对和离线回归

- VM 确认代理与 TUN 事务 0、测试辅助程序和内核进程 0。检查专属目录边界及无重解析点后删除程序、辅助脚本、ZIP、临时仓储、测试归档、运行配置及启动脚本。目录和脚本复查不存在。WinINet、登录项、网卡、路由与 DNS 五项前后比较差异 0，关闭来宾测试终端。
- 宿主临时文件服务已退出。只读基线复查代理、登录项、网卡、路由与 DNS 五项均与执行前一致。未记录个人路径、原始配置、业务凭据、控制认证或内核输出。
- 本地 `gofmt -l .`、`go mod tidy -diff` 无输出，`go build ./...`、`go vet ./...`、`go test ./... -count=1` 通过（12 个有测试的包）。新增测试标签的四个包通过 `go vet -tags m1real,m6real`。前端 `npm test` 10 文件 116 项通过，`npm run build` 和 `wails3 build -nocolour` 均通过。远端 CI 按本次推送单独核对。
