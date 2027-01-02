# Windows Wintun 双硬链接与受监督进程归属复测

2027-01-02，基线 `400cafe`。已核对[上轮复测](74-Windows-Wintun启动与按对象清理复测.md)对应的 CI `53266032097`，前端和三个平台的 Go 作业全部通过。

**驱动与受保护目录正例通过，仍缺少受监督进程对每个网络对象的独立创建证明。** 管理员原生检查在这组受保护的输入下返回 `tun_owner_unknown`。正式预览仍因未获 TUN 审批返回 `tun_unverified`。未启动 TUN 入站、发送隧道双栈流量、执行真实按对象删除或强杀恢复。

## 驱动文件的两个名称

指定 Windows 10 x64 来宾初始为桌面，Wintun 为按需启动的内核驱动，状态 `Stopped`。SCM 指向系统驱动目录。在提升的 PowerShell 中用 `fsutil hardlink list` 枚举，只得到以下两个名称。

- `%SystemRoot%\System32\drivers\wintun.sys`
- `%SystemRoot%\System32\DriverStore\FileRepository\wintun.inf_amd64_8ed20477a29aa8f7\wintun.sys`

两处 `fsutil file queryfileid` 相同，文件长度均为 29,592 字节，`Get-AuthenticodeSignature` 均为 `Valid`。两个名称的 SHA-256 均为 `1a7bb3555c5419befb1a5f54267dcae9a7af16749ddf4eef9b431fcf0b863110`。这台来宾上确认是同一文件的系统目录项和驱动库目录项。

