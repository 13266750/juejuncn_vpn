# M6-B WinINet 吊销检查复测

接续 [隔离 VM 最终验收](68-M6-B-隔离VM最终验收.md) 第 2 项，基线提交 `19c0c07`。

**系统代理组复测通过。** 同一台 Windows 10 x64 来宾、同一固定目标、同一测试版 sing-box 1.14.13，WinINet 按系统设置访问 HTTPS 和 HTTP 均返回 204。生产审批表 `approvedVersions()` 仍为空。范围仅限系统代理组，未实启 TUN，未做原生 TUN 取证、远端节点认证、WebView 或其他验收组的复测。

## 根因和对照

原合成策略允许 `cp.cloudflare.com` 和回环直连，其他目的地最终落到 `MATCH,REJECT`。本次固定目标的已验证链有 4 张证书。3 张非根证书各给出 1 个 `c.pki.goog` 的 CRL 分发点，均无 OCSP 地址。接管后，按系统设置请求这些分发点全部得到 502，同机显式直连全部得到 200。代理本身可以转发固定目标的 TLS 请求，但测试策略拦截了完成吊销检查所需的请求。

| 同机运行 | WinINet HTTPS | WinINet HTTP | 混合入口独立 TLS | CRL 按系统设置 / 显式直连 | 代理组退出码 |
| --- | --- | --- | --- | --- | --- |
| 原规则，加入诊断并拆分断言 | 状态 0，错误 12057 | 204 | 204 | 3 组均为 502 / 200 | 1 |
| 仅增加精确 CRL 主机直连规则 | 204，错误 0 | 204 | 204 | 3 组均为 200 / 200 | 0 |
| 最终二进制，补齐分类提示和离线测试后重建 | 204，错误 0 | 204 | 204 | 3 组均为 200 / 200 | 0 |

三轮均通过外部改值不覆盖、显式恢复、流量接收计数增长、停止恢复和正常退出恢复。每轮均使用独立仓储，未清空系统证书缓存。上表记录主动请求的结果，未追踪 Windows 内部每一次取证调用。CRL 的 HTTP 200 只证明端点可达，吊销状态仍由 WinINet 判定。没有 OCSP 地址可测。若证书链变化，应重新核对分发点，不能自动放行证书声明的任意主机。

## 改动

- `internal/host/m6real_windows_test.go` 仅在代理组的合成配置中将 `DOMAIN,c.pki.goog,DIRECT` 放在最终拒绝之前。其余组继续使用原配置。WinINet HTTPS 和 HTTP 始终分别请求、分别断言，HTTP 成功不会覆盖 HTTPS 失败。保留原有证书检查和恢复路径。
- `internal/host/m6crl_windows_test.go` 在 WinINet 采样结束后，通过已核对的本机入口和正常 Go TLS 校验取得固定目标的证书链，再以 WinINet 默认设置和独立直连句柄分别读取允许的 CRL 端点状态。诊断请求不计入前面的流量证据，不输出完整分发地址或证书。只允许精确主机的 HTTP 地址，禁止重定向。按 [WinINet 错误定义](https://learn.microsoft.com/en-us/windows/win32/wininet/wininet-errors) 将 12057 显示为“证书吊销检查失败，无法确认吊销状态”，与 12170“证书已吊销”分开。
- 两个文件均仅用于 `windows && amd64 && m1real && m6real` 测试。托管接管依据监听归属和系统设置回读，恢复依据事务和设置比对，均不调用该公网探测。未改生产路径、用户策略、信任根、进程证书选项或前端。

## 复测命令

宿主 Windows x64 预编译。仅用与指定 VMX 匹配的 VMware MKS 控制台和绑定 VMnet8、只允许目标来宾取指定文件的临时只读 HTTP 服务。使用官方 GitHub 发行资产，宿主核对发行元数据中的 SHA-256，来宾核对交付文件，测试注册表再次独立查询元数据和核验 ZIP。

```powershell
go test -c -trimpath -tags sysproxyreal -o bin/proxy.exe ./internal/platform/sysproxy
go test -c -trimpath -tags m1real,m6real -o bin/m6b.exe ./internal/host
```

在授权快照以普通权限进入全新专属目录，内含上述两个程序和 `sing-box-1.14.13-windows-amd64.zip`。先确认无其他内核、代理或待恢复事务并记录基线。下列预检必须明确显示 PASS，跳过时停止。对照原规则时，在临时测试副本中让 `m6Proxy` 导入 `m6Input`，保留诊断和独立断言，重新编译。修复版使用 `m6ProxyInput`。

```powershell
Set-Location -LiteralPath (Join-Path $env:USERPROFILE M6B-Bin)
$env:M6_REAL = 'M6B-VM'
$env:M1_REAL_ROOT = Join-Path $pwd.Path vmstore
$env:M6_ONLY = 'proxy'
.\proxy.exe '-test.v' '-test.run' '^TestWindowsRealPreflight$'
# 确认预检 PASS 后执行
.\m6b.exe '-test.v' '-test.count=1' '-test.timeout=15m' '-test.run' '^TestM6VM$'
$LASTEXITCODE
.\proxy.exe '-test.v' '-test.run' '^TestWindowsRealPreflight$'
```

## 清理和离线回归

- 来宾最终预检 PASS，`ProxyEnable=0`、默认连接标志为 1（仅直连，自动检测关闭）。代理和 TUN 事务文件 0，辅助程序及内核进程 0。核对归属、路径、重解析点和剩余文件后移除整个专属目录，复查不存在并关闭测试终端。修复前后代理设置、网卡、路由和 DNS 快照一致。
- 宿主临时 HTTP 已退出，监听数 0。WinINet、WinHTTP、登录启动项、网卡、路由、DNS 六项与执行前比较差异 0。已删除宿主临时二进制、ZIP、诊断脚本、截图和基线摘要。
- `gofmt -l .` 首次仅列出未纳入版本库的临时证书探针，清理后无输出。`go test ./... -count=1` 通过 12 个有测试的包。`go test -tags m1real,m6real ./internal/host -run '^TestM6ProxyDiagnostics$' -count=1 -v` 通过，覆盖错误分类、规则隔离和分发地址限制。
- `go vet ./...`、`go vet -tags m1real,m6real ./internal/host ./internal/corestore ./internal/platform/sysproxy` 和 `git diff --check` 通过。未改前端，未运行前端测试。
