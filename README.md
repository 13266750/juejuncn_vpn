# juejuncn VPN

用 Go、Wails v3 和 React 19 / TypeScript 重写的 Throne 桌面界面。业务和内核沿用本机完整安装中的 Throne headless 与 ThroneCore，Go 宿主通过官方 Throne-api 客户端在回环 TCP 上使用加密认证的 API v1。

**0.1.0 · Windows x64 内部候选，未签名，暂不发布。** M5 离线回归与评审已完成，三端真机、安装和数据往返尚未验收。现有 M4-D 候选包未包含 M5 界面修正。[兼容矩阵、包清单与回退步骤](docs/21-M4-D候选包与兼容矩阵.md) · [故障恢复指南](docs/22-M5-故障恢复指南.md)

## 运行前

- 当前目标为 Windows 11 x64，需 Microsoft Edge WebView2 运行时。另备可信的 **Throne 1.5.0 完整安装**，包含配套核心。候选包不附带上游或 WebView2，目标组合尚未完成真实联调。
- 从可信渠道核对候选包。SmartScreen 可能提示风险，来源或完整性存疑时停止。便携版解压到独立目录后运行 `juejuncn_vpn.exe`。MSI 供隔离环境测试，尚未实装。两种包共用当前用户的数据，勿并行使用。
- 用普通账户打开首页，确认安装位置后再启动。找不到 Throne 时可查看诊断、重新发现或手选主程序。默认仅本地入口，系统代理、TUN 和登录启动均需单独确认。退出或换版前先核对代理恢复结果。

## 可以做什么

| 页面 | 主要操作 |
| --- | --- |
| 首页、诊断 | 检查进程、管理 API 与节点状态，控制自有实例，核对接入方式、权限和恢复警告 |
| 配置、订阅与分组 | 导入、分组、订阅更新，选择、连接、切换和断开节点 |
| 路由、设置 | 核对全局路由与分组覆盖，修改受支持字段，补齐地理文件，管理外观与登录启动 |
| 测试、连接与流量、日志 | 提交测试，按需观察连接、速率与脱敏日志 |
| 备份与恢复 | 选择部件、保存并校验归档，检查后确认替换，重连后逐项核对 |

## 构建与测试

已验证的开发环境为 Go 1.26.0、Wails CLI 与库 v3.0.0、Node.js 24.12.0、npm 11.6.2。项目锁定 Throne-api v0.4.0。确保 `wails3` 可用，首次构建需要依赖源或完整缓存。以下命令从项目根目录执行。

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

修改 Go 绑定后重跑 `wails3 build -nocolour`。本项目没有配置 `wails3 dev` 热更新任务。冒烟时只把 `bin/smoke.exe` 复制到全新、可销毁的独立目录，在未安装 Throne 的测试账户检查窗口与正常退出。它使用独立应用标识及程序旁的数据目录，仍能接触系统接口，勿操作真实开关。`bin/juejuncn_vpn.exe` 使用真实用户目录，不能替代冒烟版。MSI 构建及其他平台准备见[打包记录](docs/21-M4-D候选包与兼容矩阵.md)。

## 数据与安全

- UI 不直连 ThroneCore，不读写或复制 `throne.db`。WebView 只用受限绑定。认证密钥由 Go 端按需读取，不传前端、不写日志。
- Windows 用户本地应用数据区的 `juejuncn_vpn` 下，`ui`、`state`、`throne` 分别存放界面数据、恢复状态和独立上游数据。便携包也使用这些目录。切勿与旧桌面或其他实例共用可写数据目录。
- 系统代理修改前先保存私有事务记录，按归属恢复并回读。遇到外部改动、权限错误或未完成恢复时保留记录，先解决警告再升级或卸载。撤销代理可能恢复直连。
- `.thrbackup` 归档可能含明文凭据、订阅与一次性验证码私密资料。只在受保护位置保存和传递，勿提交到仓库或附在问题报告中。
- UI 不发送遥测或自动诊断。用户触发的订阅、测试、下载及上游自身行为可能联网。

## 验证边界

Windows 已做离线回归和未安装态隔离窗口冒烟。真实 Throne 全链路、归档往返、TUN 授权与网络恢复、登录启动 Run 键和重登仍待验证。本机发现 PAC，跳过真实系统代理写回。macOS、Linux 原生桌面、签名与公证、安装升级卸载及故障回退均待实测。尚未实现自动更新、托盘常驻或高权限服务桥。

## 文档导航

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
