# Windows 分享链接别名与 SNI 预览验收

2027-01-02。起始工作区干净，`HEAD`、`origin/main` 均为 `0828e94`。修复提交 `3e5735c` 已推送至 main，CI `53299200457` 记录时运行中。验证仅使用合成链接，未读取或请求真实订阅，未连接出站节点。

## 复现与修复

修复前，VLESS TCP TLS 链接同时给出相同的 `sni` 和 `servername`，预览仍报 `invalid_input (node 1 servername)`。原先的 `option` 遇到第二个别名即报错，只消费最后一个键。gRPC 同时提供两种写法还会残留 `host` 或 `path`，导致传输校验失败。

- 逐个读取并消费所有别名，规范化后相同只使用一次。冲突提示只包含预定义字段名，不回显字段值。重复出现同一个查询键仍然拒绝，凭据仍按原始解码值区分大小写。
- `sni`、`peer`、`servername` 统一域名大小写和 IP 写法。SNI 复用 `catalog.Server` 校验，允许符合现有公网地址规则的 IPv4、IPv6，拒绝单标签域名、本机名、非法字符、回环、私有和保留地址。路由规则等处的 `Domain` 校验不变。
- gRPC 将 `host` 和 `authority` 合并到 authority。路径作为服务名时沿用去掉一个前导斜杠的规则，服务名区分大小写。其他传输继续执行各自的字段限制。`fp` 和 `client-fingerprint` 按小写比较，仍校验指纹支持列表。
- 跳过证书校验的链接继续阻断整批提交，包括仅保留有效节点的预览。Xray 和 mihomo 的 TUN 继续禁用。

## 离线验证

- `gofmt -l .` 无输出，`go test ./... -count=1` 通过。新增回归测试覆盖同值、异值、单字段、IPv6 等价写法、错误类型、证书拒绝及 VMess 和 Clash 输入。另复跑 `TestSubscriptionMatrix`、`TestManagedTunXrayAndProxy` 和 `TestTunExplicitApprovedDialect`，均通过。
- 前端源码未改动。在 frontend 执行 `npx tsc --noEmit`、`npm test` 和 `npm run build` 均通过，10 个测试文件共 129 项。
- 用 `build/windows/candidate.ps1 -Action Build -Version 0.1.1 -Arch amd64` 构建生产程序。仅通过 vmcli 操作指定的 Win10 x64 来宾。正常退出上一版，保留原 EXE 备份，在已有用户安装目录替换 EXE 并重新启动，MSI 登记版本不变。来宾回读 SHA-256 与构建产物一致，均为 `C3543E15E3039B30BC3EBF34553EEB3B74D2AB9562FB81A8B95D7DC5FE05F666`。

## 来宾导入页实测

使用“一次性导入”及“分享链接”，在配置正文填入 VLESS TCP TLS 假链接。通过 Windows UI 自动化核对新增和不支持计数、确认按钮、完整链接或拒绝原因。

| 输入 | 新增 | 不支持 | 页面结果 |
| --- | ---: | ---: | --- |
| 同时带相同的 sni 和 servername | 1 | 0 | 出现确认导入，链接逐字匹配 |
| 上述同值链接、只带 sni、只带 servername，三个不同的合成域名 | 3 | 0 | 出现确认导入，三条链接均逐字匹配 |
| sni 和 servername 不同 | 0 | 1 | vless / tcp · servername · 与 sni 字段的值冲突。无确认按钮 |
| 同值链接再带 insecure=1 | 0 | 1 | vless / tcp · insecure · 禁止跳过证书校验。无确认按钮 |

成功预览均已取消，未保存配置，拒绝结果已清空。临时投递仅绑定 VMnet8 宿主地址并限制来源为指定来宾，验证后已关闭。来宾 WinINet 默认连接标志为 1，ProxyEnable 为 0，无代理服务器或 PAC，仅直连且自动检测关闭。未操作其他虚拟机、宿主网络或留存的非在场 PnP 设备。
