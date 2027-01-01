# Item 472 · M1 验收交接

## 当前总目标与验收标准

完成 sing-box 与 Xray 各两个稳定版本的官方存储、选版、回切和受控进程验收。每核两个真实版本须通过隔离 VM 验证，普通构建和 Linux 竞态检测应通过，未验收版本继续保持禁用。

## 已完成改动清单

- `internal/corestore/official.go` 的 `Registry.Available` 最多取两页，每页 20 条，第二页仍有下一页才提示截断。
- `internal/corestore/managed_archive.go` 和 `internal/corestore/managed_state.go` 的 `inspectManaged`、`manifest.valid` 共用 `Provider.allowsCompanion`，仅 Xray 可附带根目录的官方 Wintun 依赖及三个指定脚本，全部纳入完整性复核。
- `internal/corestore/managed_test.go`、`internal/corestore/official_test.go`、`internal/corestore/official_paging_test.go` 和 `internal/corestore/compression_test.go` 补齐归档、篡改、两页截断、取消、超时和解压大小边界测试。
- 上述修正详见 [记录 51](docs/51-M1-官方列表与Xray归档兼容修正记录.md)。本轮 `internal/corestore/m1real_windows_test.go` 的 `TestM1RealStore` 调用 `internal/corestore/m1real_cache_windows_test.go` 中的 `ConfigureTestAssets`，可用 `M1_ASSET_CACHE` 按标签与精确资产名只读注入 ZIP。官方 API 和安装校验保持原样。
- [缓存说明 52](docs/52-M1-VM资产缓存测试注入说明.md) 含 VM 操作步骤。仓库外 `work/m1accept/files/` 已重建 `corestore-m1real.test.exe`（12,785,152 字节）及 `engine-m1real-xray.test.exe`（12,066,816 字节）。

## 已运行验证与真实结果

- `gofmt -l .` 无输出，`go build ./...`、`go vet ./...`、`go test ./... -count=1`、`go vet -tags m1real ./internal/corestore ./internal/engine`、`go test -tags m1real ./internal/corestore -run '^TestM1Cache' -count=3 -shuffle=on` 和两份带标签编译均通过。普通构建与引擎测试均不含注入逻辑。
- 最新 VM 官方列表可读，直连资产 CDN 时 sing-box 约 10 分钟收到 6 MB 后超时，Xray 约 10 秒连接超时。缓存模式仅做了本机离线模拟，尚未验收真实版本。

## 未完成事项与下一步第一条指令

1. 先执行 `git status --short --branch`，核对最新 CI 和协调者的 VM 记录，确认尚未复测再继续。
2. 协调者按 [验收说明 49](docs/49-M1-VM验收测试说明.md) 和说明 52 在隔离 Windows 10 x64 VM 更新两份程序，备好 `<缓存目录>\<原始标签>\<资产名>`，设置 `M1_ASSET_CACHE`，用全新 `M1_REAL_ROOT` 运行 `TestM1RealStore`，确认每核两版均安装和回切成功。
3. 同一 VM 用户和根目录使用 `engine-m1real-xray.test.exe` 运行 `TestM1RealEngine`，按 docs/47 §9.2 补齐放行矩阵，逐阶段记录安全结果后再决定准入。

## 关键约束与已排雷结论

- 旧引擎程序内置旧版清单校验，需使用配套版。缓存不可替代官方元数据，缺包即失败，不回退网络。缓存验收与直连 CDN 验收分别记录，生产程序不使用缓存、代理或镜像。
- 保持 8 MiB 单页解压限制、两页上限和 60 秒总预算。不能忽略摘要或绕过版本、协议、作业归属检查。合成测试不能证明真实版本可用。
- 不改旧宿主、前端、绑定及历史文档。禁止本机真实内核或系统代理试验，禁止输出敏感值、校验值、提交标识和个人路径。仓库外二进制不得提交。
