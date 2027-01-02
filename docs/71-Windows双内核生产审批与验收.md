# Windows x64 双内核生产审批与验收

接续 [隔离 VM 验收](68-M6-B-隔离VM最终验收.md)、[WinINet 复测](69-M6-B-WinINet吊销检查复测.md) 和 [TUN 取证复核](70-Windows-TUN原生只读取证.md)，基线 `799eb5c`。此前的测试注册表只提供这两个版本的验收记录，本次单独核对官方标签、资产和生产路径。审批范围不覆盖其他版本、平台或 TUN。

## 正式构建中的审批范围

| 内核与标签 | 官方 Windows x64 ZIP | GitHub 资产 ID | 字节数 | SHA-256 |
| --- | --- | ---: | ---: | --- |
| [sing-box v1.14.13](https://github.com/SagerNet/sing-box/releases/tag/v1.14.13) | `sing-box-1.14.13-windows-amd64.zip` | 977324468 | 31412280 | `1f26cda2c91e9b295ca9d19d593bfa31cc42265638c36df7c0d24400d22eab11` |
| [Xray v26.12.31](https://github.com/XTLS/Xray-core/releases/tag/v26.12.31) | `Xray-windows-64.zip` | 976034009 | 17187063 | `541f954e95784443e84a0fe5fd09d636d139e155273b095cd810adc008bcd4b3` |

- `internal/corestore/official.go` 只在 `windows/amd64` 返回上述两项。按种类、规范版本、ID、大小和摘要精确匹配。查询仍只展示固定官方仓库的稳定发布，安装前复查原标签、资产名和下载地址。保留原有直连、重定向限制、实际字节数、SHA-256、ZIP 安全解包和 PE 架构检查。重发同名包、更新上游版本或更改前端能力字段均不会取得审批。
- `Installed`、`SetActive`、`Active` 和 `Program.Pin` 重新按生产表核对资产。安装后仍须手动选用，选用时核验程序版本。带标签的 VM 注册表独立维护测试审批，旧的测试凭据缺少大小时须重新生成。
- `internal/host/managed_apply.go` 仅为这两个已经核验的种类与版本组合提供 Trojan、TLS、路由、拒绝规则四项渲染能力。未开放其他协议、观测或 TUN。没有改变代理接管与恢复逻辑、驱动、服务或提权路径。

## 同一隔离 VM 的复现方法

宿主在 Windows x64 工作副本中编译。桌面程序与验收程序使用相同的生产注册表和默认宿主选项，均不带 `m1real`、`m6real`。验收程序调用实际服务接口，不启动 WebView。

```powershell
go build -tags production -trimpath -buildvcs=false -ldflags="-H windowsgui -s -w" -o bin/desktop.exe .
go test -c -trimpath -o bin/verify.exe ./internal/host
```

仅在授权的 VMware Windows 10 x64 来宾内使用普通账户。确认仅直连、自动检测关闭，无其他内核和待恢复事务。将核对过 SHA-256 的 `verify.exe` 单独放入全新 `%USERPROFILE%\Release71`。不投递 ZIP、配置或预制清单。

```powershell
Set-Location -LiteralPath (Join-Path $env:USERPROFILE Release71)
$env:RELEASE71_VM = 'windows-amd64'
$env:RELEASE71_DNS = '223.5.5.5'
.\verify.exe '-test.v' '-test.run' '^TestProductionVM$' '-test.count=1' '-test.timeout=16m'
$LASTEXITCODE
```

默认 DNS 下第一次发现 sing-box 后下载报 `timeout`，第二次为 `github_unavailable`，再用新的空目录重复请求同一标签四次仍超时。来宾对同一个 GitHub 发行 URL 的独立直连检查也出现连接超时，换用公共 DNS 的实时答案后 TLS 连接成功并收到官方 302。上面的 `RELEASE71_DNS` 仅在已通过来宾和目录检查的测试进程内选择 DNS 服务器，可省略以使用默认解析。没有固定 IP 答案、覆盖 HTTP 客户端、代理下载、绕过证书校验或更改系统 DNS 配置。验收程序遇到超时或 GitHub 不可用时最多尝试四次，每次重新查询和确认同一精确标签。此重试仅在测试内执行。


## 来宾实测结果

同一台 Windows 10 x64 来宾，普通账户，空仓储，单次执行 `TestProductionVM`，明确显示 PASS，退出码 0。只导入一个合成 Trojan 节点，未连接外部业务节点。

| 项目 | sing-box 1.14.13 | Xray 26.12.31 |
| --- | --- | --- |
| 正式列表、标签复核、下载和安装 | 前两次下载超时，第 3 次成功 | 第 1 次成功 |
| 安装后未自动选中，显式选用与版本核验 | 通过 | 通过 |
| 预览、启动、刷新及独立进程枚举 | 手动模式 Ready，混合入口可用，进程 1 个 | 手动模式 Ready，HTTP 和 SOCKS 入口可用，进程 1 个 |
| 请求 TUN 启用预览 | `tun_unverified`，无预览 | `tun_unavailable`，无预览 |
| 停止、核对旧端口与进程 | 进程 0，回环试连明确拒绝 | 进程 0，两个回环端口试连均明确拒绝 |

使用指定 VMX 对应的 MKS 控制台，临时文件服务只绑定 VMnet8 并只接受该来宾的请求。验收前后 `ProxyEnable=0`，默认连接标志为 1（仅直连、自动检测关闭）。退出后核对两个内核和验收程序均无进程，无代理或 TUN 事务及运行配置。核对路径和重解析点后移除专属目录，复查不存在并关闭宿主临时服务。没有接管系统代理、启用 TUN、提权或修改宿主网络。验收限正式服务链路，未操作桌面 UI，未测升级目录、第三方订阅或真实节点认证。

## 离线回归

- `TestProductionApprovals` 以独立的官方元数据样本验证精确审批、平台限制、更新版本拒绝、身份变动与短响应拒绝。`TestProductionRejectsForeignInstall` 用合成 ZIP 和独立的测试审批走完安装、选用、锁定，再用正式注册表重开，拒绝同版本不同包及未知版本的安装、选用和运行。
- `TestProductionManualPlan` 用模拟监督器和默认渲染能力验证两核手动启停、跨种类及非规范版本拒绝、TUN 无预览。`TestManagedTunGate/no_ownership_source` 仍拒绝归属不足。
- `gofmt -l .` 无输出，`go test ./... -count=1` 通过 12 个有测试的包。`go build ./...`、上述生产桌面编译、`go vet ./...`、`go vet -tags m1real,m6real ./internal/corestore ./internal/host` 和 `git diff --check` 均通过。前端 `npm test` 通过 10 文件 116 项，`npm run build` 通过。远端 CI 以推送后的运行编号单独核对。