`internal/platform/tun/driver_image_windows.go` 只为上述精确包目录及摘要核对双链接。检查两条父目录链、实际文件的所有者、DACL 和重解析点，同时持有两个不共享写入和删除的只读句柄。读取前后要求链接数均为 2、[卷序列号与 128 位文件 ID](https://learn.microsoft.com/en-us/windows/win32/api/winbase/ns-winbase-file_id_info) 一致，并从每个句柄分别核验内容。两个不同的受保护目录项已占满这两个链接。出现第三个链接、同内容的不同副本、错误目录、内容变化或检查失败均拒绝。已知两处路径拆分成独立文件时也不能退回单链接判定。程序、依赖和托管输入始终要求单链接。

签名状态是来宾单独核验的结果。程序的正例限定在已复核的磁盘镜像及运行中的对应 SCM 服务，未测量内存中加载的驱动代码，也未把其他驱动库版本列入例外。

## 来宾验证

仅对指定 VMX 使用 `vmcli.exe` 电源查询和 MKS 控制台。宿主预编译探针，临时 HTTP 仅绑定 VMnet8 并只接受该来宾。脚本和程序均先比对 SHA-256，来宾执行期间保持程序只读句柄。只启动已安装的 Wintun，`sc.exe start Wintun` 返回 0，状态变为 `Running`。没有安装服务、修改驱动文件或保存口令。

| 阶段 | 结果 |
| --- | --- |
| 普通窗口，驱动运行时和恢复后 | `TestM6Gate` 均返回 `tun_permission`，退出 0 |
| 管理员，尚未绑定内核和输入 | `running_protected`、`Protected=false`、`tun_unprotected` |
| 管理员，固定程序和托管目录 | `running_protected`、`Protected=true`、有效基线、无冲突，拒绝码为 `tun_owner_unknown` |
| 唯一受监督的 sing-box 1.14.13 手动进程运行时 | 手动入口 Ready，正式预览拒绝。用该进程的真实代次重新检查，`OwnershipReady=false`，未返回创建者代次、所有者、已证明对象或流量证明。有 IPv4 默认路由，无 IPv6 默认路由，未发现同名候选网卡 |
| 正常停核后 | 无内核进程，快照与启动前相同，`TestM75ProtectedGate` 退出 0 |

第一次直接下载发行包时，前三次报告 `timeout`，第四次在 9 分钟测试时限处结束，外层 PowerShell 报告 `RemoteException`。确认进程退出后清理本次目录，换全新目录复测。成功的测试复用 [M6 的测试传输](../internal/corestore/m6real_windows.go)，由宿主提供[记录 71](71-Windows双内核生产审批与验收.md)的官方原始 ZIP。仅测试标签下的精确资产请求读取本地包。发行列表与标签仍从官方查询，大小、摘要、清单、安装、选版和固定文件仍走正式实现。未把缓存投递计为来宾直连下载成功。

`C:\M75-Verify` 是全新专属目录，所有者为内置管理员组，只有 SYSTEM 与管理员组可写，当前用户另有读取和执行权限。程序、内核目录、托管目录从创建时继承保护。使用合成输入，持有 `Program.Pin` 的租约，逐项检查完整清单（含 `sing-box.exe`、`libcronet.dll`），并检查真实 `catalog` 与 `runtime`，运行时确认存在唯一的 `config.json`。只读探针单独验证这些资源，没有替换协调器的适配器或修改审批。此结果只适用于本次受保护布局，普通用户可写的默认私有目录仍不合格。空清单或忽略依赖检查失败的回调也不能通过。

```powershell
# 宿主
go test -c -trimpath -tags m1real,m6real -o bin/m75/probe.exe ./internal/host

# 来宾普通窗口，在专属的 %USERPROFILE%\M6B-Bin 中运行
$env:M6_REAL = 'M6B-VM'
.\probe.exe '-test.run' '^TestM6Gate$' '-test.v' '-test.count=1' '-test.timeout=30s'

# 来宾管理员窗口，初始目录仅含已核验的 probe.exe 和 core.zip
$env:M75_REAL = 'protected-vm'
.\probe.exe '-test.run' '^TestM75ProtectedGate$' '-test.v' '-test.count=1' '-test.timeout=9m'
```

## 为什么不能授权启用和删除

[该版本的依赖清单](https://github.com/SagerNet/sing-box/blob/v1.14.13/go.mod) 指向 [sing-tun f1802ede657b 的 Windows 实现](https://github.com/SagerNet/sing-tun/blob/f1802ede657b/tun_windows.go)。创建网卡遇到已存在的对象时可以按名称打开它。路由及 DNS 设置使用接口 LUID，当前监督器没有收到区分新建与复用的网卡回执，也没有收到 IPv4 路由集、IPv6 路由集和 DNS 逐项变更的创建回执。[适配器信息](https://learn.microsoft.com/en-us/windows/win32/api/iptypes/ns-iptypes-ip_adapter_addresses_lh)、[路由行](https://learn.microsoft.com/en-us/windows/win32/api/netioapi/ns-netioapi-mib_ipforward_row2) 和 [DNS 设置](https://learn.microsoft.com/en-us/windows/win32/api/netioapi/ns-netioapi-dns_interface_settings) 只能核对对象状态。别名、GUID、LUID、前后差分、进程存活或流量均无法补出创建关系。

宿主新增 `Snapshot.ProvesCreation`。只有独立核验的创建者代次等于当前监督器代次、操作号一致且四项对象都完整匹配时，才允许把对象身份写入恢复记录。创建者代次不落盘。停机后若仍收到活动代次证据则阻止删除。原生适配器不会把传入的代次照抄成证据，`OwnershipReady=false`，`RemoveOwned` 继续返回 `errors.ErrUnsupported`。后续需要可核验的创建回执和变更点逐项复核能力，另须完成精确发行资产的 TUN 审批。Xray 和 mihomo 的 TUN 保持拒绝。

## 恢复及离线验证

`sc.exe stop Wintun` 返回 1052，服务仍在运行。服务控制器报告的 `CanStop` 为真，`Win32_SystemDriver.AcceptStop` 为假。核对来宾只有一个桌面会话，无其他待处理应用窗口后，使用来宾正常重启恢复，未强制关闭应用。重启回到桌面后确认 Wintun 为 `Stopped`、启动类型仍为 3。此次重启只用于恢复驱动。

来宾前后均为 `ProxyEnable=0`、默认连接标志 1，仅直连且自动检测关闭。未发现测试进程、Wintun 网卡或来宾测试目录。宿主与来宾各自比对 WinINet 代理项、默认连接设置、WinHTTP、当前用户登录启动项、网卡、活动路由、DNS，七项差异均为 0。已关闭测试窗口和临时监听，清理投递文件、截图与临时摘要。

Windows amd64，Go 1.26.0，`GOPROXY=off`。竞态检查仅对该命令启用 CGO 和 MinGW。双栈流量、部分残留、按对象删除和强杀后恢复的正例仍为离线替身。新增用例覆盖同摘要不同文件、第三个链接、替换内容、拒绝共享写、缺失或过时代次、停核后仍有活动代次。即使流量证明正确，错误的创建者也不得授权写入对象身份、删除或自动重启。

| 命令 | 结果 |
| --- | --- |
| `gofmt -l .`、`git diff --cached --check` | 无输出 |
| `go test ./... -count=1` | 12 个有测试的包全部通过 |
| `go vet ./...`、`go vet -tags m1real,m6real ./internal/host ./internal/corestore`、`go build ./...` | 通过 |
| `go test -race ./internal/platform/tun ./internal/host -run 'Tun\|Driver\|ProtectedEvidence\|NetworkEvidence\|ResidualIdentity\|ProductionManualPlan' -count=1 -timeout=180s` | 两个包通过 |
