# Windows TUN 交接（2027-01-02）

## 当前总目标与验收标准
在指定 Win10 来宾上，以受监督进程启用前后差分核对四项对象。验收覆盖正式启用、双栈收发、按对象清理、强杀后重开恢复，以及宿主和来宾网络无差异。

## 已完成改动清单
实现已提交并推送至 main 的 `0b1e0f8`。详见 [复测记录](docs/76-Windows受监督sing-box差分归属与强杀恢复.md)。

- `approvedVersions` 限定发行资产，`withTun` 选择 gvisor 保持监听约束。
- `BeforeTunResume`、`Capture`、`creationWindow.attribute`、`verifyTun` 核对挂起进程、两次网络快照、存活代次和监听。
- `networkSnapshot`、`openWintun`、`probeTraffic`、`RemoveOwned` 处理对象身份、双栈 DNS 往返和按 PnP 实例清理。
- `tunConfigIdentity`、`recoverTunConfig`、`cleanTun` 只回收已验证的输入与事务。回归测试包含 `TestSupervisedDelta`、`TestM75ProtectedGate`。

- `docs/76-Windows受监督sing-box差分归属与强杀恢复.md`
- `internal/corestore/official.go`
- `internal/corestore/production_test.go`
- `internal/engine/lifecycle.go`
- `internal/engine/native_windows.go`
- `internal/engine/process.go`
- `internal/engine/supervisor.go`
- `internal/host/m75real_windows_test.go`
- `internal/host/managed.go`
- `internal/host/managed_platform.go`
- `internal/host/managed_tun_recovery.go`
- `internal/host/production_vm_windows_test.go`
- `internal/host/tun_config_other.go`
- `internal/host/tun_config_windows.go`
- `internal/platform/tun/device_windows.go`
- `internal/platform/tun/elevation_other.go`
- `internal/platform/tun/elevation_windows.go`
- `internal/platform/tun/network_windows.go`
- `internal/platform/tun/ownership_windows_test.go`
- `internal/platform/tun/traffic_windows.go`
- `internal/platform/tun/tun.go`
- `internal/render/tun.go`
- `internal/render/tun_test.go`

## 已运行验证与真实结果
`gofmt -l .`、`git diff --cached --check` 无输出。`go test ./... -count=1` 12 包通过，`go vet ./...`、`go vet -tags m1real,m6real ./internal/host ./internal/corestore` 通过。来宾双栈证据齐全，正常开关通过，强杀退出 76 后再次启动实际清除了断开的同一设备、原配置与事务。宿主和来宾七项差异为 0，来宾仅直连、自动检测关闭，驱动 Stopped，投递和测试窗口已清理。初次 system 栈报 `unexpected_listener`，第一轮旧回执报 `tun_cleanup_pending`。

## 未完成事项与下一步第一条指令
1. 运行 `gh run list --branch main --limit 2` 核对主线和实现提交的 CI，后者运行编号为 `53270828277`。若仍在排队或运行，记录状态。
2. 本轮功能验收已结束。若需复查旧设备，先读第 76 篇的保留项，证据不足继续保留。

## 关键约束与已排雷结论
只操作指定来宾，不改宿主网络，不删除锁，不凭别名或推导出的 GUID 删除。旧设备为非在场记录，旧接口摘要含已消失的运行期属性，无法安全复核。来宾专属目录只保留 `C:\M76-Verify\app76\state\tun-transaction.json`。不要重用这份旧回执授权新清理。Xray 和 mihomo、未审批包、未提升或不受保护的目录仍被拒绝。
