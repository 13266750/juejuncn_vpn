# 29 TUN 与断网保护权限提示修正记录

2027-01-01 · Item #452 · Windows x64 · Throne 1.5.0 windows64 · Throne-api v0.4.0

**同一次启动可以同时出现两项权限警告和两项肯定的能力读数。** 本次保留两路证据，在运行信息、接入面板和启用确认中标明权限风险。没有改变启用资格、上游调用顺序或网络行为。真实启用与断网保护效果仍未验收。

## 1. 复现与根因

复查[真机验收记录第 4 节第 1 条](28-真机验收执行记录.md#4-异常与复现)。两次独立运行均使用有效管理员组成员身份为假、中完整性的 Windows 基本用户受限进程。测试进程的 UAC 提升标志仍为真，与原记录第 4 条所述条件一致。该组合不能代表所有独立普通账户。

| 观察点 | 判定依据 |
| --- | --- |
| 启动前检查 | 1.5.0 的 [Preflight.cpp 第 7、8 项](https://github.com/throneproj/Throne/blob/1.5.0/src/engine/headless/Preflight.cpp#L680-L840) 在 Windows 检查已知管理员身份和已有的核心授权。TUN 先单独检查同目录的驱动库。身份与授权检查均未通过时，分别发出以 `Tun: unavailable:`、`kill switch: unavailable:` 开头、原因为 `neither Throne nor its core runs elevated` 的 `[WARN]`。这两项没有单独的机器错误码，退出 0 仍可携带警告 |
| 身份与核心自检 | [Windows_IsInAdmin](https://github.com/throneproj/Throne/blob/1.5.0/src/sys/windows/guihelper.cpp#L25-L31) 调用 `IsUserAnAdmin`。[KnownAdmin](https://github.com/throneproj/Throne/blob/1.5.0/src/global/Configs.cpp#L110-L141) 在进程缺少有效管理员身份时还可读取运行中的缓存。[CoreSupervisor](https://github.com/throneproj/Throne/blob/1.5.0/src/engine/supervisor/CoreSupervisor.cpp#L468-L479) 接收核心自检后更新它。核心的 [IsPrivileged](https://github.com/throneproj/Throne/blob/1.5.0/core/internal/rpc/system.go#L12-L29) 在 Windows 通过 [Elevated](https://github.com/throneproj/Throne/blob/1.5.0/core/internal/elevation/token_windows.go#L12-L20) 读取提升标志。受限身份下，这个标志和管理员组检查可不同 |
| 认证状态 | [Router.cpp 的能力计算](https://github.com/throneproj/Throne/blob/1.5.0/src/api/remote/Router.cpp#L126-L147) 使用上述已知值。TUN 还考虑上游是否配置为不请求权限，未知时可以为 `null`。断网保护先检查平台支持，Windows 在权限结果未知时可先返回支持。两项都包含运行环境判断，单凭肯定读数无法证明能建立隧道或成功阻断流量 |
| 本产品 | `internal/sidecar/client.go` 的 `project` 如实投影认证响应。原先 `internal/sidecar/probe.go` 的 `ParseCheck` 只累计警告数，业务与宿主没有这两项预检原因。因而 `available`、空 `enableIssue` 和没有权限提示可以同时出现。核心版本缺失及 `coreLine` 与本问题无关 |

就绪时和 3 秒后都观察到了差异。上游检查路径与本机受限身份足以解释该现象，未观察到等一次刷新就消失的情况。没有读取核心内部缓存，也没有通过真实写入推断最终权限。

资料依据另见 [API 规范的 Headless、Status、Kill switch 和模式切换](https://github.com/throneproj/Throne-api/blob/v0.4.0/spec/api.md)，以及本项目锁定版本的 `go doc github.com/throneproj/Throne-api.Capabilities`、`Status`、`Client.SetModes`。本工作区缺少 `work/throne-ref/sanitized/`，本次直接核对上述固定版本的官方源码、规范、SDK 文档与实测结果。

## 2. 补充契约

沿用[系统集成与权限](04-系统集成与权限.md)、[M3-A 的授权边界](14-M3-A实现与验证记录.md)、[M3-B2 的宿主接入](16-M3-B2实现与验证记录.md)和[M3-C 的流量接入](17-M3-C实现与验证记录.md)。

- `ParseCheck` 仅匹配第 1 节两种 Windows 警告的完整原因，兼容上游追加的授权过期说明及分号后的配置说明。缺库、其他占用、未知用语和非警告行不会触发权限提示。原始正文、修复建议和路径均不进入 DTO。
- 新增 `tunPrivilegeWarning`、`killSwitchPrivilegeWarning` 两个独立布尔字段。经 `Check`、`ProjectRuntime`、业务 `TunStatus`、宿主 `tunView` 到达 `TunStatus` 与 `TunChange.current`。桌面 `GetSnapshot` 从同一代预检投影。刷新和回读保留该代提示，换代后仅取新实例的证据。假值或旧宿主缺少字段仅表示没有识别到相应警告。
- `Access.tsx` 将可用性标为“上游报告可用”，另列冲突、配置、实际运行读数和保护状态。预检警告提示核对 Windows 管理员或服务授权，分别说明启用可能被拒绝及能力读数不能证明保护已生效。`App.tsx` 的运行信息给对应项目加注“预检提示权限不足”。确认启用时再次提示可能直连和拒绝后不会自动重新接管代理。
- 警告本身既不授权，也不阻止现有确认操作。未改变 `enableIssue`、`enableProblem`、代理恢复、写许可或关闭路径。仍由用户确认、宿主预检、业务重新核对，仅提交 TUN 意图并独立回读。配置、运行节点和保护状态分别展示，不按点击目标点亮隧道。没有新增错误码，原 `knownCode` 白名单继续适用。Wails 绑定只增加字段。

### 什么时候出现 412

本地能力未知时等待自检，能力为假时返回本地 `needs_privileges`，不伪造 HTTP 状态。预检通过也可能在提交前后遇到状态变化。[上游模式处理](https://github.com/throneproj/Throne/blob/1.5.0/src/api/remote/Router.cpp#L982-L1027) 在实际由关切到开时先检查占用（409 `tun_conflict`），再刷新相关能力。在权限检查生效且 [tunPrivileged()](https://github.com/throneproj/Throne/blob/1.5.0/src/engine/connection/ConnectionModes.cpp#L74-L78) 为假或 TUN 能力明确为假时返回 412 `needs_privileges`。实际配置隧道失败还可能在节点启动阶段返回 422 `tun_failed`。不能从启动警告预测本机一定返回 412。

保留 412 和中文授权提示。若独立回读仍为未知，保留 `detail=tun_capability_unknown`，显示“等待核心自检”，避免重复提示或断言缺权。拒绝后不自动重试、提权、关闭保护或切换接入方式。上述失败路径用替身验证。

## 3. 真实只读复测

按[验收手册 W1、W6](26-真机与隔离环境验收执行手册.md)及记录 28 的隔离方式，用 GitHub CLI 重新下载官方 [1.5.0](https://github.com/throneproj/Throne/releases/tag/1.5.0) 的 `Throne-1.5.0-windows64.zip`，核对唯一资产、大小和发布方完整性信息。仅在系统临时私有目录提取主程序、核心及两项运行库。未安装程序、服务或驱动。

新增 `internal/host/realthrone_acceptance_test.go` 的 `TestRealThroneTunReadOnly`，保留 Windows amd64、`throneacceptance` 标签和未指定 `THRONE_ACCEPTANCE_EXE` 时跳过的门禁。用 `go test -c -tags throneacceptance -o <私有测试程序> ./internal/host` 编译，给受限测试子进程显式传入已核验的便携主程序位置，分别运行两次 `-test.run ^TestRealThroneTunReadOnly$ -test.count=1 -test.v -test.timeout=2m`。每次用全新目录、独立锁和非默认回环端口，禁止恢复旧配置。业务写许可恒为假，在设置和归档用例前返回。

| 项目 | 两次结果一致 |
| --- | --- |
| 发现与预检 | `found`，退出 0，9 项通过、2 项警告、0 项失败，实例空闲。两个权限警告字段均为真 |
| 启动与健康 | 版本 1.5.0，`ready`，健康退出 0，API 监听且认证成功，核心存活。无界面、已知 TUN、TUN 能力和断网保护能力均为真 |
| 状态与独立复读 | `idle`，未运行节点，未配置 TUN，上游系统代理标志为假。就绪时及 3 秒后刷新再读均为 `available`、无冲突、`enableIssue` 为空、`active=false`，保护 `off`、`killSwitchCapable=true`，宿主两项警告均与预检一致 |
| 退出与清理 | 两次均通过，正常停止并释放端口，未留自有进程或运行数据。环境策略拒绝直接删除外层副本。复核仅余本轮下载包、便携文件、临时测试程序与受限启动器后，按记录 28 的可恢复方式将专用目录移入回收站，原位置已不存在，未清空回收站 |

## 4. 回归与边界

| 验证命令 | 结果 |
| --- | --- |
| `wails3 generate bindings -ts -i -noevents` | 通过，仅宿主 `models.ts` 新增快照与 TUN 状态各两个字段 |
| `gofmt -l .`、`go build ./...`、`go vet ./...`、`go vet -tags production ./...`、`go vet -tags throneacceptance ./internal/host` | 通过，格式检查无输出 |
| `go test ./... -count=1`，另用 `-json` 计数 | 六个包 224 项顶层测试通过，含警告分类、脱敏、同代回读、412、换代及宿主投影 |
| 前端 `npx tsc --noEmit`、`npm run build` | 通过 |
| 前端 `npm test`、`npm test -- --no-cache --sequence.shuffle --sequence.seed=452` | 两轮各 15 个文件、195 项通过 |
| `go test -race ./... -count=1` | 本机因 cgo 未启用而停止，未找到 gcc。Linux 竞态检测由 CI 执行 |
| 推送前 `gh run list` | 既有 CI 53087195606 已成功。该结果不覆盖本次改动 |

未在独立普通账户或管理员环境验证实际提权、服务授权、冲突、隧道启停、断网保护、系统网络、流量、路由或 DNS 恢复。未执行真实系统代理、Run 键或系统设置写入，未验证桌面 WebView 与真实实例的交互。真实授权和网络行为仍须在单独获准的可回退环境验收。

**候选包未重建。** 仓库根目录 `bin/`、`dist/` 中的候选不包含本次修正。发布收尾时须重建并复核，未创建标签或发行版。
