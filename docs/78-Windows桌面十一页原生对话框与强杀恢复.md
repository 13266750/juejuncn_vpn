# Windows 桌面十一页、原生对话框与强杀恢复

2027-01-02。基线 `2b9a381` 已在 origin/main，工作区干净，基线 CI `53272828009` 成功。在指定的 Windows 10 x64 VMware 来宾普通用户桌面，用 vmcli MKS 按键与截图核对真实 Wails WebView2。

**结果** 11 页均能打开，3 种原生对话框均完成取消与选择。强杀 GUI 后内核随之退出，系统代理在**下次打开应用时**恢复。重开能查看首页和设置，旧运行目录触发 `cleanup_pending`，常规写入仍受保护。

## 环境和复现

宿主编译，临时投递只绑定 VMnet8 并限指定来宾，来宾核验脚本及程序 SHA-256。桌面使用 `m1smoke` 隔离状态目录和实例标识，保留生产注册表、托管服务、文件对话框和 WinINet 实现。

```powershell
Set-Location frontend
npm run build
Set-Location ..
go build -tags production,m1smoke -trimpath -buildvcs=false -ldflags="-H windowsgui -s -w" -o bin/m78/ui.exe .
go test -c -trimpath -o bin/m78/verify.exe ./internal/host
```

空目录核对页面后，在来宾另一个全新目录按[生产验收](71-Windows双内核生产审批与验收.md)准备合成配置。初始只放验收程序，DNS 选择限该测试进程。

```powershell
Set-Location -LiteralPath (Join-Path $env:USERPROFILE Release71)
$env:RELEASE71_VM = 'windows-amd64'
$env:RELEASE71_DNS = '223.5.5.5'
.\verify.exe '-test.v' '-test.run' '^TestProductionVM$/^xray$' '-test.count=1' '-test.timeout=12m'
```

下载重试两次，第三次成功。官方版本核验、选用、启动与停止通过，测试退出 0。确认无活动内核，将测试生成的 `app` 改名为 `juejuncn_vpn` 供隔离桌面构建使用，保留同级的原内核仓储，在该目录放入 GUI 并启动。未导入真实订阅或连接业务节点。

## WebView 页面

按 `frontend/src/App.tsx` 导航表，用 Tab、Shift+Tab 和 Enter 逐页核对 MKS 截图中的标题、主体与操作。未见白屏。修复后又用临时验收构建走完 11 页并返回首页。该构建在入口模块前加载同源计数脚本，累计窗口 error、未处理的 Promise 拒绝及 console.error，只把次数显示在品牌区。起止截图均显示 `M78 ERR 0`。未改 CSP，计数脚本未进入源码或交付构建。

| 页面 | 真实桌面观察 |
| --- | --- |
| 首页 | 运行概览、计划内核、启动与停止、候选配置和本地入口 |
| 配置 | 本地配置集、格式、名称与正文、预览导入 |
| 订阅与分组 | 配置集、前往配置导入、订阅来源空状态 |
| 路由 | 路由策略、无配置提示、管理配置与节点、首页预览入口 |
| 测试 | 节点 TCP 建连、测试预览、策略路径说明、入口未就绪提示 |
| 连接与流量 | 当前会话、刷新、采样条件和入口未就绪提示 |
| 日志 | 运行事件、只读分类说明、刷新间隔和空状态 |
| 诊断 | 托管状态检查、运行事件、接入核对、导出诊断 |
| 设置 | 系统代理、TUN、托管端口、日志选项，运行时可预览接管 |
| 核心管理 | 三核版本区、获取官方版本和审批提示 |
| 备份与恢复 | 数量摘要、脱敏与本机备份、选择恢复文件 |

## 原生对话框与修复

首次在备份另存为按 Esc，界面误报 `storage_unavailable`。Windows 下当前 Wails 的内部 cfd 返回未公开的取消错误。`main.go` 仅对 Windows、空路径和精确错误文本 `cancelled by user` 的组合返回空选择。托管层沿用 `canceled`，其他错误照常上报。`dialog_windows_test.go` 覆盖取消、空选择、成功、近似错误和路径与错误并存。升级 Wails 时应复核此约定。

核心管理页原先写着“所有内核均关闭 TUN”。已按审批表修正并增加前端断言。只有获批的 sing-box 版本具备该能力，仍须通过设置页检查。Xray 和 mihomo 保持禁用。

| 原生入口 | Esc | 仅选择来宾临时文件 |
| --- | --- | --- |
| 备份另存为 | 脱敏与本机完整两条路径均显示 `canceled` | 分别新建 `safe78.jvbackup`、`local78.jvbackup`，两次均提示已校验并导出 |
| 恢复打开 | 显示 `canceled`，没有替换确认 | 选择刚导出的本机备份，校验后显示当前与恢复后数量、设置无变化及 Xray 已选，取消替换确认 |
| 诊断另存为 | 确认导出后关闭原生窗口，显示 `canceled` | 新建 `diag78.json`，提示已导出，来宾 JSON 解析成功 |

再次单独打开恢复对话框并取消，退出后比对托管数据目录中除锁以外的三份文件，三份 SHA-256 均不变。重开仍显示修订 1、配置 1 和一个候选节点，能启动 Xray。未提交恢复替换。

## 强杀、重开和清理

首页确认启动 Xray 26.12.31，回环 HTTP 2080、SOCKS 2081。设置页预览并确认当前用户接管。核对“本应用已接管”、回环目标和自有事务后，仅对本次启动且路径匹配的 GUI 进程调用 `Process.Kill()`。没有手工恢复代理或杀内核。

| 观察点 | GUI / Xray 进程数 | 默认连接标志 / ProxyEnable | 自有事务 |
| --- | --- | --- | --- |
| 初始 | 0 / 0 | 1 / 0 | 无 |
| 确认接管 | 1 / 1 | 3 / 1 | 有 |
| 强杀后约 2 秒，尚未重开 | 0 / 0 | 3 / 1 | 有 |
| 同一目录重开 | 1 / 0 | 1 / 0 | 无 |
| 关闭与清理后 | 0 / 0 | 1 / 0 | 无 |

重开后设置页显示“未接管”，TUN 未启用。首页的 `cleanup_pending` 来自旧运行目录。与[第 68 篇](68-M6-B-隔离VM最终验收.md)和 `internal/host/managed.go` 的启动规则一致。进程句柄失效后不凭目录名删除旧明文，未解除写保护。窗口可正常退出。未验证在有旧运行文件的目录中再次启动内核。

确认无进程、无事务、测试根路径正确且树中无重解析点后，两个来宾临时目录均已清理。临时投递服务已停止。最终 ProxyEnable 为 0，默认连接标志 1，仅直连且自动检测关闭，ProxyServer 和 AutoConfigURL 均无值。外部 PAC、管理策略和手工代理保护沿用[第 77 篇](77-Windows系统代理PAC与管理策略拒绝覆盖.md)的实测，本轮未重新布置。未提权，未改宿主网络，未操作其他虚拟机、驱动、服务或留存的非在场设备。

## 离线回归

宿主 `gofmt -l .` 无输出，`go test ./... -count=1` 13 个包通过，`go vet ./...` 通过。frontend 下 `npx tsc --noEmit`、`npm run build`、`npm test` 均通过，10 个测试文件共 120 项。
