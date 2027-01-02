# Windows TUN 门禁与双栈取证复测

基线 `a0999f7`，2027-01-02。接续 [TUN 事务与清理](62-M4-B-TUN门禁与清理实现记录.md)、[Windows 只读取证](70-Windows-TUN原生只读取证.md)、[双内核审批](71-Windows双内核生产审批与验收.md) 和 [mihomo 验收](72-Windows第三内核mihomo接入与验收.md)。

**来宾仍拒绝 TUN。** 正式注册表安装并选用的 sing-box 1.14.13 能启动手动模式，TUN 预览返回 `tun_unverified`。独立的原生检查在普通窗口返回 `tun_permission`，管理员窗口返回 `tun_driver_missing`。Wintun 已登记为内核驱动，服务状态为停止。没有独立来源能把网卡、两族路由及 DNS 变更逐项归给本次受监督进程。未签发真实启用预览，未启用或删除网络对象。

## 实机证据

只使用指定的 Windows 10 x64 来宾。首次 MKS 复核时来宾已关机。用户开机后重新核对 VMX 命令行、MKS 截图与桌面，才开始测试。宿主编译下列测试程序。临时 HTTP 服务只绑定 VMnet8，仅允许指定来宾获取测试文件和回传限定格式的状态。来宾分别核验脚本、程序的 SHA-256，执行时保持程序只读句柄。

```powershell
go test -c -trimpath -tags m1real,m6real -o bin/m73-tmp/m6b.exe ./internal/host
```

| 路径 | 实际观察 | 结论 |
| --- | --- | --- |
| 普通窗口，正式注册表和监督器 | 通过原有发布源查找和下载，重试两次后选用 1.14.13，校验手动模式 Ready、回环 HTTP/SOCKS 和唯一内核进程，预览被拒绝，停止并验证入口回收 | `tun_unverified`，退出 0 |
| 普通窗口，原生只读检查 | 未提升，未查询驱动和基线 | `tun_permission`，退出 0 |
| 独立管理员窗口，原生只读检查 | SCM 查询为 `inactive`，另用 `Get-Service Wintun` 核对为 `Stopped / KernelDriver`。两次网络采样一致，有 IPv4 默认路由，无 IPv6 默认路由，未见同名候选接口。输入保护及独立归属均未确认 | `tun_driver_missing`，退出 0 |

在全新专属目录中分别执行，两个测试各自使用程序副本。正式注册表测试使用普通窗口的 `%USERPROFILE%\Release71`，只选 sing-box 子测试。原生检查使用 `%USERPROFILE%\M6B-Bin`。独立探针没有绑定受管程序和运行输入，不能据此推断生产输入 ACL 合格。

```powershell
$env:RELEASE71_VM = 'windows-amd64'
.\check73.exe '-test.run' '^TestProductionVM$/^sing-box$' '-test.v' '-test.count=1' '-test.timeout=10m'

$env:M6_REAL = 'M6B-VM'
.\m6b.exe '-test.run' '^TestM6Gate$' '-test.v' '-test.count=1' '-test.timeout=30s'
```

开发中的管理员探针曾在查询已停止服务的配置时异常退出，退出码 2，调用栈指向 `QueryServiceConfig`。修复后先排除非内核驱动和非运行状态，只在运行状态下通过已有只读句柄查询配置。已对修复后的同一份程序复跑两个权限级别的原生检查。未在来宾验证运行中驱动的正例。

来宾前后均为 `ProxyEnable=0`、默认连接标志 1，仅直连、自动检测关闭。来宾和宿主分别比较 WinINet、WinHTTP、当前用户登录启动项、网卡、路由及 DNS，六项差异均为 0。已确认来宾测试进程及内核退出、专属目录移除，关闭测试窗口。宿主临时服务已退出，监听数为 0，临时文件已清理。

## 仍缺少的证明

1. `internal/corestore/official.go` 的审批仍绑定种类、版本、资产 ID、大小和摘要。1.14.13 未获 TUN 能力。生产路径先检查审批，平台拒绝码来自直接调用 `Native.Inspect` 和 `tunRequirements` 的探针。Xray 和 mihomo 均返回 `tun_unavailable`。未增加运行时开关、提权、服务安装或驱动启动代码。
2. [1.14.13 的依赖清单](https://github.com/SagerNet/sing-box/blob/v1.14.13/go.mod) 指向 [sing-tun 的 Windows 实现](https://github.com/SagerNet/sing-tun/blob/f1802ede657b/tun_windows.go)。该实现按名称生成 GUID，创建遇到已存在错误时可按名称打开已有网卡。宿主无法从别名、GUID、LUID、时间差或系统路由表区分新建与复用，也得不到逐项归属回执。即使由已提升的测试进程通过入站带起驱动，这一缺口仍在。因此没有在正式门禁外另起入站尝试改网。
3. 原生检查增加安全的驱动状态分类、默认路由地址族、同名候选活动状态、分族路由及 DNS 是否存在的观察值。若候选已活动且有相应路由，使用 `GetBestInterfaceEx` 对文档保留地址做分族选路查询，不发送探测包。候选仍按冲突处理。观察值不填写 `Owner`、`Proven` 或双栈流量证明。仅有 IPv4 默认路由的稳定基线可供比对，无法证明隧道具备 IPv6 通路。
4. Windows 原生 `OwnershipReady` 仍为假，`RemoveOwned` 仍拒绝写入。真实启用、双栈流量、禁用、强杀后的下次启动恢复均未执行。后续放行需要可核验的受监督进程与对象创建关系、实际双栈流量证明和在变更点逐项复核身份的清理能力，并单独评审精确资产的 TUN 审批。

## 离线验证

宿主仍在预览和确认时检查审批、提升、驱动、输入保护、基线、冲突及归属能力。确认消费一次性编号。启动后先持久化独立核实的对象，再核对暂存的流量证明是否覆盖本代进程、相同网卡、路由集和 DNS 以及两个地址族。缺证返回 `tun_unverified`，只有停核及清理确认后才可回退一次手动模式。停止后仍有活动流量证明、对象被替换或无法证明消失时保留事务，返回 `tun_cleanup_pending`。

以下在 Windows amd64、Go 1.26.0 下通过。竞态测试仅对该命令启用 CGO 和 MinGW。双栈正例、失败回退、部分残留、异常退出和启动恢复使用平台替身。

| 命令 | 结果 |
| --- | --- |
| `gofmt -l .`、`git diff --check` | 无输出 |
| `go test ./... -count=1` | 12 个有测试的包通过，覆盖三核审批和拒绝、单次确认、流量缺证和替换后的清理阻断 |
| `go vet ./...`、`go vet -tags m1real,m6real ./internal/host`、`go build ./...` | 通过 |
| `go test -race ./internal/platform/tun ./internal/host -run 'Tun\|DriverState\|NetworkEvidence\|ResidualIdentity\|ProductionManualPlan' -count=1 -timeout=180s` | 两个包通过 |
