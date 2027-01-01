# M1 sing-box 官方归档依赖放行记录

2027-01-01 · Item 472 · 本机离线回归通过，隔离 VM 待协调者复测

## 现场证据

协调者在隔离 Windows 10 x64 VM 使用[记录 52 的缓存模式](52-M1-VM资产缓存测试注入说明.md)，直连官方 API 获取列表和摘要，从测试缓存读取官方原始 ZIP。sing-box 1.14.13、1.14.12 均通过传输、大小和摘要校验，随后在 `[downloading verifying]` 阶段报 `archive_unsafe`，未进入解压。同期 Xray 26.12.31、26.12.22 已通过存储测试中的安装、选版、回切和租约复核。

协调者列出的 `sing-box-1.14.13-windows-amd64.zip` 条目如下。仅此版本提供了逐文件大小。

| ZIP 内相对路径 | 未压缩字节数 |
| --- | ---: |
| `sing-box-1.14.13-windows-amd64/libcronet.dll` | 9,901,056 |
| `sing-box-1.14.13-windows-amd64/LICENSE` | 808 |
| `sing-box-1.14.13-windows-amd64/sing-box.exe` | 73,861,120 |

原有 `Provider.allowsCompanion` 仅给 Xray 的指定文件开例外。首个条目 `libcronet.dll` 不符合通用数据文件规则，归档预检因而拒绝整包。修复前，普通安装和带缓存的合成包均复现同一错误。

## 放行边界与完整性

- `internal/corestore/managed_archive.go` 的 `inspectManaged` 先检查条目安全性、大小并确认唯一入口，再按入口目录检查随包文件。DLL 可以先于入口出现。仅当入口是 `sing-box-<版本>-windows-amd64/sing-box.exe` 时，允许同目录、区分大小写的 `libcronet.dll`。版本取自本次授权发行，根目录入口不获得这个例外。旧包可继续不带该依赖。
- `LICENSE` 等文档规则不变。拒绝根目录、其他版本目录、子目录、改名、大小写变体和重复项，以及其他 DLL 和未批准脚本。Xray 仍仅允许[记录 51](51-M1-官方列表与Xray归档兼容修正记录.md)列出的根目录 `wintun.dll` 和三个指定脚本。通用扩展名列表与正式版本准入表均未改动。
- `internal/corestore/managed_state.go` 的 `manifest.valid` 根据已核准的 `Program` 取得同一个目录，复用 `allowsCompanion`。待提交、恢复与已发布的清单沿用同一校验规则。无需变更清单格式。
- 原有 `unpackManaged` 和 `extractFile` 将 DLL 作为普通文件写入私有目录。`inventory` 记录相对路径、文件身份、大小和摘要。`managedRecord.verify` 比对目录清单，并通过 `matchesArchive` 与保留的官方 ZIP 逐文件复核。即使同步改写本地清单，内容替换也会被拒绝。
- 唯一程序入口仍是已核验的 EXE。`Program.Pin` 在选版和启动前复核，Windows 租约持有文件只读句柄，`Lease.Recheck` 再检查整个目录。管理器不主动加载 DLL，不从当前工作目录或搜索路径补找依赖，不修改搜索路径。已登记的 DLL 缺失时拒绝使用该版本。

## 离线验证

Windows amd64、Go 1.26.0，使用模拟 API 与合成文件，未在本机请求真实发行资源、启动真实内核或操作系统代理。

| 改动的测试文件（位于 `internal/corestore/`） | 验证结果 |
| --- | --- |
| `managed_test.go` | 三文件布局安装、恢复、选版、入口路径和租约通过。两核均覆盖中断发布恢复。拒绝错误布局、跨内核依赖、其他 DLL、脚本和重复项。租约期间新增 DLL、等长篡改和缺失均被发现。 |
| `managed_integrity_test.go` | 核对 DLL 清单指纹。错误目录、改名和大小写变体无法通过清单校验。篡改 DLL 后重新生成本地清单仍无法选版。 |
| `m1real_cache_windows_test.go` | 两个合成 sing-box 版本按官方三文件顺序经过缓存传输和安装，Xray 缓存回归通过。 |

`gofmt -l .` 无输出。以下命令全部通过。

```text
go build ./...
go vet ./...
go test ./... -count=1
go test ./internal/corestore ./internal/engine -count=1
go test ./internal/corestore -shuffle=on -count=3
go vet -tags m1real ./internal/corestore ./internal/engine
go test -tags m1real ./internal/corestore -run '^TestM1Cache' -count=3 -shuffle=on
```

## VM 配套程序与下一步

两份程序均通过 `go test -c -tags m1real` 重建至仓库外的 `work/m1accept/files/`，已核对 Windows amd64 格式和两份程序内的清单校验符号。引擎源码未改。旧引擎验收程序内置的旧规则会拒绝新清单，请配套替换。

| 验收程序 | 字节数 | 用例 |
| --- | ---: | --- |
| `corestore-m1real.test.exe` | 12,810,240 | `TestM1RealStore` |
| `engine-m1real-xray.test.exe` | 12,067,328 | `TestM1RealEngine` |

协调者按[验收说明 49](49-M1-VM验收测试说明.md)和[缓存说明 52](52-M1-VM资产缓存测试注入说明.md)在全新验收根复测两核各两个版本。先确认存储、选版、回切和租约通过，再在同一 VM 用户与验收根下复测引擎。分别记录缓存验收与直连结果。此次离线结果不构成真实版本准入依据。
