# M2 Xray 真实预检修正记录

Item 474 · Windows x64 · [预检矩阵和 VM 操作说明](56-M2-VM真实预检测试说明.md)

## 六个场景为何一起失败

协调者在隔离 VM 中用旧测试程序检查了两核各六项。sing-box 1.14.13 六项退出 0，用时 45–251 ms。Xray 26.12.31 六项退出 23，用时 28–143 ms。旧程序丢弃了输出。上游 [run 命令](https://github.com/XTLS/Xray-core/blob/v26.12.31/main/run.go#L90-L100) 在配置加载或实例构建失败时都可能返回 23，退出码本身无法定位到字段。

逐项核对官方标签后，确认六份旧配置均使用了该版本明确拒绝的出站结构。[出站构建器](https://github.com/XTLS/Xray-core/blob/v26.12.31/infra/conf/xray.go#L352-L374) 会调用对应协议的构建方法，后者只要发现旧包装字段就会报错。M1 的最小用例只用 `freedom` 出站，不经过这四种解析器。

| 受影响的 Xray 场景 | 上游拒绝的字段 | 新版直接写入 `outbounds[].settings` 的字段 |
| --- | --- | --- |
| vmess-ws-tls | [VMess 的 vnext](https://github.com/XTLS/Xray-core/blob/v26.12.31/infra/conf/vmess.go#L105-L122) | address、port、id、security |
| vless-tcp-tls、vless-reality-vision | [VLESS 的 vnext](https://github.com/XTLS/Xray-core/blob/v26.12.31/infra/conf/vless.go#L223-L244) | address、port、id、encryption，Vision 另写 flow |
| trojan-tcp-tls、mixed-routing 的默认出口 | [Trojan 的 servers](https://github.com/XTLS/Xray-core/blob/v26.12.31/infra/conf/trojan.go#L20-L35) | address、port、password |
| shadowsocks-aes-256-gcm、mixed-routing 的第二出口 | [Shadowsocks 的 servers](https://github.com/XTLS/Xray-core/blob/v26.12.31/infra/conf/shadowsocks.go#L181-L195) | address、port、password、method |

[26.12.22 的同名解析器](https://github.com/XTLS/Xray-core/tree/v26.12.22/infra/conf) 也拒绝这两种旧包装。上述结论来自官方源码与实际生成结构的对照。旧 VM 未留下原始错误，新版仍需在 VM 复测。

## 配置、启动和诊断

- `internal/render/xray.go` 只生成扁平单端点配置，直连与拒绝的 settings 仍为空对象。此处更新了 [架构设计 §5.3](47-自管内核客户端架构设计.md) 中的旧版字段映射。保留回环 HTTP 和 SOCKS、严格 TLS、WS、REALITY、首出站默认动作、AsIs 路由、禁用访问日志与观测门槛。未新增版本准入或降级重试。
- `internal/importer/native.go` 可读取新格式和旧版单服务器、单用户输入。逐层检查未消费字段，拒绝混合布局、多身份和越权选项。输入仍锁定 Xray，重新生成时统一使用新结构。
- M1 与 M2 的参数均为 `run -test -config` 加单个绝对配置路径。M1 在程序目录执行，M2 按 §8.2 保留每例独立的私有工作目录。用系统 API 取得并校验 Windows 目录，仅传 `SystemRoot` 与 `WINDIR`。保留 10 秒超时，临时文件和目录清理失败只报告阶段。环境差异没有被认定为退出 23 的原因。
- `internal/render/m2real_windows_test.go` 用两个独立写入器并行排空标准输出和错误流。每路最多保留 300 字节滑动窗口，超出 8 KiB 的整行丢弃并继续排空。每行结束时清空原文字节。只有预检非零、等待出错或超时才追加 `stdout` 与 `stderr` 固定代码，含阶段标签合计不超过 600 字节。无内容、未识别及超长行分别标记为 `empty`、`unrecognized` 和 `oversize`。不回显原始行、系统错误、路径、认证内容或配置。

## 离线验证和交付

修复前，新增的结构断言在六个 Xray 场景中全部失败，原生导入也拒绝扁平设置。修复后，`TestM2ScenarioConfigs` 复用原有 12 个合成场景，离线核对生成、Xray 字段和回读。真实预检入口仍只在 `windows && amd64 && m2real` 下编译。诊断测试覆盖逐字节写入、跨窗口匹配、无末尾换行、弃用警告、合成路径和凭据、控制字符、配置片段、超长行及双路总长度。

| 本机命令 | 结果 |
| --- | --- |
| `gofmt -l .`、`git diff --check` | 无输出 |
| `go build ./...`、`go vet ./...`、`go test ./... -count=1` | 全部通过 |
| `go vet -tags m2real ./internal/render` | 通过 |
| `go test -tags m2real ./internal/render -run '^TestM2(DiagnosticLimits\|DiagnosticRedaction\|ScenarioConfigs)$' -count=1` | 仅运行离线用例，通过 |
| `go test ./internal/importer ./internal/render -shuffle=on -count=3` | 通过 |
| `go test -race ./internal/importer ./internal/render -count=1` | 本机启用 CGO 和 GCC 后通过 |
| `go test -c -tags m2real -trimpath -buildvcs=false -o $bin ./internal/render` | 已覆盖文档 56 指定的仓库外文件，Windows amd64，8,623,104 字节 |

本机未执行真实内核、联网测试、代理或 TUN。协调者按文档 56 在隔离 VM 中重跑同一矩阵，确认两核各六条 `checkExit=0` 且 `stage=passed`，无跳过、超时或清理失败。若仍失败，回传场景、版本、退出码、阶段和固定诊断代码即可。通过预检仅证明配置被该版本接受，连接、转发及控制面隔离另行验收。
