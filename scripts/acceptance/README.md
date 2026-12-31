# Windows 验收辅助脚本

配合[手册 26](../../docs/26-真机与隔离环境验收执行手册.md)和[文档 24 的取证模板](../../docs/24-M5-回归与发布评审报告.md)使用。以下命令在可信工作副本根目录、64 位 Windows PowerShell 5.1 普通用户会话执行。先核实本地命令来源及已安装的 Go 依赖，必要时在准备阶段预热缓存。Go 测试可编译临时文件、使用缓存或下载依赖。只读指不更改系统网络、登录项或应用数据。

| 入口 | 行为 | 退出码 |
| --- | --- | --- |
| `Get-AcceptanceEnv.ps1` | 启动前只读检查，默认只发现 Throne，另行授权后才执行两个诊断命令 | 0 具备继续核对的条件，1 有阻断或无法判断 |
| `Invoke-RealSysproxyRoundTrip.ps1 -ReadOnly` | 只运行现有 `TestWindowsRealPreflight` | 0 PASS，1 FAIL，2 SKIP |
| `Invoke-RealSysproxyRoundTrip.ps1` | **输入确认词后短暂写入当前用户 WinINet**，使用项目原有真实测试恢复并读回 | 0 PASS，1 FAIL，2 SKIP 或未确认 |
| `Collect-AcceptanceEvidence.ps1 -Preview` | 只预览脱敏 Markdown，不执行任何测试 | 0 成功，1 拒绝或失败 |
| `Collect-AcceptanceEvidence.ps1 -OutputDirectory …` | 仅在指定外部空目录新建 `acceptance.md` | 0 成功，1 拒绝或失败 |

`Acceptance.Common.ps1` 供上述脚本内部使用。`evidence-template.md` 也可在 macOS / Linux 手工复制填写。仅在可信终端本地核对，不保存终端录屏或转录。

## 1. 仅检查

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\acceptance\Get-AcceptanceEnv.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\acceptance\Invoke-RealSysproxyRoundTrip.ps1 -ReadOnly
```

预检识别 Windows 11 x64、WebView2 注册和对应运行文件、Go 1.26.x、Node 24、Wails CLI 3.0.0、Git、GitHub CLI。它只报同名进程是否存在，不判断归属。恢复检查只看 UI 事务文件或测试保留目录是否存在，不读取内容。已有实例、记录、检查异常时先按[恢复指南](../../docs/22-M5-故障恢复指南.md)核对。不可按进程名结束任务。

标准目录只搜索系统程序目录、其 x86 对应目录和用户本地 Programs 下的 Throne 安装。已由执行者核准唯一候选来源、版本、完整性、目录归属和隔离数据后，可加 `-ProbeThrone`。多个候选或非标准安装时，另传 `-ThronePath`，值为可信 `Throne.exe` 的本地绝对路径。不要从下载目录盲选同名文件。脚本检查配套文件和路径，无法鉴定发行者身份。

```powershell
# 仅在隔离账户使用。这里的变量仅在本机填写，不把值放入证据。
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\acceptance\Get-AcceptanceEnv.ps1 -ProbeThrone -ThronePath $verifiedThroneExe
```

两个诊断使用与宿主相同的数据目录和管理监听参数，只产生退出码、版本是否匹配、实例是否空闲和健康类别。不会启动守护进程、读取认证文件或回显原始输出。预启动要求 `--check` 无失败和警告、版本匹配、实例空闲。此时 `--health` 返回 2（无应答）符合未启动预期。**已启动时**要在 GUI 诊断页核实认证、健康、核心和代次，不能将预检退出 0 当作已就绪。

## 2. 真实代理测试只在获准的隔离环境执行

必须为已建快照的干净账户或 VM，直连，无 PAC、自动发现、管理策略、外部代理、旧客户端或待恢复记录。停止其他测试流量。只读门禁未通过时不执行本节，禁止为验收关闭保护。

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\acceptance\Invoke-RealSysproxyRoundTrip.ps1
```

读完风险提示，确认后本人输入 `ROUNDTRIP`，其他输入均跳过。不要用管道自动确认。脚本只汇总指定测试，原测试内的安全检查仍生效。只认目标用例 PASS 且接管、恢复、记录清理三项均已确认。命令退出 0 的 Go 包仍可能包含 SKIP。出现失败、超时或意外中断时停测，保留 `bin/sysproxyreal`，先人工复核基线和恢复状态，不删除目录重跑。

## 3. 记录证据

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\acceptance\Collect-AcceptanceEvidence.ps1 -Preview
# $evidenceDir 由执行者指定，使用已经创建的受保护本地空目录。
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\acceptance\Collect-AcceptanceEvidence.ps1 -OutputDirectory $evidenceDir
```

使用固定磁盘绝对路径，拒绝仓库内目录、链接、共享路径、已有文件、非空目录和常见敏感位置。不要使用同步盘、应用数据、系统目录或公用临时区。脚本不创建目录、不覆盖。未传模式或同时传两个模式会拒绝。构建字节数只来自项目的 `bin/juejuncn_vpn.exe` 元数据，缺失填 `unknown`。

可选 `-FrontendResult`、`-GoResult`、`-RaceResult`、`-SysproxyResult` 只接受大写 `PASS`、`FAIL`、`SKIP`、`BLOCKED`、`NOT_RUN`。默认均为 `NOT_RUN`，由执行者按已核实结果提供。真实往返未执行时，即使预检跳过，也不要把预检当成往返。按手册分别补充实测环境、脱敏证据和恢复差异。不可附账户名、路径、订阅、原始日志、归档、代理原值或凭据。
