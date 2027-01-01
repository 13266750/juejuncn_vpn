# M1 官方列表与 Xray 归档兼容修正记录

2027-01-01 · Item 472 · 本机离线回归通过，隔离 VM 待复测

## 官方列表

本次修订 [记录 50](50-M1官方发行列表分页修复记录.md) 中 managed 列表的五页上限。协调者在 Windows 10 VM 测得 sing-box 前两页解压后分别为 5,699,012 和 5,767,672 字节。五页合计约 28 MB，实际验收在 `stage=releases` 超时。Xray 首页为 2,164,984 字节，五页查询返回 46 个稳定版本并提示截断。

`Registry.Available` 改用独立的 `officialMaxPages = 2`，每页仍请求并最多接受 20 条。两页共用 60 秒，Go 自动协商 gzip，**每页解压后最多 8 MiB**。只依据 Link 的 `rel="next"` 决定是否继续，下一页地址由固定仓库和页码构造。首页无下一页即结束，第二页仍有下一页才置 `Truncated`，不发第三次请求。旧宿主的分页常量不变。

40 条是原始发布记录上限，包含草稿和预发布。保留第二页可覆盖首页稳定版本不足的情况，也保留跨页去重检查和数字版本降序排序。现场样本中两核首页分别约有 8 和 5 个稳定版。未来上游分布和网络耗时无法保证，窗口内不足两版时仍按原验收规则失败，不放宽版本、资产、摘要或准入检查。

## Xray 归档和清单

协调者报告六个 Xray 候选均在下载和摘要校验后报 `archive_unsafe`。官方 Windows x64 包除主程序、数据和文档外，另有一个运行时依赖和三个启动脚本。原有通用数据文件规则会拒绝它们。

归档预检 `inspectManaged` 与清单回读 `manifest.valid` 共用 `Provider.allowsCompanion`。仅对 Xray 增加以下根目录文件，按区分大小写的完整相对路径精确匹配。

| 文件 | 处理方式 |
| --- | --- |
| `wintun.dll` | 作为随包运行时依赖纳入清单。管理器不主动加载 DLL，不将包目录加入搜索路径，也不启用 TUN。 |
| `xray_no_window.vbs`、`xray_no_window.cmd`、`xray_no_window.ps1` | 只作为普通文件解压和复核，不调用解释器，不自动加载，不用作启动入口。 |

`Provider.entry` 仍只接受根目录的 `xray.exe` 作为 Xray 主程序，租约提供核验后的绝对路径。四个文件与其他随包文件一样记录文件身份、大小和内容摘要，回读时核对完整目录及保留的官方 ZIP，Windows 租约期间持有只读句柄。路径、重复项、链接、体积、压缩比和 PE 校验不变。其他动态库、脚本、别名、子目录变体以及 sing-box 中的这四个文件均不放行。正式版本准入表未变。

## 离线验证

修复前，新用例复现了 `archive_unsafe` 和第三页请求。修复后以下检查通过。

| 测试文件 | 覆盖范围 |
| --- | --- |
| `managed_test.go` | 合成十文件 Xray 包的安装、恢复、选版、主程序租约及逐一同长度篡改。拒绝未登记名称、跨内核使用、大小写变体、嵌套路径和重复项。 |
| `official_test.go` | 两核各 40 条模拟记录，共用截止时间。每页最后一条才是稳定版，验证跨页排序、截断和请求次数。 |
| `official_paging_test.go` | 合成 gzip 首页解压后分别为 5,709,304 和 2,168,573 字节。验证无下一页、第二页取消或超时、跨页重复及条数超限。 |
| `compression_test.go` | 在有效首页之后，第二页解压至 8,388,608 字节通过，超出 1 字节整次拒绝，不返回首页结果。 |

Windows amd64、Go 1.26.0 下 `gofmt -l .` 无输出。`go build ./...`、`go vet ./...`、`go test ./... -count=1`、`go test ./internal/corestore ./internal/engine -count=1`、`go test ./internal/corestore -shuffle=on -count=3` 及两包各自的 `go vet -tags m1real` 均通过。未在本机运行真实发行查询、真实内核或系统代理。

## 隔离 VM 复测

按 [验收说明 49](49-M1-VM验收测试说明.md) 在新目录运行存储测试，再用同一 VM 用户和同一目录运行进程测试。仓库外 `work/m1accept/files/` 的两个配套程序均由 `go test -c -tags m1real` 构建。

| 程序 | 字节数 | 用例 |
| --- | ---: | --- |
| `corestore-m1real.test.exe` | 12,732,928 | `TestM1RealStore` |
| `engine-m1real-xray.test.exe` | 12,066,816 | `TestM1RealEngine` |

第二步请用表中的新文件名替换说明 49 的引擎程序名。旧引擎测试程序内置旧版 corestore，启动时 `Recover → beforeWrite → loadManifest` 会拒绝含新增文件的清单。保留原文件，另行编译配套程序，未改引擎源码。真实两核各两版的安装、选版、回切和进程结果待协调者记录。
