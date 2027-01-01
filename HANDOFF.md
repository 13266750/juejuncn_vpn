# Item 472 · M1 验收交接

## 当前总目标与验收标准

完成 sing-box 与 Xray 各两个稳定版本的官方存储、选版、回切和受控进程验收。每核两个真实版本须通过隔离 VM 验证，普通构建和 Linux 竞态检测应通过，未验收版本继续保持禁用。

## 已完成改动清单

- 前序交付见 `docs/48-M1-双内核存储与进程监管实现记录.md` 和 `docs/49-M1-VM验收测试说明.md`。双核存储、进程监管、带标签的验收程序已交付。测试替身竞态已修复，上一轮 CI 已通过 Linux 竞态检测。
- `internal/corestore/official.go` 的 `Registry.Available` 使用独立的 `officialPageSize`，请求与响应均按 20 条限制。
- `internal/corestore/official_test.go`、`internal/corestore/official_paging_test.go`、`internal/corestore/compression_test.go` 覆盖大页、筛选、排序、跨页重复、响应条数、解压边界及五页截断。详见 `docs/50-M1官方发行列表分页修复记录.md`。
- 已重建仓库外 `work/m1accept/files/corestore-m1real.test.exe`，12,709,376 字节。引擎测试程序保持原版。

## 已运行验证与真实结果

- `gofmt -l .` 空，`go build ./...`、`go vet ./...`、`go test ./... -count=1`、`go test ./internal/corestore ./internal/engine -count=1` 和 `go vet -tags m1real ./internal/corestore` 全部通过。
- 上次真实存储测试两核均报 `stage=releases code=invalid_release`。原请求 100 条的解压正文超过 8 MiB。改为 20 条后合成大响应测试通过，本机未运行真实发行下载或真实内核。

## 未完成事项与下一步第一条指令

1. 先执行 `git status --short --branch`，核对当前分支与 [分页修复记录](docs/50-M1官方发行列表分页修复记录.md)，查看最新 CI 和协调者是否已有 VM 结果，避免重复验收。
2. 若未复测，由协调者按 docs/49 在隔离 Windows 10 x64 VM 更新存储测试程序，指定全新 `M1_REAL_ROOT`，先运行 `TestM1RealStore`，确认每核两版均安装和回切成功。
3. 同一 VM 用户继续运行 `TestM1RealEngine`，按 docs/47 §9.2 补齐放行矩阵。记录每个阶段的安全结果后再决定准入。

## 关键约束与已排雷结论

- 不能放宽 8 MiB 单页解压限制、5 页和 60 秒总预算，不能忽略摘要或绕过版本、协议、作业归属检查。合成测试不能证明真实版本可用。
- 不改旧宿主、前端、绑定及历史文档。禁止本机真实内核或系统代理试验，禁止输出敏感值、校验值、提交标识和个人路径。仓库外二进制不得提交。
