# Windows Wintun 启动与按对象清理复测

2027-01-02，基线 `e27e792`。已核对[上轮复测](73-Windows-TUN门禁与双栈取证复测.md)对应的 CI 运行 `53263992252`，四项均通过。

**现有 Wintun 已实际启动并成功查询，TUN 仍拒绝启用。** 来宾上的 `wintun.sys` 有两个硬链接，未通过原有的单链接检查。独立探针也没有受保护的完整程序及输入证据，原生适配器无法将网卡、两族路由和 DNS 逐项归属到本次受监督进程。没有启动 TUN 入站、发送双栈测试流量或删除网络对象。真实禁用和强杀后的下次启动恢复均未执行。

## 指定来宾上的实测

Windows 10 x64 来宾已开机。通过指定 VMX 的电源查询和 MKS 控制台核对桌面，在来宾控制台完成独立管理员窗口的确认。仅向指定来宾提供临时文件，服务只绑定宿主 VMnet8 地址。来宾先校验脚本摘要，再校验测试程序的 SHA-256，并在执行期间持有只读文件句柄。回传限于状态、计数和比对摘要。

宿主预编译原版和新版探针。来宾在专属的 `%USERPROFILE%\M6B-Bin` 内分别执行，只运行以下用例。

```powershell
go test -c -trimpath -tags m1real,m6real -o bin/m74-tmp/fixed.exe ./internal/host

$env:M6_REAL = 'M6B-VM'
.\gate74.exe '-test.run' '^TestM6Gate$' '-test.v' '-test.count=1' '-test.timeout=30s'
```

| 来宾阶段 | 实测结果 |
| --- | --- |
| 启动前 | 现有 Wintun 为按需启动的内核驱动，状态 `Stopped`，文件签名检查为 `Valid`。原版管理员探针报告 `inactive`、`tun_driver_missing`，退出 0 |
| 启动 | 在已提升的测试进程中执行 `sc.exe start Wintun`，返回 0，服务变为 `Running`。未安装服务、修改启动类型或改动驱动文件 |
| 运行中，原版管理员探针 | 查询服务配置成功，返回 `image_unverified`、`tun_driver_missing`，退出 0。使用 `fsutil hardlink list` 独立计数为 2 |
| 运行中，新版管理员探针 | 以同一文件句柄读取到多个硬链接，报告 `image_multiple_links`、`tun_driver_missing`，退出 0 |
| 运行中，新版普通探针 | 未提升，返回 `tun_permission`，退出 0 |

## 启用和清理边界

| 检查 | 结果及限制 |
| --- | --- |
| 提升 | 管理员探针通过，普通窗口拒绝 |
| 驱动 | SCM 确认正在运行。签名有效无法替代映像路径和文件保护检查。只有 `running_protected` 才能通过，未给系统驱动目录或硬链接添加例外 |
| 程序与输入 | 独立探针未绑定已固定的内核、依赖及完整托管输入，`Protected=false`，无法据此确认生产目录权限 |
| 路由与 DNS | 管理员探针前后均取得有效基线，有 IPv4 默认路由，无 IPv6 默认路由，未见同名候选接口。稳定基线只供比对，不能证明双栈流量 |
| 对象归属 | `OwnershipReady=false`。没有独立的创建回执将这些对象与受监督的 sing-box 进程关联。原生 `RemoveOwned` 仍拒绝写入，不能用别名、路由查询或网络差分授权删除 |

本轮直接调用 `Native.Inspect` 和 `tunRequirements`。正式版 sing-box 1.14.13 的 `tun_unverified` 预览结果见上轮记录，本轮未重新安装或启动正式内核。未修改发行资产审批，Xray 和 mihomo 的 TUN 继续拒绝。后续启用仍需要满足全部检查、独立的逐对象归属与变更前复核能力，以及对应发行资产的审批。

## 恢复与对照

`sc.exe stop Wintun` 返回 1052，状态仍为 `Running`，服务查询显示 `CanStop=false`、`AcceptStop=false`。检查来宾会话与窗口后，通过来宾正常重启恢复，未强制结束应用。重启回到桌面后核对 Wintun 为 `Stopped`、启动类型仍为 3，未发现 Wintun 网卡、测试进程或测试专属目录。此次重启只用于恢复驱动，未覆盖隧道强杀恢复。

来宾测试前及重启后均为 `ProxyEnable=0`、默认连接标志 1，仅直连且自动检测关闭。分别比对宿主和来宾的 WinINet、WinHTTP、当前用户登录启动项、网卡、活动路由和 DNS，六项差异均为 0。已关闭测试窗口，宿主临时监听为 0，临时投递文件、截图和摘要已清理。

## 离线验证

Windows amd64，Go 1.26.0，`GOPROXY=off`。新增测试用临时文件的两个硬链接验证拒绝分类，并覆盖预览时存在多链接、确认前新增链接两种阻断。启动恢复测试使用平台替身。若仅剩已证实的 IPv4 路由和 DNS，只提交这两个残留对象。若 DNS 被替换，即使新证据仍指向同一操作，也要保留原事务并阻止整次删除。

| 命令 | 结果 |
| --- | --- |
| `gofmt -l .`、`git diff --cached --check` | 无输出 |
| `go test ./... -count=1` | 12 个有测试的包通过 |
| `go vet ./...`、`go vet -tags m1real,m6real ./internal/host`、`go build ./...` | 通过 |
| `go test -race ./internal/platform/tun ./internal/host -run 'Tun\|Driver\|NetworkEvidence\|ProtectedEvidence\|ResidualIdentity\|ProductionManualPlan' -count=1 -timeout=180s` | 两个包通过，单次启用 CGO 和 MinGW |
