# Item 472 · M1 验收交接

## 当前总目标与验收标准

完成 sing-box 与 Xray 各两个稳定版本的官方存储、选版、回切和受控进程验收。每核两个真实版本须通过隔离 VM 验证，普通构建和 Linux 竞态检测应通过，未验收版本继续保持禁用。

## 已完成改动清单

- `internal/corestore/official.go` 的 `Registry.Available` 最多取两页，每页 20 条，第二页仍有下一页才提示截断。
- `internal/corestore/managed_archive.go` 和 `internal/corestore/managed_state.go` 的 `inspectManaged`、`manifest.valid` 共用 `Provider.allowsCompanion`，仅 Xray 可附带根目录的官方 Wintun 依赖及三个指定脚本，全部纳入完整性复核。
- `internal/corestore/managed_test.go`、`internal/corestore/official_test.go`、`internal/corestore/official_paging_test.go` 和 `internal/corestore/compression_test.go` 补齐归档、篡改、两页截断、取消、超时和解压大小边界测试。
- [修正记录 51](docs/51-M1-官方列表与Xray归档兼容修正记录.md) 说明本轮变化。已编译仓库外 `work/m1accept/files/corestore-m1real.test.exe`（12,732,928 字节）及 `engine-m1real-xray.test.exe`（12,066,816 字节）。

## 已运行验证与真实结果

- `gofmt -l .` 无输出，`go build ./...`、`go vet ./...`、`go test ./... -count=1`、`go test ./internal/corestore ./internal/engine -count=1`、`go test ./internal/corestore -shuffle=on -count=3` 和两包各自的 `go vet -tags m1real` 全部通过。
- 上次 VM 用 20 条、五页上限时，sing-box 报 `stage=releases code=timeout`，Xray 六个候选均报 `archive_unsafe`。本轮用合成包和模拟列表复现归档拒绝及第三页请求，修复后回归通过。新程序尚待 VM 验收。

## 未完成事项与下一步第一条指令

1. 先执行 `git status --short --branch`，核对最新 CI 和协调者的 VM 记录，确认尚未复测再继续。
2. 协调者按 [验收说明 49](docs/49-M1-VM验收测试说明.md) 和记录 51 在隔离 Windows 10 x64 VM 更新两份配套程序，用全新 `M1_REAL_ROOT` 运行 `TestM1RealStore`，确认每核两版均安装和回切成功。
3. 同一 VM 用户和根目录使用 `engine-m1real-xray.test.exe` 运行 `TestM1RealEngine`，按 docs/47 §9.2 补齐放行矩阵，逐阶段记录安全结果后再决定准入。

## 关键约束与已排雷结论

- 旧引擎程序内置旧版清单校验，会在恢复时拒绝新版 Xray 清单。配套程序仅重新链接当前 corestore，未改引擎源码。
- 保持 8 MiB 单页解压限制、两页上限和 60 秒总预算。不能忽略摘要或绕过版本、协议、作业归属检查。合成测试不能证明真实版本可用。
- 不改旧宿主、前端、绑定及历史文档。禁止本机真实内核或系统代理试验，禁止输出敏感值、校验值、提交标识和个人路径。仓库外二进制不得提交。
