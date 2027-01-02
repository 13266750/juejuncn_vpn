# juejuncn VPN

使用 Go、Wails v3、React 19 和 TypeScript 构建的自管内核桌面客户端。十一页统一使用 `ManagedService`，由 Go 宿主管理 sing-box、Xray 和 mihomo 的版本、配置、进程与系统接入。

**开发中，暂不发布。** 当前目标为 Windows 11 x64，需要 WebView2。Windows x64 限定 sing-box 1.14.13、1.14.12，Xray 26.12.31、26.12.22 和 mihomo 1.19.36、1.19.35 的指定官方发行包。参见[三核准入、安装回切与睡眠验收](docs/81-Windows三核准入与安装回切.md)和[架构与验收计划](docs/47-自管内核客户端架构设计.md)。

## 当前范围

- 普通用户可管理候选配置、粘贴订阅内容、编辑分组与路由。保存候选后需另行预览并确认应用。没有自动抓取订阅或启动内核的流程。
- 核心管理可查看本地清单并手动查询、安装和选用已审批版本，不自动升级。sing-box 与 Xray 支持 Trojan、TLS、路由与拒绝规则，mihomo 的能力见[第 72 篇](docs/72-Windows第三内核mihomo接入与验收.md)。仅 sing-box 1.14.13 可进入 TUN 检查。
- 日志显示分类事件，诊断显示托管状态。遇到代理或 TUN 恢复警告，先在设置中核对并恢复，再退出或更换版本。

## 构建与测试

已验证的开发环境为 Go 1.26.0、Wails CLI 与库 v3.0.0、Node.js 24.12.0、npm 11.6.2。确保 `wails3` 可用，首次构建需要依赖源或完整缓存。以下命令从项目根目录执行。

```powershell
# 缺少匹配的 CLI 时
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.0.0
wails3 version

# 安装锁定依赖、生成绑定、构建静态资源，再编译桌面程序
wails3 build -nocolour

# 前端开发与离线回归
Push-Location frontend
npx tsc --noEmit
npm run build
npm test
Pop-Location

# Go 入口依赖已生成的 frontend/dist
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1

# Windows x64 便携包
wails3 package -nocolour

# 仅编译 Windows 隔离冒烟版
go build -tags production,m1smoke -trimpath -buildvcs=false -ldflags="-H windowsgui -s -w" -o bin/smoke.exe .
```

修改 Go 绑定后重跑 `wails3 build -nocolour`。本项目没有配置 `wails3 dev` 热更新任务。冒烟时只把 `bin/smoke.exe` 复制到全新、可销毁的独立目录，在隔离测试账户检查窗口与正常退出。它使用独立应用标识及程序旁的数据目录，仍能接触系统接口，勿操作真实开关。`bin/juejuncn_vpn.exe` 使用真实用户目录，不能替代冒烟版。

## 数据与安全

- Windows 当前用户本地应用数据区 `juejuncn_vpn` 下，`ui` 存放界面数据，`state` 保留实例锁和恢复记录，`managed/v1` 存放托管配置、运行文件和事务。核心版本仓储位于软件目录下的 `cores`。旧数据和旧版核心原位保留。
- 仅从可信来源获取程序，妥善保护配置和订阅。避免把链接、配置原文或本机路径附到问题报告中。手动查询版本、下载和网络测试可能联网。
- 系统代理修改前先保存私有事务记录，按归属恢复并回读。遇到外部改动、权限错误或未完成恢复时保留记录，先解决警告再升级或卸载。撤销代理可能恢复直连。

## 验证边界

离线测试使用合成数据和平台替身。Windows 的 [TUN 验证](docs/76-Windows受监督sing-box差分归属与强杀恢复.md)和 [MSI 升级回切验证](docs/81-Windows三核准入与安装回切.md)均限指定隔离来宾。macOS 和 Linux 桌面仍待实测。

## 文档导航

- [托管服务契约](docs/63-M5-A-托管服务绑定与前端契约.md) · [前端迁移一](docs/64-M5-B1-前端迁移（首页核心配置设置）.md) · [前端迁移二](docs/65-M5-B2-前端迁移（节点路由测试流量日志诊断）.md)
- [验收辅助脚本](scripts/acceptance/) · [CI](.github/workflows/ci.yml)

### 历史版本资料

| 阶段 | 文档 |
| --- | --- |
| 设计 | [00 索引](docs/00-README.md) · [01 需求](docs/01-需求与范围.md) · [02 架构与升级](docs/02-架构与升级策略.md) · [03 API 覆盖](docs/03-API覆盖与缺口清单.md) |
| 边界 | [04 系统集成](docs/04-系统集成与权限.md) · [05 交互](docs/05-UI信息架构与交互.md) · [06 数据](docs/06-数据状态与配置存储.md) · [07 验收](docs/07-里程碑与验收标准.md) · [08 风险](docs/08-风险与合规.md) |
| M1 | [09 进程监督](docs/09-M1-A实现与验证记录.md) · [10 桌面骨架](docs/10-M1-B实现与验证记录.md) |
| M2 | [11 业务](docs/11-M2-A实现与验证记录.md) · [12 宿主](docs/12-M2-B1实现与验证记录.md) · [13 前端](docs/13-M2-B2实现与验证记录.md) |
| M3 | [14 业务](docs/14-M3-A实现与验证记录.md) · [15 平台](docs/15-M3-B1实现与验证记录.md) · [16 宿主](docs/16-M3-B2实现与验证记录.md) · [17 前端与冒烟](docs/17-M3-C实现与验证记录.md) |
| M4 | [18 归档业务](docs/18-M4-A实现与验证记录.md) · [19 文件与绑定](docs/19-M4-B实现与验证记录.md) · [20 页面与冒烟](docs/20-M4-C实现与验证记录.md) · [21 候选包与兼容矩阵](docs/21-M4-D候选包与兼容矩阵.md) |
| M5 | [22 故障恢复](docs/22-M5-故障恢复指南.md) · [23 版本说明与已知限制](docs/23-M5-版本说明与已知限制.md) · [24 三端回归模板、离线基线与发布评审](docs/24-M5-回归与发布评审报告.md) |
| 真机验收 | [25 公开仓库与候选包发布记录](docs/25-公开仓库与候选包发布记录.md) · [26 真机与隔离环境验收执行手册](docs/26-真机与隔离环境验收执行手册.md) · [验收辅助脚本](scripts/acceptance/) · [CI](.github/workflows/ci.yml) |

许可证 GPL-3.0（见 `LICENSE`）。
