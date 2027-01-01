# M4-B TUN 门禁与清理实现记录

2027-01-02 · Item 480 · 对应《47-自管内核客户端架构设计》§3、§4、§6.1–6.2、§8.2–8.3、§9 M4 及 §9.2，接续《61-M4-A-系统代理与登录启动接入记录》。

**生产保持关闭。** 本轮实现 Go 内部协调、配置生成、平台契约和离线验证。生产审批表仍为空。Windows 原生适配器只读取当前进程是否已提升。驱动、受保护资源、网络对象归属的原生取证与按对象清理尚未接通，默认拒绝。仅增加版本审批也不能开启真实 TUN。未改页面、Wails 绑定、应用入口和旧 Throne 接口。

## 内部入口与状态

`internal/host/managed_tun.go` 与 `managed_tun_recovery.go` 扩展 `ManagedCoordinator`。下表的 `cursor` 取自当前 `Snapshot().ManagedCursor`，包含宿主代次与已保存修订。切换作用于当前运行计划，允许已保存候选与运行修订不同。

| 调用 | 行为 |
| --- | --- |
| `TunStatus()` | 兼容 M4-A 的只读入口，返回运行中的 TUN 开关与 `Issue`。 |
| `InspectTun(ctx, cursor)` | 返回 `ManagedTunStatus` 与 `Issue`。显示内核、版本、启用状态、审批、权限、资源、当前切换可用性、待清理和警告。门禁未走到的能力保持未确认。状态查询不恢复代理、不写网络。 |
| `PreviewTun(ctx, cursor, enable)` | 返回 `ManagedTunPreview` 与 `Issue`，包含目标、运行修订、内核版本、断开影响、一次性编号和截止时间。提示权限、短暂直连、流量和 DNS 影响、失败回退与清理。 |
| `SetTun(ctx, cursor, id)` | 只接受宿主预览编号，目标由预览决定。启用和禁用均需确认。校验失败需重新预览。 |
| `CleanupTun(ctx, cursor)` | 独立恢复入口，要求进程已退出、代理恢复已确认。允许业务目录或版本注册表不可用时核对记录。无忽略差异、按名称删除或强制退出选项。 |
| `Snapshot()`、`Stop`、`Exit`、`Close` | 提交成功后运行模式才是 `tun`。停止、退出和异常终止都先确认进程结束，再核对网络并收回运行文件。清理失败时保留锁与恢复入口。 |

预览与 M3、M4-A 共享一个独占操作槽和一个预览槽，有效期 60 秒，使用可注入时钟。内部绑定保存修订、宿主与监督器代次、运行目标、协议入口和证据失效次数、运行与所选版本能力、观测授权、权限、平台快照、目标模式及本次接口标识。确认先消费，拒绝跨类别、重复、过期、时钟回退与快照变化。插入新预览、修改候选、入口失效或停机都会使旧授权失效。DTO 只带本地白名单文字和安全字段，不带原始平台错误、私有记录、地址清单、运行路径和认证信息。

## 准入矩阵

| 前提 | 处理 |
| --- | --- |
| 未运行或 Xray | `tun_unavailable`。当前模式不提供 TUN，请切换到兼容的 sing-box 配置。不会创建辅助内核。 |
| sing-box 未通过精确资产审批，或不属于当前生成器适配版本 | `tun_unverified`。仅处理 1.14.13 的配置语法。生产版本均未放行。 |
| 选中版本、当前运行证据与进程能力一致 | `corestore.approval.tun` 独立于基础能力与统计能力，绑定内核种类、版本、资产身份和内容校验。只有 sing-box 可得到此能力。监督器启动前按实际程序再次核验 `engine.Plan.TUN`，就绪后宿主再核对版本、能力和入口。 |
| 权限、驱动或受保护资源未确认 | `tun_permission` 提示用户自行以管理员身份运行受保护程序。缺少驱动或不能证明程序、依赖和输入受保护时返回 `tun_driver_missing`。不自行提权、安装服务、调用提权助手或保存口令。 |
| 默认网卡、现有隧道、路由、DNS 或监听冲突 | `tun_conflict`。监督器另核对本代唯一回环监听归属和必需协议，拒绝 `listener_replaced`、`port_in_use` 等。 |
| 自有系统代理尚在使用 | `tun_proxy_active`，用户先调用 `ProxyRestore`。平台发现待恢复事务时优先 `proxy_recovery_required`。启用 TUN 后 `ProxyPreview`、`ProxyTakeover` 和普通计划切换返回 `tun_active`，先关闭并清理。 |
| 代次、修订、确认或操作竞争 | `stale_generation`、`revision_conflict`、`preview_expired`、`busy`，刷新状态后重新预览。 |
| 停机归属、清理或回退无法确认 | `owner_unknown`、`tun_cleanup_pending`、`cleanup_pending`、`rollback_failed` 等。恢复优先于本次操作错误。代理、TUN、存储与运行文件的恢复责任分开保留。 |

## 生成与受控重启

