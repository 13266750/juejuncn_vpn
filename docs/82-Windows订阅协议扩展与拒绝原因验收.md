# Windows 订阅协议扩展与拒绝原因验收

2027-01-02。开始时工作区干净，`HEAD` 与 `origin/main` 同为 `1bdff1e`，基线 CI `53290675737` 成功。实现提交 `a557c16` 已推至 main，CI `53295734277` 记录时运行中。全程使用合成输入，未请求真实订阅，也未向远端节点发起认证。

## 从输入到可启动的出站

原先分享链接、Clash 字段白名单和连接校验只允许早期协议子集，部分生产版本只开放 Trojan。宿主还只保留错误代码和计数。现在按相同的连接模型校验两种输入，在实际选中节点及路由引用间求兼容内核的交集，再检查已选精确版本的能力。未选中的节点不阻断当前计划。旧版审批和 TUN 门禁不变。

| 合成样本 | sing-box 1.14.13 | Xray 26.12.31 | mihomo 1.19.36 |
| --- | --- | --- | --- |
| VLESS、VMess、Trojan 的 TCP、WebSocket、TLS、普通 gRPC | 支持 | 支持 | 支持 |
| gRPC 指定 authority 或 multi 模式 | — | 支持 | — |
| XHTTP，含 SplitHTTP 别名 | — | 支持 | — |
| HTTPUpgrade | 支持 | 支持 | — |
| VLESS TCP + REALITY + Vision | — | 支持 | 支持 |
| VLESS REALITY，未指定 Vision，实测 XHTTP | — | 支持 | — |
| Shadowsocks 传统三种 AEAD | 支持 | 支持 | 支持 |
| Shadowsocks 2022 三种方法 | 支持 | — | 支持 |
| TUIC v5、Hysteria 1、Hysteria 2、AnyTLS | 支持 | — | 支持 |
| WireGuard 单对端用户态出站 | — | — | 支持 |

表中横线表示客户端不生成该组合。gRPC 保留服务名，XHTTP 保留路径、主机和模式。HTTPUpgrade 与 WebSocket 分别编码。保留 `aes-128-gcm`、`aes-256-gcm` 和 `chacha20-ietf-poly1305`。新增 `2022-blake3-aes-128-gcm`、`2022-blake3-aes-256-gcm` 和 `2022-blake3-chacha20-poly1305`，逐段校验 Base64 解码长度，分别为 16、32、32 字节。

Hysteria 1 需要认证和上下行 Mbps，TUIC v5 需要 UUID 与口令。WireGuard 需要本地隧道地址、私钥和对端公钥，可选预共享密钥、MTU 和三字节 reserved。私钥与预共享密钥只通过受保护记录中的凭据字段读写，原有分享链接明文展示和本机保存行为不变。UDP 出站沿用 UDP 可用性门禁。未引入第三方源码、新驱动或额外权限。Xray 与 mihomo 的 TUN 继续禁用。

## 拒绝与预览

逐来源列出条目序号、协议、传输、字段和本地中文原因。保留新增、重复、不支持和失效引用计数。完整失败与用户明确选择只保留有效项的预览都显示明细。未知协议、无法表达的字段、无效密钥和错误传输不能成为已导入节点。证书校验跳过会阻断整次提交，即便勾选仅保留有效节点。未识别的扩展键统一显示为 `unknown`，不回显原始键值、认证字段内容或解析异常。

## 验证记录

- `gofmt -l .` 无输出，`go test ./... -count=1` 通过。覆盖分享与 Clash 等价性、整批 Base64 输入、服务名去重、版本门禁、UDP 和 TUN 拒绝、受保护存储往返、错误详情与明文展示边界。
- `wails3 generate bindings -ts -i -noevents` 重生绑定。在 frontend 执行 `npx tsc --noEmit`、`npm test` 和 `npm run build` 均通过，10 个测试文件共 129 项。
- 仅使用指定 Win10 x64 来宾，通过 vmcli MKS 操作。临时投递服务只绑定 VMnet8 并限制到该来宾，已关闭。按仓库精确审核的 SHA-256 复核三份官方发行包，来宾再核对文件摘要。所有合成出站均经默认出口或规则引用。sing-box、Xray、mihomo 分别生成 22、20、21 个出站，各自通过配置预检并启动。按进程检查本机回环 TCP 监听分别为 1、2、1 个，测试进程随后停止。此项验证配置可启动，未验证真实节点连通或吞吐。
- 通过 `build/windows/candidate.ps1 -Action Build -Version 0.1.1 -Arch amd64` 构建生产程序。来宾正常关闭旧程序，保留原 EXE 备份，在现有用户安装目录替换 EXE，未改变 MSI 登记版本。重新启动后回读 SHA-256 为 `1E94A1977B1551254078EA37B9341946DA3D773E9A13264CFE394E492C6EC6FE`。
- 在实际导入页一次粘贴 VLESS gRPC、Trojan SplitHTTP、Shadowsocks 2022、TUIC、AnyTLS 五条假链接。确认框可见且五条完整链接均逐字匹配，取消后未保存。第二次预览返回三条拒绝记录，UI 自动化逐项核对 `trojan / grpc / insecure`、`ssr / tcp / protocol`、`tuic / udp / allowInsecure`，无确认导入按钮。画面另核对禁止跳过证书校验提示。前端测试核对各行完整中文原因。
- 最终 WinINet 默认连接标志 1，ProxyEnable 为 0，无代理服务器或 PAC，仅直连，自动检测关闭。未操作其他虚拟机、宿主网络或留存的非在场设备。
