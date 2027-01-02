# Windows x64 第三内核 mihomo

承接 [双核选择](47-自管内核客户端架构设计.md) 与 [生产审批](71-Windows双内核生产审批与验收.md)，基线 `e5b3612`。mihomo 由客户端按需下载，单独安装为子进程，仓库与桌面安装包均不包含其源码或程序。

## 发行来源与信任边界

核对 [MetaCubeX 正式发布 v1.19.36](https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.36) 和 [GitHub 发布元数据](https://api.github.com/repos/MetaCubeX/mihomo/releases/tags/v1.19.36)。发布说明未列 ZIP 内部路径，宿主对照发布资产的摘要后直接检查了 ZIP 中央目录。

| 项目 | 实测值 |
| --- | --- |
| 标准 Windows amd64 ZIP | `mihomo-windows-amd64-v1.19.36.zip` |
| 资产 ID 与字节数 | 934760264，24,829,029 字节 |
| 发布资产 SHA-256 与实测 SHA-256 一致 | `be7d4d65be38412824e1e2b0a416ca05ddacaaf74153756b4f0b7285c678cde7` |
| 唯一根目录文件 | `mihomo-windows-amd64.exe`，67,503,104 字节 |

- 只发现规范 `vX.Y.Z` 正式标签和精确标准文件名。草稿、预发布、源码、其他平台、架构及 compatible、指令集和 Go 变体不入选。使用 GitHub Release 资产的 `sha256:` 摘要，本标签没有单独的校验清单。缺摘要、无效摘要、重复或错配资产、未知标签和同版本换包均不能安装。
- 沿用 `corestore` 的官方 HTTPS 直连、跳转域限制和安装前标签复核。下载必须大于零、不超过 512 MiB，限时 10 分钟，可取消。先核对实收大小和 SHA-256，再检查 ZIP 路径、条目数与 PE 架构。三核按固定顺序加锁，独立清单与版本目录，选用和启动时复核审批及完整性。
- 生产审批限定 `windows/amd64`。保留 sing-box 1.14.13 和 Xray 26.12.31 的原始资产及能力。新版本只显示候选，不能因远端更新自动获准。

## 配置、选择与运行

分享链接与 Clash YAML 继续走原有导入校验。sing-box JSON 与 Xray JSON 保留各自格式锁。只有默认出口与启用规则引用的已选节点参与求交。自动模式保留可适用的上次成功选择，否则优先现有的合格 sing-box、Xray，再考虑 mihomo。手动指定时缺版本或能力直接阻断。

| 协议 | 输出范围 |
| --- | --- |
| VMess | AEAD、alterId 0、auto、TCP 或 WS，保留 TLS、服务器名和 ALPN |
| VLESS | TLS、TCP 或 WS，REALITY Vision 仅 TCP，保留 flow、客户端指纹、公钥、短标识和服务器名 |
| Trojan | 内置 TLS，保留 SNI、ALPN、TCP 或 WS 路径与 Host |
| Shadowsocks | 仅原有三种 AEAD 算法，映射到 ss 的 cipher |
| Hysteria2 | 单端口、内置 TLS、SNI 和 ALPN，需要本地 UDP 套接字可用。回环测试不发送数据，不能证明外网 UDP 可达 |

不导入 TUIC、WireGuard、Snell、AnyTLS 等其他协议。域名、后缀、CIDR 按原顺序生成，IP 条目使用 `no-resolve`，保留 DIRECT、REJECT 和 MATCH。仅输出受控 JSON，无原生配置透传、管理接口、TUN、提权或驱动安装。

核心管理分栏查询、安装、手动选版。首页先预览再启动或切换。mihomo 使用独立的 IPv4 回环混合入口 `127.0.0.1:2082`，与其他内核已配置端口冲突或被占用即阻断。选版用 `-v`，预检用 `-t -d <本次目录> -f <配置>`，运行去掉 `-t`。配置和 cache.db 只在本次私有目录内，清理核对文件身份。复用单进程监督、Job Object、监听归属检查、HTTP 与 SOCKS5 握手、崩溃撤销和停止清理。系统代理仍需单独确认，仅接受当前代次验证过的 HTTP 入口。

## Windows 10 x64 来宾验收

使用指定 VMX 的 MKS，普通用户、空目录，临时 HTTP 仅绑定 VMnet8，仅向指定来宾交付验收程序和脚本。来宾核验程序摘要。候选阶段仅用本地临时 Go overlay 为候选构建加入上表的精确记录与对应能力，正式源码审批表保持原样。其余下载、安装、检查和启停代码相同。没有引入运行时审批开关或直接提供 ZIP。

```powershell
go build -tags production -trimpath -buildvcs=false -ldflags="-H windowsgui -s -w" -o bin/desktop.exe .
go test -c -tags production -trimpath -buildvcs=false -o bin/verify72.exe ./internal/host
```

在来宾全新 `%USERPROFILE%\Release72` 目录中只放 `verify72.exe`，确认仅直连且没有其他核心。验收调用与桌面共用的生产服务和监督器，不操作 WebView。可选 DNS 仅作用于测试进程，沿用上次验收的实时公共解析。

```powershell
$env:RELEASE72_VM = 'windows-amd64'
$env:RELEASE72_DNS = '223.5.5.5'
.\verify72.exe '-test.v' '-test.run' '^TestProductionVM$' '-test.count=1' '-test.timeout=16m'
```

**验收通过。** 候选构建前两次下载超时，其中一次触发 10 分钟总限时。第三次完成完整流程后，才把该精确资产及能力写入正式审批。随后移除 overlay，用上面的 production 命令重新编译。正式复测前两轮遇到直连超时、GitHub 不可用和 API 限流，未进入启动。核对来宾 API 剩余次数为 0，等待重置后在全新目录重跑，第一次下载即成功，`TestProductionVM/mihomo` 通过，退出码 0。

| 正式服务链路 | 来宾证据 |
| --- | --- |
| 发现、标签复核、下载、安装 | 稳定列表中只有 1.19.36 获准。安装后仍未选用，显式选用与版本检查通过 |
| 预检与启动 | 合成 Clash 样本包含 VMess WS、VLESS REALITY Vision、Trojan、Shadowsocks 和 Hysteria2，计划解析出 5 个出口，兼容集仅 mihomo |
| 入口和权限 | 刷新后 Ready、手动模式、HTTP 与 SOCKS 均为 127.0.0.1 的 2082 端口。独立枚举三核进程合计 1，TUN 预览返回 `tun_unavailable` |
| 停止与清理 | 三核进程合计 0、入口证据清空、回环连接明确拒绝。运行配置和缓存无残留，清理并复查本次目录不存在，关闭临时服务 |

来宾前后 `ProxyEnable=0`，默认连接标志为 1（仅直连，自动检测关闭）。宿主网络未改。没有实际接管系统代理、启用 TUN 或连接真实节点。系统代理目标和恢复使用离线替身测试，来宾结果只证明配置可解析、进程与本机入口可用，不代表远端认证或吞吐量。

## 离线回归

- `gofmt -l .` 无输出，`go test ./... -count=1` 通过 12 个有测试的包。覆盖正式与伪造资产、协议字段、混合路由、格式锁、错误端口、就绪失败、崩溃、代理目标及 TUN 拒绝。
- `go build ./...`、`go vet ./...`、`go vet -tags m1real,m6real ./internal/corestore ./internal/host` 与 `git diff --check` 通过。
- `wails3 generate bindings -ts -i -noevents` 更新恢复预览的选版字段。前端 `npx tsc --noEmit`、`npm test`（10 文件 118 项）与 `npm run build` 通过。页面测试覆盖独立查询、下载、选用、首页指定 mihomo、启动和停止。