1. `internal/render/plan.go` 要求显式 `Mode: TUN`、精确版本能力和合法的宿主操作号。Xray 或固定为 Xray 的输入返回 `engine_conflict`。普通手动与系统代理计划保持原输出。导入数据不能指定接口名、监听、DNS 目标或额外命令。
2. `internal/render/tun.go` 保留原 IPv4 回环 mixed 入口，增加单个系统栈 TUN 入站。使用独立操作名、双栈地址、`auto_route`、`strict_route`、`dns_mode=hijack`，排除 IPv4 和 IPv6 回环。路由启用 `auto_detect_interface` 供上游拨号绕过隧道，使用本地上游解析与反向映射。隧道入口另拒绝回环并将 53 端口交给 DNS 模块。原用户路由顺序保留，观测端口拒绝和末尾拒绝覆盖两个入口。
3. 字段依据 sing-box 1.14.13 标签的 [TUN 入站](https://github.com/SagerNet/sing-box/blob/v1.14.13/docs/configuration/inbound/tun.md)、[路由](https://github.com/SagerNet/sing-box/blob/v1.14.13/docs/configuration/route/index.md)、[规则动作](https://github.com/SagerNet/sing-box/blob/v1.14.13/docs/configuration/route/rule_action.md) 和 [本地 DNS](https://github.com/SagerNet/sing-box/blob/v1.14.13/docs/configuration/dns/server/local.md) 核对。M2 的普通配置预检不覆盖本次新增入站，仍需独立 VM 预检。
4. `replaceManaged` 复用 M3 的 `prepared → oldStopped → newReady → committed`。预检失败保留原入口。准备记录落盘后再核对快照，确认无自有代理，撤销旧代次并停核。启用时复核能力、平台和时限，先落盘网络基线，再由监督器启动、验证协议和接口归属。持久化变更证据并复查代理后才提交。切换期间不允许并行接管。
5. 启用失败先收回候选，清理确认后最多回退一次旧手动入口。取消、归属不明或恢复阻断时不自动重启。关闭 TUN 先停核、清理，再启动原运行修订的普通入口。关闭失败不会重开 TUN，保存的新候选也不会被顺带应用。故障或重开应用不会自动接管系统代理、连接或重开 TUN。

## 残留与人工核对

- `internal/platform/tun.Adapter` 隔离平台读取和删除。测试替身提供可控权限、资源、网络基线与归属证据。原生 Windows 只通过当前进程令牌读取提升标志，其他平台默认关闭。没有执行网络写命令的生产路径。
- `state/tun-transaction.json` 使用私有目录、受限读取、规范编码、原子替换和回读校验。第一阶段记录操作号及默认网卡、相关路由与 DNS 基线标识。第二阶段必须由平台独立核验本代进程与对象的关联，记录接口、IPv4 路由集、IPv6 路由集及 DNS 变更的身份。接口名称只用于定位。
- 持有实例锁后先恢复代理，再检查 TUN，随后才加载业务目录。异常退出和停机复用相同的比对逻辑。只接受基线未变、归属仍能证明、现存对象为本次已核实对象子集的情形。适配器删除前须再次核对每个对象，删除后宿主回读网络和记录身份。全部确认已清除才移除记录。
- 只有基线而无归属证据、记录损坏或消失、外部替换、读写失败、清理后仍有差异时保留恢复责任。若网络已自行恢复到基线且未发现对象，可确认清理完成。无法确认时先人工核对系统设置及原记录，再显式调用 `CleanupTun`。重复关闭不会自动重试失败的清理。成功后仍保持停止，其他独立阻断需分别处理。

## 离线验证

Windows x64，Go 1.26.0。使用临时私有目录、合成目录数据、假监督器、假网络与代理、可控时钟。竞态测试只在对应进程启用 CGO 与 MinGW。未启用真实平台测试标签，未调用真实内核、TUN 或系统网络写入。

| 命令 | 本机结果 |
| --- | --- |
| `gofmt -l internal/host internal/engine internal/platform internal/corestore internal/render`、`git diff --check` | 无输出 |
| `go build ./...`、`go vet ./...` | 通过 |
| `go test ./internal/platform/... ./internal/local ./internal/host ./internal/render ./internal/engine ./internal/catalog ./internal/importer ./internal/observe -count=1` | 全部通过 |
| `go test ./... -count=1` | 全仓通过，含旧宿主和 M1–M4-A 回归 |
| `go test -race ./internal/host ./internal/engine ./internal/corestore ./internal/render ./internal/platform/... -shuffle=on -count=1 -timeout=300s` | 全部通过 |
| `go test -race ./internal/host ./internal/engine ./internal/render ./internal/corestore ./internal/platform/tun -run 'Tun\|ResidualIdentity' -shuffle=on -count=3 -timeout=240s` | 重点用例三轮通过 |

新增验证覆盖精确审批、Xray 禁用、默认输出不变、门禁失败、双向互斥、一次性授权、取消、旧修订恢复、启动与提交失败、迟到代理、异常退出、记录丢失、归属变化、部分清理和恢复优先级。早期互斥测试发现切换时多做了一次代理恢复，已改为核实无接管后直接停核。异常退出测试等待宿主完成清理再断言，避免把进程退出当成清理完成。

## VM 放行待办

1. 补齐并评审 Windows 原生驱动与受保护输入检查、基线采集、独立归属证明和删除前逐项比对。普通账户、管理员账户、驱动缺失、权限撤销和程序可被替换均需实测。
2. 在隔离 Windows x64 VM 对精确发行资产执行真实配置预检，确认无越界副作用，再验证管理员启动、关闭、上游拨号绕行、双栈路由、DNS 解析与回环排除、控制端口隔离及第三方冲突。
3. 验证断网、切网、休眠唤醒、外部修改、异常退出、强制终止客户端和重开，逐项核对网卡、路由、DNS 及代理恢复。覆盖启动中断、部分清理、失败重试和人工核对。首版不承诺断网保护。
4. 只有上述验证与高权限边界审查通过后，才可单独评审精确资产的 TUN 审批。当前结果仅证明离线协调逻辑。
