# Windows 三核准入、安装回切与睡眠验收

2027-01-02。开始时 `main` 和 `origin/main` 同为 `3aa89a5`，工作区干净，基线 CI `53286134723` 成功。仅使用指定的 Windows 10 x64 VMware 来宾和合成配置。三核新增版本均完成正式审批核对、安装、显式选用、启动和停止。0.1.1 MSI 通过空目录与旧版目录两组测试。系统睡眠和恢复通过，S4 磁盘休眠未验证。

## Windows amd64 手动模式

| 内核与正式标签 | 官方资产 | 资产 ID | 实收字节 | SHA-256 |
| --- | --- | ---: | ---: | --- |
| [sing-box 1.14.12](https://github.com/SagerNet/sing-box/releases/tag/v1.14.12) | `sing-box-1.14.12-windows-amd64.zip` | 959052444 | 31405525 | `9ac21f14aa2b5e7c9f93109959403fcdbce16932af774e134c34f0ee0da89a47` |
| [Xray 26.12.22](https://github.com/XTLS/Xray-core/releases/tag/v26.12.22) | `Xray-windows-64.zip` | 922437879 | 17059899 | `911102b2e68f91e38c44a54081657c25c586a1f4119a809b68e24c2e382a369d` |
| [mihomo 1.19.35](https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.35) | `mihomo-windows-amd64-v1.19.35.zip` | 869492338 | 22403183 | `802bfedf75c9ae55dbf8140941467dffb38750e802a2332dc3f6ad66fc436a18` |

三个标签的 GitHub Release API 均返回正式发布，核对精确文件名、官方仓库下载路径和资产摘要。只增加这三项 Windows amd64 审批。保留[第 71 篇](71-Windows双内核生产审批与验收.md)与[第 72 篇](72-Windows第三内核mihomo接入与验收.md)的原版本。列表不自动选版，安装前重查标签，接收后先核对长度与 SHA-256，再检查 ZIP、PE 和安装清单。未更改 TLS、重定向策略、渲染证书验证或生产下载通道。上游代码和二进制均未进入仓库或安装包。

| 来宾实际启动 | 计划节点 | 回环 HTTP / SOCKS | TUN 预览 | 停止 |
| --- | ---: | --- | --- | --- |
| sing-box 1.14.12 | 1 | 2080 / 2080 | `tun_unverified` | 进程退出，监听关闭 |
| Xray 26.12.22 | 1 | 2080 / 2081 | `tun_unavailable` | 进程退出，监听关闭 |
| mihomo 1.19.35 | 5 | 2082 / 2082 | `tun_unavailable` | 进程退出，监听关闭 |

- 普通用户的 `TestProductionVM` 走托管服务、版本探测、配置预检和进程监督。检查未自动选中、手动模式、准确版本、监听归属与停止后的拒绝连接。三次最终验收均 PASS，退出码 0。没有对业务节点发起认证。新版本均未批准观测或 TUN。只有原有 sing-box 1.14.13 的精确资产可进入[独立的 TUN 门禁](76-Windows受监督sing-box差分归属与强杀恢复.md)。
- Xray 直连第一次超时，第二次成功。mihomo 第一次成功。sing-box 多次出现 `github_unavailable` 和超时，含一次 12 分钟测试超时。该次残留的短文件未安装。宿主另从同一固定官方发行下载完整 ZIP，核对上表摘要后用 `m6Zip` 复测。宿主通过正式仓储安装并读回版本，来宾使用临时 Go overlay 构建的 `m1real,m6real` 验收程序，隔离目录为 `Release81-cache`。它仅将精确 ZIP 的 GET 映射到已核验文件。沿用 `Manager.Managed()` 的生产审批、在线列表、在线标签复核、`Registry.Install` 和安装后再校验。来宾回读已安装 ZIP 的长度和摘要与上表一致。缓存替换只用于这次验收，未写入产品。
- 离线 `TestProductionApprovals` 和 `TestProductionRejectsForeignInstall` 覆盖六项审批、错核、资产变化、短包和同版异包。`TestProductionManualPlan` 核对各版本的手动计划、能力、模拟启停和 TUN 拒绝，`TestMihomoProfile` 另外覆盖两个版本的五节点计划。

在仓库执行以下命令编译正常直连验收程序。每种内核单独使用新建且仅含该程序的 `%USERPROFILE%\Release81-<kind>`，kind 取 `sing-box`、`xray` 或 `mihomo`。仅在专用来宾中运行，可省略进程内 DNS 选择。

```powershell
go test -c -tags production -trimpath -buildvcs=false -o bin/verify.exe ./internal/host
# 在来宾对应目录中逐核执行
$env:RELEASE81_VM = 'xray'
$env:RELEASE81_DNS = '223.5.5.5'
.\verify.exe '-test.v' '-test.run=^TestProductionVM$' '-test.count=1' '-test.timeout=12m'
```

## Windows Installer 0.1.1

使用 WiX 3.14.1.8722 和 production 构建。`wails3 task windows:installer "WIX_BIN=$wixBin"` 生成初版。调整升级顺序后用 `build/windows/candidate.ps1 -Action Installer -Version 0.1.1 -WixBin $wixBin` 从同一生产程序重新打包，解包比对 EXE 和说明文件。保留当前用户范围、组件 GUID 和注册表键路径。安装目录是 `%LOCALAPPDATA%\juejuncn_vpn-app`。以下为本次实测包，重复链接 MSI 可改变产品标识和摘要。两包未签名，仅供内部验证。

| 文件 | SHA-256 |
| --- | --- |
| `dist/juejuncn_vpn-0.1.1-windows-amd64-installer.msi`，5603328 字节 | `485a888dd5858180d243b11fd99d0b1eeb98fa6caa07a99d71c3a16651756774` |
| `dist/juejuncn_vpn-0.1.1-windows-amd64.zip` | `aeab019fee1d6441fc778342f596693cd29ab51483f112ef976d50b8d9031d43` |
| 升级基线 `juejuncn_vpn-0.1.0-windows-amd64-installer.msi` | `50ce5fefe84c78f0f629a35051149d73da759e7d28ebd7d1bb95a6e1c0538de1` |

初版在 `InstallInitialize` 后立即移除旧版。取消升级后旧文件、快捷方式和版本值均已恢复，但旧产品的升级登记丢失。使用原 MSI 重新登记并卸载，确认环境为空后重测。最终包将 `InstallExecute` 排在 `PublishProduct` 后，再执行 `RemoveExistingProducts`，均在 `InstallFinalize` 前。同一组件的 GUID、键路径及文件集合须保持兼容。更改组件布局时需重审这个顺序。

[隔离验收脚本](../scripts/acceptance/Test-WindowsInstaller.ps1) 在普通 VMware 用户下运行。首次故障试验在注册后拆分执行脚本，导致测试变换登记残留。指定匹配变换卸载并核实清空后，最终试验改为在 `InstallFiles` 后、创建快捷方式前引发错误。取消通过 Windows Installer 的进度回调返回 IDCANCEL。失败通过仅测试用 MST 执行到文件复制，再由类型 19 操作报错。两种情况均先见到磁盘上的 0.1.1 程序。交付 MSI 没有故障动作。

| 起点 | 取消 | 故障 | 用原包重试 | 成功后回切 |
| --- | --- | --- | --- | --- |
| 新建空目录 | 1602，核对无残留 | 1603，核对无残留 | 0，0.1.1 完整 | 卸载 0，恢复无安装状态 |
| 0.1.0 已安装 | 1602，旧版完整 | 1603，旧版完整 | 0，仅登记 0.1.1 | 卸载新版并重装原 MSI 均为 0，旧版完整 |

每步核对产品枚举、已安装状态、版本标记、程序版本、文件集合、开始菜单目标及文件摘要。升级回滚和主动回切均与旧版初始双文件 SHA-256 相同。最后卸载测试基线，旧包、初版和最终包的产品状态均为 -1。没有启动安装包内的应用。主动回切前先正常恢复系统接入、停止、退出、保存独立数据备份。卸载新版后使用原始校验通过的旧 MSI。此操作不回退账户数据。

```powershell
# 独立核对两份 MSI 的摘要后，在全新测试桌面运行
.\scripts\acceptance\Test-WindowsInstaller.ps1 -Previous .\old.msi -Candidate .\new.msi -PreviousHash $oldHash -CandidateHash $newHash
```

## 31 分 10 秒切页及电源恢复

只操作 `D:\VMware\Win10\Windows 10 x64.vmx`。使用 `D:\App\VMware\vmcli.exe` 启动、查询和恢复。临时投递仅绑定 VMnet8，白名单限指定来宾，脚本和程序均先核对摘要。未改宿主网络、其他虚拟机或保留的 PnP 设备。未使用真实订阅。

- 10:49:24 UTC 启动 `production,m1smoke` 隔离构建，使用当时的 `3aa89a5` 桌面和独立空数据目录。临时同源脚本约每五秒点击下一个导航按钮，800 毫秒后核对当前导航、标题和正文二级标题，并统计恢复警告、脚本错误、未处理拒绝和 console.error。计数仅写数字。脚本、计数处理和隔离目录均未进入交付包。
- 11:20:40 UTC 汇总 1870 秒，370 次切换，顺序、页面与错误检查均无异常。最大采样间隔 22 秒，满 1800 秒后又切换 15 次，11 页全部覆盖，窗口可响应并正常关闭。
- 为同时验证自有接管，另用独立实例标识启动带新审批表的隔离构建。使用本次 Xray 合成计划，点击启动、确认、设置、预览接管和确认接管。设置页、回环端口 2080、WinINet 及代理事务一致。来宾 `shutdown /h` 返回 0，但没有观察到挂起或对应事件。来宾能力表仅提供 S1，S4 不可用，未改休眠设置。
- 11:16:12 UTC 调用 Windows `SetSuspendState(Suspend)`。`vmcli Power query` 两次确认 suspended，执行 `Power Start` 后为 on。11:16:34 返回成功，Kernel-Power 42 的目标和实际状态值均为 2，即 S1。醒后重进设置仍显示本应用已接管，回环目标和自有事务都在，默认连接标志 3、ProxyEnable 1。通过界面恢复后事务清除，停止并退出。最终核对标志 1、ProxyEnable 0、无代理服务器或 PAC，自动检测关闭。**实测为系统睡眠和 VMware 挂起恢复，S4 磁盘休眠受阻。**

## 验证边界

宿主 `gofmt -l .` 无输出，`go test ./... -count=1` 通过 13 个包，`go vet ./...` 通过。前端 `npx tsc --noEmit`、`npm run build`、`npm test` 通过，10 个文件共 128 项。未提供 macOS 或 Linux 桌面环境，原生安装、升级回切、切页和电源恢复均阻塞。
