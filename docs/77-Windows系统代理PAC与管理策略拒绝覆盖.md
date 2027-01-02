# Windows 系统代理遇到 PAC 或管理策略时拒绝覆盖

2027-01-02。承接[系统代理接入记录](61-M4-A-系统代理与登录启动接入记录.md)。指定 Windows 10 x64 来宾上，已保存和已启用的 PAC 均返回 `pac_configured`，禁止更改代理的策略返回 `policy_locked`。三次拒绝均未改变外部设置，也没有留下接管事务。正常接管、停止恢复、退出恢复和外部改动保护通过。

## 接管与恢复边界

- Windows 当前用户默认连接继续通过 WinINet 读取界面标志、实际标志和自动脚本选项。另在读取和写入前检查当前用户 Internet Settings 中的 `AutoConfigURL`。仅用两个字节区分空字符串与已有脚本，地址不进入快照、事务、日志或界面。即使默认连接标志仍为 1，也保护已保存的脚本。
- 先检查计算机和当前用户策略。Internet Explorer 的 Control Panel 下，`Proxy`、`AutoConfig`、`ConnectionsTab` 缺失或明确为 DWORD 0 才放行该项。Internet Settings 策略下，`ProxySettingsPerUser` 只接受未设置或 DWORD 1。显式指定代理、绕过列表、脚本或自动检测的管理设置仍拒绝覆盖。策略无法读取或类型异常时保守拒绝。应用不写策略，也不清除 PAC。
- 状态查询和接管预览返回同一分类。设置页显示“无法接管，已保留原设置”和本地短原因，不展示平台原文。无自有事务时不提供恢复操作。确认时重新读取原值。如果平台在首次调用原生写入前才拒绝，只清除本次准备记录，不对外部设置执行回滚。已经写入或持有事务时仍需核验归属，出现外部变更则保留记录，等待显式恢复。平台检查与操作系统写入之间仍存在并发窗口。

## 来宾实测

仅操作指定 Win10 来宾。宿主预编译测试程序，临时 HTTP 只绑定 VMnet8 并限制该来宾，来宾核对脚本和程序摘要。应用侧测试在普通桌面会话执行。测试控制器只为准备和移除临时策略提升权限。初始为仅直连、自动检测关闭，无 PAC、手动代理或本次使用的策略子键。

测试入口为 `internal/host/m77real_windows_test.go` 的 `TestM77ProxyVM`。使用合成配置、模拟内核和真实的托管协调器、系统代理适配器、WinINet 与私有事务目录。正常路径绑定真实回环监听。拒绝场景调用服务层的状态与预览，验证本地错误、无预览编号、没有活动或待恢复事务。拒绝前后对比 ProxyEnable、ProxyServer、ProxyOverride、AutoConfigURL、DefaultConnectionSettings 和 SavedLegacySettings。没有测试公网转发、真实内核启动或 WebView 显示。

| 来宾场景 | 观察结果 |
| --- | --- |
| 只保存合成回环 PAC 地址，默认连接标志 1 | `pac_configured`，脚本保留，六项相同 |
| 用 WinINet 启用同一 PAC，标志 5 | `pac_configured`，脚本与启用标志保留，六项相同 |
| 当前用户 Control Panel 下 `Proxy=1` | `policy_locked`，策略仍为 DWORD 1，六项相同 |
| 同一限制显式关闭，`Proxy=0` | 可接管，停止后恢复原快照，策略仍为 DWORD 0 |
| 无 PAC 和策略，分别执行停止、退出 | 两次接管均回读到本机目标，两次恢复均与直连原快照一致，事务消失 |
| 接管后由第二个回环监听模拟手动改值 | 恢复返回 `proxy_recovery_required`，外部值不变。测试控制器核对并撤销自己的改值后，显式恢复成功 |

七次测试进程均退出 0。每次只清理本次设置且仍然匹配的试验值。最终 ProxyEnable 为 0，默认连接标志 1，自动检测关闭，ProxyServer、AutoConfigURL、测试策略及新建的空策略子键均不存在。默认连接和旧版连接数据中均未发现测试脚本标记。无遗留事务或测试进程。来宾测试目录、宿主临时投递文件和 HTTP 服务已清理。

## 复测与本地验证

在隔离来宾的普通用户会话中，将已核验的程序置于全新 `%TEMP%\M77-Verify` 并以该目录为工作目录。每次单独准备表中对应环境。拒绝试验由外部控制器布置并比对原值，程序本身不会创建 PAC 或管理策略。停止、退出和外部改值试验会短暂写入真实系统代理，仅用于已核实的干净直连来宾。

```powershell
# 宿主编译
go test -c -trimpath -tags m1real,m6real -o bin/m77/probe.exe ./internal/host
# 来宾按场景选择 pac_configured、policy_locked、stop、exit 或 external
$env:M6_REAL = 'M6B-VM'
$env:M77_PROXY = 'pac_configured'
.\probe.exe '-test.run' '^TestM77ProxyVM$' '-test.count=1' '-test.v' '-test.timeout=25s'
```

Windows amd64、Go 1.26.0。下列命令通过，格式检查无输出。Go 全量测试 12 个有测试的包通过，前端 10 个测试文件共 120 项通过。离线用例还覆盖预览后与首次写入前出现拒绝、阻断期间保留原有恢复责任、策略值类型、界面脱敏和解除限制后重新读取状态。

```powershell
gofmt -l .
go test ./... -count=1
go vet ./...
go vet -tags m1real,m6real ./internal/host ./internal/platform/sysproxy
Set-Location frontend
npx tsc --noEmit
npm test
```

## 上轮收尾

已核对 `0b1e0f8` 的 CI `53270828277` 和 `e6e3b5c` 的 CI `53270899944`，前端、Linux、Windows、macOS 均成功。本次提交移除根目录交接文件。普通来宾会话无权删除上轮受保护的测试文件，提升权限后再次核对目录树及无重解析点，只删除了 `C:\M76-Verify` 及其中的旧测试回执。保留[第 76 篇](76-Windows受监督sing-box差分归属与强杀恢复.md)所述无法复核的非在场 PnP 设备。未重新启用 TUN，未操作其他虚拟机或修改宿主网络设置。
