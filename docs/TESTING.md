# 验证与测试数据

普通构建和 `go test ./...` 只需要本地 Go。仓库没有第三方 Go 模块。下表中的 Bash 脚本均从项目根目录运行。

| 目的 | 命令 | 需要联网 |
| --- | --- | --- |
| 运行默认测试 | `go test ./...` | 否 |
| [内置函数、手册与订单](#builtin-checks) | `go run ./examples/builtins`、`go test -count=1 ./examples/builtins` | 否 |
| [Go 与 PHP 双向错误处理](ERRORS.md) | `go run ./examples/errors -all` | 否 |
| [脚本计费对照](PERFORMANCE_CHECKS.md) | `go test -tags perfcheck -count=1 -v -run '^TestPerformanceBudget$' .` | 否 |
| [内置函数性能与并发](BUILTIN_BENCH.md) | `python3 -I scripts/bench.py --builtins`，可加 `--smoke` 仅核对结果 | 否 |
| [池隔离、超限重建与 GC](BUILTIN_BENCH.md#gc) | `python3 -I scripts/bench.py --builtin-gc`，可加 `--smoke` 只验证隔离 | 否 |
| [消息预览与异常](TEXT_JSON.md) | `go run ./examples/json` | 否 |
| [池内多次调用](SESSION.md) | `go run ./examples/session` | 否 |
| [实验 SIMD](TEXT_JSON.md) 与回退 | `GOEXPERIMENT=simd bash scripts/test.sh check`、`GOEXPERIMENT=simd go test -tags purego ./...` | 否 |
| [长期复用与上下文回收](EMBEDDING_BENCH.md#soak) | `go test -count=1 -cpu=4 -v -tags soak -run '^TestPreviewRetention$/^persistent$' ./examples/json`。另开进程把 `persistent` 换成 `fresh`，再用 `GOEXPERIMENT=simd` 分别复测 | 否 |
| [长消息、失败重建与 GC](../examples/json/soak_test.go) | `go test -count=1 -cpu=4 -v -tags soak -run '^TestPreviewSoak$' ./examples/json` | 否 |
| [请求计量、预热及回滚](REQUEST.md) | `go run ./examples/runtime` | 否 |
| [多态与异常的五条执行路径](DIFFERENTIAL.md) | `go test -count=1 -run "^TestRuntimeCorpus$" ./scripts` | 否 |
| [投递错误与捕获诊断](#error-bridge) | `go run ./examples/errors` | 否 |
| 静态检查、乱序测试、VM 计数对照、业务样例、缓存策略和变化输入 | `bash scripts/test.sh check` | 否 |
| [逐步核对数组顺序](#array-checks) | `go run scripts/checks/arrays.go` | 否 |
| 检测数据竞争，需本地受信的 C 编译器 | `bash scripts/test.sh race` | 否 |
| [对照本机 64 位 PHP 8.5 CLI](#reference)，可选 mbstring | `PHP_CLI=/usr/bin/php8.5 bash scripts/test.sh reference` | 否 |
| 池隔离、故障、HTTP 输入与停机 | `go test -count=1 ./pool ./examples/web` | 否 |
| [千万次试算与 GC](EMBEDDING_BENCH.md#soak) | `go test -count=1 -v -tags soak -run '^TestPricingSoak$' ./examples/web` | 否 |
| [六组规则与 18 个输入](SHOWCASE.md) | `go test -count=1 ./examples/showcase/...` | 否 |
| [六组规则轮换与 GC](../examples/showcase/rules/soak_test.go) | `go test -count=1 -cpu=4 -v -tags soak -run '^TestShowcaseSoak$' ./examples/showcase/rules` | 否 |
| [4 槽位的排队延迟](EMBEDDING_BENCH.md#latency) | `python3 -I scripts/bench.py --latency` | 否 |
| [两池混合回环](../examples/web/loopback_test.go) | `go test -count=1 -v -tags loopback -run '^TestLoopbackExamples$' ./examples/web` | 仅本机回环 |
| [真实 HTTP 回环](SHOWCASE_BENCH.md) | `go test -count=1 -v -tags loopback -run '^TestLoopback$' ./examples/web` | 仅本机回环 |
| 只补齐并校验上游数据 | `bash scripts/test.sh fetch` | 缺文件时 |
| 补齐、校验并测试上游数据 | `bash scripts/test.sh upstream` | 缺文件时 |
| 严格使用现有缓存，缺文件就失败 | `bash scripts/test.sh offline` | 否 |

[脚本](../scripts/test.sh)默认执行 `check`，指定本地 Go 工具链，关闭模块代理和工作区。脚本按 Linux、Bash 4 及以上和 GNU coreutils 编写。首次获取上游文件另需支持 `--proto` 与 `--max-filesize` 的本地 curl。原生对照需 Python 3 和可信 PHP。脚本不会安装这些工具。

## 哪些内容进入 Git

| 位置 | 内容 | 原因 |
| --- | --- | --- |
| [examples](../examples/) | 23 份示例脚本和 1 份原生计时驱动 | Go 示例通过 `go:embed` 使用真实模块。[原生计时驱动](../examples/showcase/rules/testdata/timing.php)单独运行 |
| [testdata](../testdata/) | 7 份工作负载、1 个共用计时驱动、[956 组输入和预期值](../testdata/php85.json) | Go 与 PHP 使用同一份业务逻辑。断网仍能发现类型、排序、返回值或输出变化 |
| [benchmarks](../benchmarks/) | 2 份轮换输入脚本、订单服务的 2 个模块和 1 个参考入口 | 供完整请求及不同输入复测 |
| [scripts/checks](../scripts/checks/) | 3 份原生对照脚本、变化输入预期值、数组顺序模型及校验工具 | 用原生结果或独立的 Go 模型检查 VM 输出 |
| [scripts/php-src.lock](../scripts/php-src.lock) | 上游提交、文件数、相对路径和 SHA-256 | 固定测试范围与内容，不包含上游测试正文 |
| [docs/bench](bench/) | 本次报告使用的样本、运行配置与验证记录 | 无需重跑数千次计时即可复核结果 |
| `.phpt-cache/`、`.bench/` | 上游原文、本机基准、临时构建和历史中间数据 | [Git 忽略](../.gitignore)，不随源码分发 |

项目内的 40 份 PHP 文件是本项目编写的脚本。不要全局忽略 `*.php`，否则新克隆的仓库会缺少编译输入。Git 的[忽略规则](https://git-scm.com/docs/gitignore)只影响未跟踪文件。发布前用 `git ls-files -- .phpt-cache .bench` 检查，预期无输出。用文件管理器压缩整个工作目录时，忽略规则不会生效。发布源码包时仅纳入已审核的项目文件。

<a id="builtin-checks"></a>

## 内置函数、手册与资源限制

[手册](BUILTINS.md)由[同一份可执行示例](../examples/builtins/catalog.go)生成。修改函数时同步维护签名、示例和预期结果。默认测试逐项检查 `php.BuiltinNames()`、样例执行结果和已提交的文档。

```bash
go run ./examples/builtins -markdown > docs/BUILTINS.md
go test -count=1 ./examples/builtins ./examples/errors
go test -count=1 -run '^Test(Builtin|Scalar)' . ./pool
go test -run '^$' -fuzz '^FuzzBuiltinInputs$' -fuzztime=5m -parallel=4 .
go test -run '^$' -fuzz '^FuzzOpcode$' -fuzztime=150s -parallel=2 .
go test -run '^$' -fuzz '^FuzzSpecializations$' -fuzztime=150s -parallel=2 .
```

- [行为用例](../builtin_v2_test.go)在编译结果和重新加载的指令包上分别启停优化，逐项比较严格返回值或异常类。另从既有指令包验证读取和重编码，检查命名空间遮蔽及注册名称冲突。
- [执行限制](../builtin_limits_test.go)验证步数、调用深度、内存、数组上限、取消、诊断与异常位置。[整数计划](../optimizer_local_test.go)、[十进制位数](../optimizer_builtin_internal_test.go)和[连续调用测试](../optimizer_builtin_test.go)比较优化开关下的计量、边界、取消和错误。
- [局部数组](../optimizer_array_local_test.go)检查引用、快照和名称遮蔽。[格式化列表](../optimizer_text_list_test.go)逐字节核对完整输出，覆盖空行、32 KiB 边界、对象转换、预算及中断。[连续编号](../optimizer_string_test.go)核对整数进位和每个分配边界。[整数分组](../optimizer_builtin_internal_test.go)覆盖 8 和 256 项的临界长度及先溢出再抵消的情况。[累加测试](../optimizer_builtin_test.go)对照 1,024 项前后、类型转换及步数耗尽时的状态。
- [类表](../class_group_test.go)让 12 个 VM 共用同一程序，各自加载同名且常量不同的子类，验证静态属性、失败回滚及两种重置路径。
- [池隔离](../pool/builtin_test.go)共享同一份加载后的程序。每次请求检查静态变量、全局变量、自动加载器、JSON 状态、引用和遍历结果。每 127 次强制一次不可捕获的超限，在最后逐槽复用后核对失败、重建与空闲数量。
- 开启 [phpref](#reference) 后，原生 PHP 逐条执行手册示例并通过反射检查签名。另核对[排序、文本、导出及列提取](../builtin_vectors_test.go)、[大小写与编码](../builtin_mb_vectors_test.go)、[舍入、格式化和 Unicode 标量](../builtin_reference_test.go)。损坏的 UTF-8 定位差异见[编码边界](TEXT_JSON.md)。

```bash
# 在 shell 中先配置下文说明的 PHP_CLI、PHP_MBSTRING 等变量
go test -count=1 -tags phpref -run '^TestNativeBuiltin' -v . ./examples/builtins
# 长序列全量对照共 16 批，每批 2,048 组，含上条命令已测的两批
go test -count=1 -tags phpref,soak -run '^TestLongAliasSequences$' -timeout=15m -v .
for gc in 50 100 200; do
  GOGC="$gc" go test -count=1 -cpu=8 -tags soak -run '^TestBuiltinPoolSoak$' -v ./pool
done
GOGC=100 go test -count=1 -cpu=8 -tags soak -run '^TestBuiltinPoolRetention$' -v ./pool
go test -tags soak -cpu=8 -count=1 -run '^(TestShowcaseSoak|TestPreviewSoak|TestPricingSoak)$' \
  ./examples/showcase/rules ./examples/json ./examples/web
```

### 宿主错误转交

[公开接口测试](../host_replay_test.go)组合了两次回调分别返回错误或触发 panic、先查内层或外层、两种优化设置，以及同一会话、`Reset`、`ResetForReuse`、不同 VM 四种情形。共 64 组，另测错误观察器、错误注入和池并发复用。[内部测试](../internal/hostfault/replay_test.go)用只能读取一次的错误检查展开次数、匹配顺序、循环引用和大小上限。模糊测试独立计算错误树的层数和节点数。

```bash
go test -race -count=20 -cpu=1,4,8 -shuffle=on -run '^Test(.*Panic.*|HostErrorReplay)$' . ./internal/hostfault
go test -run '^$' -fuzz '^FuzzPanicReplay$' -fuzztime=90s -parallel=2 ./internal/hostfault
go test -run '^$' -cpu=1 -bench '^BenchmarkHostPanicQueries$' -benchmem -benchtime=10000x -count=3 .
```

[查询基准](../error_bridge_benchmark_test.go)用同一个 VM 和已编译的入口，回调抛出一层 `fmt.Errorf` 包装的错误。`Markers` 和 `FirstCause` 每次重新执行回调，分别检查终止标记、检查标记并匹配原始原因。`CachedCause` 只重复查询先前的错误。缓存占用随错误链增长，随错误对象一起回收。

### 当前源码验证记录

Linux amd64，Go 1.26.8 和 1.27.5，默认 `GOMAXPROCS=6`。使用本地工具链、PHP 8.5.4 CLI、同版 mbstring 和已校验的 PHPT 缓存。[源码清单](bench/source.sha256)共 503 项。下表按每个 Go 版本分别统计。

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 -shuffle=on ./...` | 19 个包通过，无跳过。622 个顶层项目含 601 个测试、15 个模糊测试的种子集和 6 个示例，另有 7,016 个子测试 |
| `bash scripts/test.sh check` | `go vet`、带标签的随机顺序测试、110 项 VM 计数对照及四种执行路径的结果核对通过 |
| `bash scripts/test.sh reference` | 956 组固定预期和原生 PHP 一致，另有 456 组数组引用、168 组嵌套模块与 320 组嵌套空表对照通过。内置函数、语法和示例对照也通过 |
| `bash scripts/test.sh race` | 启用 cgo，21 个包通过 |
| `bash scripts/test.sh offline` | 校验并运行 24 个缓存 PHPT，未下载文件 |
| 实验 SIMD 与回退 | `GOEXPERIMENT=simd` 下的 `check`、`reference`、`-tags purego` 和 `GODEBUG=cpu.avx2=off` 均通过 |
| 数组顺序 | `go run scripts/checks/arrays.go` 四条路径各检查 16 个场景、1,500 个状态和 354,451 个条目 |

Go 1.27.5 另有以下验证。Linux 386 执行默认测试，Linux arm64、macOS arm64、Windows amd64 只做交叉编译。1、4、8 个逻辑处理器配置各重复 20 次重点竞态测试。PHP 长序列全量对照通过 32,768 组，每组 48 次操作，包含常规对照已执行的 4,096 组。Web 回环测试完成 16,384 次报价和 9,216 次示例调用，另有 512 次交错报价。

核对[错误处理](../examples/errors/)、[103 个内置函数](../examples/builtins/)、项目、会话和运行控制示例，生成的手册与仓库文件一致。`sha256sum -c docs/bench/source.sha256` 和 `python3 -I scripts/report.py` 通过。历史性能表保留原采样版本。

### `bd60adf` 验证记录

Linux amd64，主工具链为本机 Go 1.27.5。另用 Ubuntu 的 Go 1.26.8、PHP 8.5.4 CLI 与同版 mbstring，以及竞态检测所需的 GCC 15.2。测试前用系统已有的 Ubuntu 归档密钥校验 InRelease 签名，再核对软件包索引和[各包的 SHA-256](bench/tools.txt)。只解包到临时目录，未安装系统软件包。[计时源码与采样摘要](https://github.com/AliceSync/go-php/blob/bd60adfcc2f5e8970ade3f6d0c481085f2a4ac55/docs/bench/source.sha256) · [计时与 GC](BUILTIN_BENCH.md)

| 检查 | 结果 |
| --- | --- |
| Go 1.26.8、1.27.5 | 默认和 `GOEXPERIMENT=simd` 构建均通过 `check` 与 `reference`。1.27.5 另测 `purego`、关闭 AVX2 的回退和本地缓存的 24 个 PHPT |
| 跨平台编译 | Go 1.27.5、`CGO_ENABLED=0` 下，`go build ./...` 通过 Linux arm64、macOS arm64、Windows amd64 交叉编译。仅在 Linux amd64 执行测试 |
| Go 1.27.5 默认测试 | `go test -count=1 ./...` 通过 18 个包、542 个顶层测试和 5,883 个子测试。开启 `phpref` 后，根包和 `pool` 的语句覆盖率分别为 95.0% 和 92.3% |
| 竞态检测 | `bash scripts/test.sh race` 通过 20 个包，含额外标签启用的基准包。使用 GCC 15.2 和 cgo。另在 1、4、8、14 P 分别重复 3 次根包与池的隔离测试，并在竞态检测下跑完 1,000,200 次调用 |
| 原生对照 | 956 条既有用例、105 条内置行为用例和 102 个手册示例通过。下文列出[分组样本](#reference)。[编码边界](TEXT_JSON.md)中的截断步长另用 Go 测试验证 |
| [模糊测试](../builtin_fuzz_test.go) | 42 个固定脚本只变更输入数据。4 个工作者运行 5 分钟，执行 3,327,133 次，含重复样本。优化开关下的结果、错误和计量一致 |
| 字节码与执行计划模糊测试 | 2 个工作者分别运行 150 秒。[`FuzzOpcode`](../opcode_test.go) 执行 3,350,568 次，检查格式拒绝和有效包往返。[`FuzzSpecializations`](../opcode_fuzz_test.go) 执行 934,866 次，比较普通与优化执行。含重复样本，未发现失败样本 |
| [池与 GC](BUILTIN_BENCH.md#gc) | 三组共 3,000,600 次调用，包含 23,625 次预期超限。加长测试另运行 20,004,000 次，包含 157,481 次预期超限。逐批核对重建与空闲计数 |
| 业务长测 | 订单计价 10,000,000 次，六组规则交错调用 1,036,800 次，消息预览 100,000 次。消息预览中预期失败与重建各 40 次 |
| 下游模块 | Go 1.26.8 和 1.27.5 用独立模块、空缓存和本地文件代理演练从 v0.1.0 升级，未使用 `replace`。两版的 README 最小程序均返回 42。旧版现场编译的类、枚举和生成器程序升级后结果和键序一致，字节码可按原字节写回。另验证 `@latest` 解析、`go mod verify`、加载字节码后入池、Go 绑定、除零异常、失败后重建、两套示例和 `gophp` 安装。公开下载需在[推送标签后另行验证](RELEASING.md) |

<a id="pool-cycles"></a>

### 在同一进程中更换池

另用 `GOGC=100 go test -tags soak -cpu=8 -count=3 -run '^TestBuiltinPoolRetention$' -v ./pool` 在同一测试进程内连续创建三个池。每轮执行 20,004,000 次，合计 60,012,000 次。共 472,443 次预期超限，重建数相同。每轮中点是 10,002,000 次，表中数值为两次强制 GC 之后的 `HeapAlloc` 字节数。每个采样点均有 2 个 goroutine，含测试程序。

| 轮次 | 建池后 | 中点 | 结束 | 后半程变化 | 末 10 个采样点范围 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 294,752 | 493,272 | 519,816 | 26,544 | 513,880 – 526,872 |
| 2 | 502,088 | 531,720 | 526,232 | -5,488 | 518,616 – 533,064 |
| 3 | 508,472 | 523,208 | 531,208 | 8,000 | 528,904 – 538,040 |

第二、三轮结束时的堆占用分别比上一轮多 6,416 和 4,976 字节。运行时及测试进程的驻留对象也计入其中。结合[上下文回收](../pool/pool_test.go)与[全局变量清理](../reuse_globals_test.go)检查对象生命周期，不能仅凭堆曲线判断是否存在泄漏。

## 中断位置与可见状态

`go test -count=1 -run '^Test(Batched|Series|Stream|EnumStream|Integer|Append)Checkpoints$' .` 运行[确定性对照](../optimizer_checkpoint_test.go)和[枚举生成器测试](../optimizer_period_test.go)。用自定义上下文在指定检查次数触发取消或注入 `LogicException`，对照开启和关闭优化时的返回值、异常位置、已写变量、检查次数和 `LastStats`。生成器用例还会在捕获后读取当前项并继续迭代。真实超时取决于系统调度。

需要完整核对枚举生成器时，在根目录执行下列命令。两项测试均离线运行。

```sh
go test -tags soak -count=1 -v -run '^TestEnum(ScheduleModel|StreamAllCheckpoints)$' .
```

- [逐条计费模型](../optimizer_period_model_test.go)分别模拟普通指令、生成器恢复和条件分支附加计费。179,200 组排列共检查 2,546,488 次，包含每个可中断位置及正常结束。
- [脚本对照](../optimizer_period_soak_test.go)使用 2 种比较、10 组余数条件和有键、无键两种遍历。改变初始预算覆盖全部 256 种对齐方式，分别把取消或投递设在第 2 至第 14 次检查。另设在不会到达的第 99 次检查，验证脚本正常结束。共 286,720 对执行，每对分别启用与禁用优化。

<a id="array-checks"></a>

## 数组顺序、引用与动态文件限额

以下命令均可离线运行。前三条包含在 `go test ./...` 中，最后一条单独运行。

```sh
go test -count=1 -run '^Test(ArrayLayouts|ArrayBorrowSlots|IntegerOffsetTransitions|ArrayValidationCache|IterationOrderChanges|ShortArrayGrowth|HostContainerAgreement|LiveForeach|ReferenceBoundaries|PrivatePackedReset)$' .
go test -count=1 -run '^Test(Baseline|Opcode|Sealed)?PHP85$/^(array-order|key-coercion|negative-keys|array-union|array-copy|array-equality|asort-ties-SORT_NUMERIC)$' .
go test -count=1 -run '^Test(ArrayReference|ArrayReplace|ArrayFastPath|ArrayEmptyWrites|IntegerSet|SignedCallback|PrivateOffset|PerformanceContract|VirtualFS)' .
go run scripts/checks/arrays.go
```

| 检查 | 核对方式 |
| --- | --- |
| [数组复制与解绑](../array_reference_test.go) | 456 组固定脚本各在全局和函数作用域运行，覆盖源码与加载字节码、开启与关闭优化。`bash scripts/test.sh reference` 用[相同脚本](../array_native_reference_test.go)对照本机 PHP。另测 64 个槽位和 128 个变量附近的查找路径、限额中断、重置、引用实参的求值顺序和 Go 回写 |
| [引用跨文件](../array_reference_test.go) | 168 组嵌套 `require` 和 `include` 在源码模块、加载字节码和预链接项目中开关优化。覆盖全局、函数内额外变量、已编译槽和生成器挂起、丢弃、结束 |
| [嵌套空表](../array_fast_path_test.go) | 320 组脚本比较 1、2、8、32 层容器中空表的追加键。原生 PHP 用临时参数，VM 经 Go 传回同一份数据两次，覆盖持有与释放外层数组、排序、替换和键提取。另测预算、校验缓存的深度与宽度，确保无关的 32,768 行宿主数据不增加扫描步数或计费字节 |
| [按键覆盖](../array_replace_test.go) | 2,048 组三层有序数组逐项检查键、值与顺序。验证输入不变、引用覆盖、异常捕获、重复键与新增键的额度。连续键覆盖另测 7、8、9、255、256、257、513 项，检查在轮询处取消和注入错误 |
| [优化边界](../array_fast_path_test.go) | 比较整数集合、过滤、切片与局部复制的执行预算。覆盖 32 位与 64 位有符号整数边界，检查回退、快照、VM 复用和并发隔离。另测 96 组空表写入、追加位置和分配限额 |
| [性能用例](../performance_test.go) | 100 个共有场景和 10 个 `array_replace` 场景在四条路径上预热并重复检查结果与计数。计时方法和 [13 项统计工具测试](../scripts/perf_test.py) 见[性能检查](PERFORMANCE_CHECKS.md) |
| [格式化与分隔](../optimize_scalar_test.go) | 45,056 个十进制布局与 `strconv.FormatFloat` 逐位核对。另比较 75,504 个整数部分宽度，检查 5,979 个适用的拆分和拼接布局的长度、步数和分配 |
| [动态文件限额](../module_fs_test.go) | 对照 `Stat` 提前拒绝和流式读取，检查 VM、单次调用、累计请求的错误类型、已用量、申请量、缓存、取消、关闭和池复用。[计费规则](OPERATIONS.md#fs-limits) |
| [键、下标与引用游标](../array_compact_test.go) | 检查字符串键标准化、有序映射、整数溢出、写时复制、引用和遍历中切换索引。另有[生成器挂起时的跨会话拒绝测试](../reuse_test.go) |
| [整数列表复用](../sort_reuse_test.go) | 缩短、再次追加和切换类型，检查旧条目不可见、混合列表不保留指针，已导出的快照和元素引用仍然有效 |
| [存储和查找](../array_layout_test.go) | `TestArrayLayouts` 对照独立的键序切片和键值表执行 6,000 次操作。逐步检查条目顺序、值、列表判定和键查找，覆盖复制与索引切换。`TestIntegerOffsetTransitions` 检查 127/128、1,023/1,024 等边界。`TestArrayBorrowSlots` 核对单槽、多槽、异常退出与宽作用域的绑定释放 |
| [遍历与引用](../iteration_test.go) | `TestLiveForeach` 的 24 例覆盖遍历中删除、追加、重新插入、嵌套遍历和生成器暂停后恢复。`TestReferenceBoundaries` 检查引用共享、解绑及跨 VM 拒绝 |
| [固定预期值](../compat_test.go) | 第二条命令从项目的 956 组固定用例中选出 7 组，按四条执行路径核对 PHP 8.5.4 的预期结果。运行时无需 PHP |
| [连续操作](../scripts/checks/arrays.go) | 每条路径先验证 16 个场景，再用固定种子 `20261228` 重放相同的 1,500 次操作。前 140 次依次写入整数键，之后混合删除、写入与追加 |

连续操作使用独立的 Go 切片和追加计数器作为预期值。每步核对 `foreach`、`array_keys`、`array_values`、`array_is_list`、`PairAt`、`Pairs` 和 `Lookup`，不调用原生 PHP。

关闭优化、默认优化、加载明文指令和加载加密指令各核对 354,451 项，合计 1,417,804 项。这个数包含每步仍在数组中的旧条目和四次重放。[数组行为与已知差异](ARRAYS.md) · [原生排序对照](#reference)

## 可选的 php-src 测试

锁定 [PHP 8.5.4 的源码提交](https://github.com/php/php-src/tree/e5e09d06c13e2d280a4c5066ac3d62d88dbf5b03)。从中选取 24 个简短用例，涉及常用表达式、闭包、枚举、引用遍历、生成器、分支、捕获与排序。上游内容按[原项目许可](https://github.com/php/php-src/blob/e5e09d06c13e2d280a4c5066ac3d62d88dbf5b03/LICENSE)使用。这里仅覆盖选定语义，不能据此推算完整 PHP 测试套件的通过率。

1. 先解析整份清单，检查行数、字节数、路径、重复项与摘要格式。仅从 `https://raw.githubusercontent.com/php/php-src/<提交>/<路径>` 读取缺少的文件。关闭 curl 的默认配置，不跟随重定向，限制连接时长、重试次数和文件大小。详见 [curl 选项](https://curl.se/docs/manpage.html)。
2. 每个文件最多 16 KiB。下载到私有临时文件，HTTP 状态为 200 且摘要匹配后，在同一目录用硬链接原子发布。已有缓存命中也校验。拒绝符号链接、异常内容和损坏文件。失败时保留问题文件，核实来源后将该文件移出缓存再运行 `fetch`。只在所属用户控制的本地目录中运行。
3. [Go 测试](../scripts/phpt_test.go)对将要解释的字节重新计算 SHA-256。[解析器](../scripts/manifest_test.go)只接受 `TEST / FILE / EXPECT` 三个纯文本段。跳过条件、环境配置、清理代码和模式匹配等额外段全部拒绝。[PHPT 格式说明](https://php.github.io/php-src/miscellaneous/writing-tests.html)
4. 每个文件用两个全新 VM 分别关闭、开启优化，不注册宿主函数或模块。限额为 1 秒、10 万步、32 层、4 MiB 逻辑分配、数组 2,048 项、输出 16 KiB。仅比较输出，允许末尾相差一个换行。下载内容不会送入系统 PHP 或 shell。

摘要能发现与已审核内容的差异。更新清单时仍需审核提交来源、每个文件的正文和测试语义。不要自动跟随分支、抓取整套测试或批量执行 `run-tests.php`。修改清单、下载器和验证器时一并审查差异。[下载策略测试](../scripts/fetch_test.go)使用隔离的命令路径及本地模拟响应。

<a id="reference"></a>

## 本地 PHP 对照

先核实本地 `PHP_CLI` 的来源及版本，再检查[运行器](../scripts/checks/replay.py)、[参考程序](../scripts/checks/reference.php)和[固定数据](../testdata/php85.json)。`reference` 校验两份输入的摘要及 CLI 版本，在临时目录中逐项启动 `php -n`，限制目录、网络文件访问、内存与时间。需要指定共享库时，仅传入一个受信目录的绝对路径 `PHP_LIBRARY_DIR`。此模式只执行本项目编写的对照程序。

对照多字节函数和消息预览时，另提供与该 PHP CLI 匹配的、已审核的本地扩展。未设置 `PHP_MBSTRING` 时，跳过 `TestNativeMBString`、`TestNativeJSONPreview`、`TestNativeBuiltinUnicode`、`TestNativeBuiltinMBVectors`、`TestNativeBuiltinBindingsMB` 和 `TestNativeBuiltinManualMB`。所有路径都必须是绝对路径，示例路径按本机实际情况修改。

```bash
PHP_CLI=/usr/bin/php8.5 PHP_MBSTRING=/usr/lib/php/20250925/mbstring.so \
  bash scripts/test.sh reference
```

| 原生对照 | 这轮核对的内容 |
| --- | --- |
| [内置函数](#builtin-checks) | 全部 103 个函数的手册示例和反射签名。另核对 736 组数组、960 组文本、384 组导出与列提取、1,392 组编码及 1,112,064 个 Unicode 标量 |
| [数组和性能样本](../builtin_vectors_test.go) | `array_replace` 与整数集合各 2,048 组。4,096 组短序列各含 24 次操作，4,096 组长序列各含 48 次操作，逐步核对引用读数和最终数组。另核对 1,024 组有符号整数回调和 110 个性能场景的返回值 |
| [数值与格式](../builtin_numeric_reference_test.go) | 13,528 组舍入和格式化、10,416 个二进制浮点输入组合、1,134 组整数格式、2,944 组 `sprintf`，覆盖负零、极大值、动态精度和非法组合 |
| [字符串](../scripts/strings_reference_test.go) | 4,688 组输入 × 8 个函数。另对照 100 个严格与弱类型调用和 18 次函数名查询，比较返回值或异常类别 |
| [mbstring](../scripts/mb_reference_test.go) | 26 个编码名称 × 4,951 条输入。另遍历 65,536 种双字节组合，每种检查 13 个计数结果。再核对 89,118 次截取和 4,896 组偏移边界（含 544 次非法参数），覆盖字节序、截断字符、非法字节和向量边界 |
| [JSON](../scripts/json_reference_test.go) | 12,921 条常规和随机样本、240,896 条字节与语法边界样本、4,941 条分块与 Unicode 边界样本、234 条长数字输入。合计 258,992 条，每条对比 14 个结果，共 3,625,888 项。比较编码字节、校验结果、解码类型、再次编码结果和错误码 |
| JSON 错误优先级 | 20,480 条混合输入 × 7 种深度 × 2 种标志 × 3 种操作，共 860,160 项。分别检查语法校验、对象解码和关联数组解码，包含同一输入中同时出现多种错误的情形 |
| JSON 转义与对象 | 对照 68 组斜杠与引号选项组合、68 组非法转义、63 组混合 Unicode 转义，并测试回调重入、属性修改、枚举、循环引用、异常和错误状态 |
| [消息预览](../examples/json/native_test.go) | 校验 `preview.php` 的 SHA-256 后，用原生 PHP 和同一个 VM 池对照 20 条输入，逐字节核对 8 个正常结果，比较 12 个异常的类型和错误码，并检查重建计数 |
| [数字字符串](../scripts/json_reference_test.go) | 131,072 条字符串 × 默认编码、`JSON_NUMERIC_CHECK`、叠加 `JSON_PRESERVE_ZERO_FRACTION` 三种选项，逐字节对照 393,216 个结果。含前导零、空白、符号、超长指数和浮点舍入分界 |
| [导入](../scripts/import_reference_test.go)、[交集类型](../scripts/types_reference_test.go)、[展开](../scripts/spread_reference_test.go) | 分组导入、DNF 类型、词法魔术常量，20 组生成器键分别用于数组和实参，包含失败时的暂停位置 |

[排序对照](../scripts/sort_reference_test.go)用固定种子生成 512 组记录。每组含 0 至 257 行，覆盖整数边界、相等的数字字符串、长字符串、NUL、同前缀补零、7 和 8 字节边界及 Unicode。仅通过标准输入把 JSON 数据传给固定的 PHP 比较器，取回键和原始行号。两列分别升降序，以 `usort`、`uasort` 的结果核对四条 VM 执行路径的稳定性、键序、类型和值。每一列都为整数或都为字符串，不覆盖任意混合类型的比较器。

[线性求和对照](../scripts/integer_reference_test.go)用 16,384 组输入分别执行直接乘加和带类型的实例方法。将整数与浮点类型、异常、末次键值和金额与 PHP 比较。源码和重新加载的字节码各运行开启和关闭优化两种模式，四条路径还核对执行计量。

[生成器与枚举对照](../scripts/integer_reference_test.go)用 1,024 组输入改变起点、序列长度、偏移、除数、比较目标和初始金额。核对总额、是否仍为整数、最后一个键、枚举名称及生成器返回值。

[整数对照](../scripts/integer_reference_test.go)用 512 组输入覆盖连续键、负键、重复键、数字字符串键和 15 个非零除数。分别核对两条分支的累加结果、按下标改写的数组和未改动的原数组。四条 VM 路径还要给出一致的执行计量。

[对象与生成器对照](DIFFERENTIAL.md)使用 128 组确定性输入、独立 Go 模型和 5 条 VM 执行路径。`reference` 另跑受信任的 PHP 8.5 CLI。

[SPL 对照](../scripts/autoload_reference_test.go)在临时目录写入项目自有的 5 个固定脚本，核对回调顺序、声明时序、接口、重复引入、`finally` 的前序异常和解析失败。打开和关闭优化各比较一次。

[计价对照](../examples/web/native_test.go)先核对内嵌脚本的 SHA-256，然后在临时目录用 PHP 8.5 执行 1,074 笔订单，逐笔与 Go 虚拟机池返回的五个金额字段比较。Go 和 PHP 分别维护测试用的商品单价。与排序测试共用[受限 CLI 启动器](../internal/phpref/cli.go)，不读取上游缓存。

[示例集对照](../examples/showcase/rules/native_test.go)核对[模块摘要](../examples/showcase/rules/testdata/native.sha256)，然后逐项比较 18 个预设和每组 96 个固定种子的变化输入，共 594 次。原生 PHP 每组首次运行入口，后续直接调用已声明的规则函数。Go 侧每次从同一入口执行。运费的分区首重价在 PHP 侧由等价函数提供。Go 测试另将 18 个预设的有序输出与[人工指定的预期值](../examples/showcase/rules/engine_test.go)逐字节比较。

[Go 对照](../compat_test.go)区分标量类型、浮点位模式、字节串、键序、对象类名和异常类型，输出按字节比较。对象属性需由脚本显式返回。未逐字比较警告和异常消息。变化输入由[独立驱动](../scripts/checks/inputs.go)验证，覆盖关闭优化、默认优化、加载明文指令和加载加密指令四条路径。

在 Linux 下还可用同一份 PHP 运行时核对 64 组变化输入和 4 组订单结果。以下命令假定项目绝对路径不含冒号，且本地 PHP 可直接运行。

```bash
set -euo pipefail
[[ ! -L .bench ]]
mkdir -p .bench
out=$(mktemp -d "$PWD/.bench/compare.XXXXXXXX")
(
  cd testdata
  "$PHP_CLI" -n -d allow_url_fopen=0 -d allow_url_include=0 \
    -d "open_basedir=$PWD:$PWD/../scripts/checks" ../scripts/checks/native_inputs.php
) > "$out/variations.csv"
cmp scripts/checks/variations.csv "$out/variations.csv"
"$PHP_CLI" -n -d allow_url_fopen=0 -d allow_url_include=0 \
  -d "open_basedir=$PWD/benchmarks/service" benchmarks/service/check.php
```

## 会话、字符串与 JSON

[该轮源码摘要](https://github.com/AliceSync/go-php/blob/96bd628de90d20a777646c3963c7a8f20bdb2df0/docs/bench/source.sha256) · [验证记录](bench/embedding/verification.txt) · [性能与复测](EMBEDDING_BENCH.md)

| 检查 | Linux amd64 上的结果 |
| --- | --- |
| 普通测试 | Go 1.26.8 和 1.27.5，各 17 包、465 个顶层测试、5,368 个子测试、13 个模糊测试入口和 6 个可执行示例，无跳过 |
| 实验 SIMD | 两版 Go 各增加 1 个 [AVX2 分派测试](../scan_simd_amd64_test.go)。Go 1.27 再加 5 个[通用向量测试](../scan_portable_test.go)。检查向量函数实际处理的字节数和关闭指令集后的回退。另用 `GOAMD64=v3` 复测分派、字符串、数组、池和 PHP 对照 |
| SIMD 分支验证 | Go 1.27.5 根包的同一测试程序分别按默认特性、关闭 AVX2、关闭全部可选特性运行。合并三次的语句覆盖，`scan_simd_amd64.go` 为 153 / 153，`scan_portable.go` 为 184 / 188，余下 4 条为向量宽度不适用时的回退。下方含 PHP 对照的覆盖率单独统计 |
| 竞态与隔离 | 两种构建各跑一轮完整竞态检测。额外在 1、2、4、8、14 个 P 各跑两轮，128 个 VM、两个重置周期，每种构建 327,680 次有状态调用 |
| 模糊测试 | Go 1.27.5 默认和 SIMD 各跑 13 个目标，分别执行 12,349,446 和 10,942,615 次。SIMD 关闭 AVX2 后再跑扫描器与 JSON，执行 3,817,257 次。合计 27,109,318 次，包含重复输入 |
| 语句覆盖率 | Go 1.27.5、SIMD、含本地 PHP 对照。根包 15,241 / 16,014，`pool` 232 / 248，`internal/requestctx` 43 / 43。合计 15,516 / 16,305（95.2%）。其中 JSON 三个实现文件 1,085 / 1,089，`scan_portable.go` 183 / 188 |
| 字节码升级 | 与 `83c7515` 双向读取 7 个程序和 1 组模块的明文及加密包，另核对旧端对末尾展开、新指令和特性位的[不同反应](OPCODE.md) |
| 可移植性 | Go 1.27.5 在 Linux 386 执行测试。Linux arm64、Linux riscv64、Windows amd64、macOS arm64 分别对两种构建交叉编译测试程序，未在这些目标平台运行 |

表格按 `coverage.out` 中的源码区间去重，各包测试命中任意一次即算覆盖。`go tool cover -func` 汇总有名称的函数声明，显示 15,466 / 16,255（95.1%）。两者相差包级变量初始化函数中的 50 条语句，本轮全部执行。语句覆盖率只反映本次测试执行到的 Go 语句。并发调度可能使每次覆盖的分支略有差异。按[本地 PHP 对照](#本地-php-对照)配置工具后，可在仓库根目录复测。

```bash
mod=github.com/AliceSync/go-php
GOEXPERIMENT=simd go test -count=1 -covermode=set -tags phpref \
  -coverpkg="$mod,$mod/pool,$mod/internal/requestctx" -coverprofile=coverage.out \
  . ./pool ./internal/requestctx ./scripts ./examples/...
go tool cover -func=coverage.out
```

- [文档示例](../README.md)在独立临时模块中编译检查，片段补齐了包声明、导入和必要的函数上下文。共 19 段 Go 代码，另在 PHP CLI 与本库核对 6 段 PHP 代码的 7 组输出。
- [会话错误边界](../session_test.go)和[池内会话](../pool/session_test.go)覆盖回调重入、计量、失效句柄、取消、重建、版本固定和回滚。[GC 测试](../gc_test.go)保留 VM 和失效句柄，检查旧上下文及错误原因能否释放。
- [并发排队测试](../pool/pool_test.go)占用唯一槽位，让 96 个调用者竞争 11 个等待位。前两轮取消全部排队请求，第三轮使用无取消信号的上下文并释放槽位。检查每轮的拒绝、取消、完成数和可用容量。[异常上下文测试](../pool/context_test.go)覆盖 `Err`、`Done`、`Value` 抛错后的归还。
- [Unicode 转义测试](../json_test.go)覆盖全部 1,112,064 个 Unicode 标量值。另在连续两段 `\uXXXX` 的第二段逐位替换字节，核对解码和校验对 936 种非法输入均报告语法错误。上面的 PHP 对照包括对应的 1,024 种输入和 432 组长前缀边界。
- [线性求和](../optimizer_edges_test.go)比较有无优化时的整数与浮点结果、异常、末次键值和资源计数。[中断测试](../optimizer_checkpoint_test.go)逐步改变轮询位置，检查取消和注入错误时能观察到的状态。
- [JSON 隔离测试](../pool/json_test.go)让四个槽位同时产生不同错误，重入后再查，归还后要求下一次执行没有残留。另有[长消息](../examples/json/soak_test.go)、[转义边界和预算](../json_test.go)、[扫描器对照](../mbstring_test.go)和[长文本取消](../budget_test.go)。
- 默认构建、`GOEXPERIMENT=simd` 和 `GOEXPERIMENT=simd go test -tags purego ./...` 分别运行，避免只测试当前 CPU 的一条分支。在 amd64 上还可用 `GODEBUG=cpu.avx2=off GOEXPERIMENT=simd go test -count=1 ./...` 检查回退。加 `-run '^Test(AVX2|Vector.*)Dispatch$' -v` 可查看 AVX2 是否生效、通用向量的宽度和模拟状态。
- 用 `GOEXPERIMENT=simd go test -run '^$' -fuzz '^FuzzTextScan$' -fuzztime=120s -parallel=2 .` 单独检查扫描器。把名称换成 `FuzzPHPJSON` 可检查解码、编码、校验与错误状态。`FuzzLoopCheckpoints` 用有界脚本改变循环长度、取余、整数溢出和检查位置，分别注入错误与取消。模糊测试次数包含重复输入。

## 请求、诊断与自适应执行

[该轮源码摘要](bench/control-source.sha256) · [验证记录](bench/control/verification.txt) · [性能与复测](CONTROL_BENCH.md)

- [预算与投递](../request_test.go)验证顺序调用、失败计费、生成器、池重用和旧句柄失效。[取消测试](../request_cancel_test.go)覆盖请求排队、宿主回调、清理与并发读取。
- [预检](../analyze_test.go)和[发布](../pool/deploy_test.go)验证跨文件、动态路径、循环、版本竞争、逐槽探针和回滚。`go run ./examples/runtime` 展示两次上线和一次回滚。
- [调试与性能分析](../inspect_test.go)、[诊断](../diagnostic_test.go)和[池集成](../pool/runtime_test.go)检查重入、快照隐私、异常、中止、重建及状态隔离。
- [原生对照](DIFFERENTIAL.md)使用独立模型和受信任的 PHP CLI。`check` 包含离线模型，`reference` 增加 CLI 对照。下面各节记录对应历史版本的样本。

<a id="error-bridge"></a>
## Go 错误投递与观察

[接口约定](ERRORS.md) · [验证记录](bench/errors/verification.txt) · [投递和竞争](../error_bridge_test.go) · [对象与生成器](../throwable_value_test.go) · [池隔离](../pool/errors_test.go) · [源码和计时摘要](bench/errors-source.sha256)

```sh
go run ./examples/errors
CGO_ENABLED=1 go test -count=4 -cpu=1,4,8 -shuffle=on -race \
  -run '^Test(Raise|CallbackWrapped|Inject|Throw|Observe|Quote|Pool(ReportLastError|EntryWithoutObserver|Observer))' . ./pool ./examples/errors
```

- 16 个 goroutine 在一次阻塞回调期间竞争投递，确认仅一条被接收。另有 400 次投递与执行退出竞争，逐次核对返回值和下一次执行。
- 覆盖暂停的生成器、委托、错误对象跨会话拒绝、前序异常和栈快照、监听器 panic 与分配预算。回调报错并收到强制中止时，普通函数和生成器均跳过 `catch` 和 `finally`。
- 池用例检查已捕获与未捕获的异常、取消、槽位重建、并发上下文和 JSON 字段。宿主原始错误只通过 Go 错误链读取。

### 正常执行成本

[改动前](bench/errors/pre.txt)与[改动后](bench/errors/final.txt)各跑 12 轮，每轮交换先后顺序。基线为[项目加载版本](bench/project-source.sha256)的本地快照。Linux amd64，Core Ultra 5 225H，Go 1.27.5，关闭 cgo，固定 CPU 2，未锁频。两列耗时各取中位数。配对变化先按同轮计算新版耗时除以旧版耗时，再取中位数并减一，正值表示变慢。四项分配次数和字节数均未改变。

| [预编译后 Run](../benchmark_test.go) | 之前 ns/op | 现在 ns/op | 配对变化 | B/op | 分配次数/op |
| --- | ---: | ---: | ---: | ---: | ---: |
| Sum10K | 156.20 | 153.15 | −3.2% | 0 | 0 |
| Update1K | 8,581 | 8,613.5 | +2.1% | 65,600 | 2 |
| GoNative | 249.40 | 242.30 | −2.4% | 80 | 1 |
| GoBind | 107.50 | 102.95 | −3.9% | 0 | 0 |

### 错误处理成本

[基准](../error_bridge_benchmark_test.go)让 Go 回调每次返回同一个普通错误。PHP 捕获后返回 1，或将错误交回 Go。观察器只核对类型和捕获标志并计数。[原始记录](bench/errors/observer.txt)每项 5 轮，表中为中位数。

| 路径 | ns/op | B/op | 分配次数/op |
| --- | ---: | ---: | ---: |
| PHP 捕获 | 1,203 | 656 | 10 |
| PHP 捕获并通知观察器 | 1,241 | 816 | 11 |
| PHP 捕获，Go 再读 LastError | 1,248 | 816 | 11 |
| Go 收到未捕获错误 | 1,363 | 544 | 8 |
| Go 收到未捕获错误并通知观察器 | 1,438 | 704 | 9 |

样本中读取或观察一次多分配 160 字节。更长的调用栈和前序链会增加复制量。微基准不含网络、日志和排队，不能用来估算服务吞吐或证明相对原生 PHP 的速度。小幅差异可能来自调频和系统负载。

复测时在两个源码目录分别设置 `bin` 为不同的输出路径，使用 `CGO_ENABLED=0 go test -c -o "$bin" .` 构建。每轮对两个程序各执行第一条计时命令，奇数轮旧版在先。第二条只对新版运行一次。

```sh
export CGO_ENABLED=0 GOMAXPROCS=1 GOGC=100
taskset -c 2 "$bin" -test.cpu=1 -test.run '^$' -test.benchmem \
  -test.bench '^Benchmark(Run|Call)$/^(GoNative|Sum10K|GoBind|Update1K)$' -test.benchtime 310ms
taskset -c 2 "$bin" -test.cpu=1 -test.run '^$' -test.benchmem \
  -test.bench '^BenchmarkErrorBridge$' -test.benchtime 310ms -test.count=5
```

## 项目加载与异常验证

[实测记录](bench/project/verification.txt) · [源文件与基准摘要](bench/project-source.sha256) · [性能与复测](PROJECT_BENCH.md)

- [自动加载](../autoload_test.go)覆盖闭包、静态与实例方法、Go 回调、注销、重入和失败重试。[PHP 8.5 对照](../scripts/autoload_reference_test.go)同时检查动态语法错误与 `finally`。
- [项目测试](../project_test.go)检查类型替换后的回退、循环、预算、预编译往返与跨 VM 隔离。[池](../pool/project_test.go)验证入口与失败重建。[强制 GC](../project_session_test.go)检查 128 次交替成功和失败的会话，检查 VM 是否清除上轮加载状态，以及错误快照是否脱离会话。
- [异常测试](../throwable_test.go)和[边界测试](../project_errors_test.go)检查错误链、位置、堆栈、输出、宿主中止与回调。条目缺失、权限拒绝、短读、关闭失败和取消另见[虚拟文件](../module_fs_test.go)。
- [自定义加密](../custom_seal_test.go)检查包类型、密钥选择、轮换、认证失败、取消及并发。密钥服务和自定义算法需由部署方另做验证。

## 运行时优化验证记录

以下各节保留历史版本的测试环境与结论。当前版的工具链和覆盖范围见[本轮记录](bench/embedding/verification.txt)。

[本次验证记录](bench/optimization/verification.txt) · [当时的源码和样本摘要](bench/runtime-source.sha256) · [性能明细和慢项](RUNTIME_BENCH.md)

| 检查 | 结果 |
| --- | --- |
| Go 1.27.5 | Linux amd64 默认 11 包，235 个顶层测试、4,881 个子测试、10 个模糊测试入口和 2 个可执行示例，无跳过。扩展模式、竞态检测和 Linux 386 各 13 包通过。未使用最低版本 Go 1.22 实测 |
| 跨会话 | [枚举](../enum_session_test.go)在共享指令包上交错使用 8 个 VM 和不同宿主常量。[重置](../reuse_test.go)覆盖深浅调用、异常、冷启动计费、失效句柄和挂起中的引用遍历。额外在 1P、4P、8P 各跑两轮竞态测试，其中 128 个 VM 的隔离专项合计 196,608 次有状态调用 |
| PHP 8.5.4 | 上述 956 组预期值、512 组排序、512 组整数、1,074 笔订单和 594 个规则输入全部匹配 |
| 模糊测试 | 生成器切换、行表达式、指令特化和有状态优化各 25 秒，合计 739,024 次执行，含重复输入，无失败样本 |
| 强制 GC | 4 槽位、8 个客户端运行 1,036,800 次并逐次检查有序结果和执行计量。另在同一进程分 6 轮创建新池，每轮执行相同次数。每轮结束后都剩 2 个 goroutine，进程存活堆从首轮 568,904 字节增至末轮 605,488 字节。该采样包含运行时和测试框架，不能证明无泄漏 |
| 模块安装 | 空缓存、离线文件代理和独立下游模块，不用 `replace`。模拟 `v0.1.0` 可构建根包与 `pool`，两份调用示例都输出 `42`，可安装并启动 `gophp help`。公开代理需在推送标签后[另行验证](RELEASING.md) |

## `0039fb0` 验证记录

[实测计数与 GC 采样](bench/showcase/verification.txt) · [源码和样本摘要](bench/showcase-source.sha256) · [性能、慢项与复测](SHOWCASE_BENCH.md)

Linux amd64，Go 1.27.5。默认 11 个包、215 个顶层测试、4,849 个子测试、10 个模糊测试入口和 1 个可执行示例。扩展标签下 13 个包通过竞态检测、指针检查和 10 轮乱序测试。语句覆盖率为根包 93.8%、池 91.7%、示例规则 91.4%、Web 86.5%。

| 验证项 | 结果 |
| --- | --- |
| 原生 PHP 8.5.4 | 956 组固定预期、512 组排序输入、512 组整数输入、1,074 笔订单和 594 个示例输入均一致。另离线校验 24 份缓存的上游测试并执行 |
| [示例回放](../examples/showcase/rules/suite_test.go) | 18 个输入 × 源码、明文指令、加密指令 × 优化开关。108 次逐字节核对 JSON，再与池内执行的完整计量比较 |
| [会话隔离](../isolation_test.go) | 在 1、2、4、8、14 个 P 上开启竞态检测，核对 327,680 次有状态 VM 调用、61,440 次池请求和 25,920 次混合规则请求 |
| 强制 GC | 4 个槽位，8 个客户端交错运行 1,036,800 次规则，另用 16 个客户端运行 1,000 万笔订单。每批结束核对计数并强制 GC。两个池分别测试，均无失败、取消、拒绝或重建。另在同一进程重新创建规则池 10 轮，核对 10,368,000 次调用 |
| [排队与执行延迟](SHOWCASE_BENCH.md#latency) | 4 个槽位，4、8、16 个客户端。三档 GC 设置、6 轮共核对 5,598,720 次。开启竞态检测另核对 311,040 次 |
| HTTP 回环 | 本机 TCP 8 轮，131,072 笔订单和 77,824 次跨池混合请求。开启竞态检测另跑 26,112 次，全部成功 |
| [过载恢复](../examples/web/soak_test.go) | 单 P、竞态检测、24 个客户端持续调用进程内订单接口。12,288 次中成功 12,278 次，超时返回 504 共 10 次。每轮后四个槽位均能继续正确计价。关闭竞态检测后另跑 12,288 次全部成功 |
| 模糊测试 | 10 个入口各 240 秒，共 34,204,930 次执行，包含重复输入。未发现失败样本 |
| 平台 | Linux amd64 和 386 跑过测试。Linux arm64、macOS arm64、Windows amd64 只做交叉编译。尚未用最低版本 Go 1.22 实测 |

GC 记录是进程级采样，无法证明任意脚本没有泄漏。并发和本机回环数据也不能代替部署环境的容量验证。默认测试不开监听端口。

## Web 版验证记录

[`dd294ce` 验证记录](bench/web-verification.txt) · [源码和试算样本摘要](bench/web-source.sha256) · [试算、回环与性能回归](WEB_BENCH.md)

Linux amd64，Go 1.27.5。默认测试包含 171 个顶层测试、4,708 个子测试、9 个模糊测试入口和 1 个可执行示例。11 个包通过带扩展标签的竞态检测。语句覆盖率为解释器根包 93.4%、池 91.7%、Web 示例 85.9%。默认测试不开监听端口。

| 验证项 | 结果 |
| --- | --- |
| 原生对照 | PHP 8.5.4 重跑 956 组固定用例、512 组排序输入和 1,074 笔试算订单，全部通过。另测 96 种舍入与门槛组合 |
| 会话隔离 | 在 1、2、4、8、14 个 P 下用竞态检测重复验证。池核对 61,440 次独立调用，底层 VM 核对 327,680 次有状态调用 |
| 回收 | [会话重置](../reuse_test.go)、[池内上下文回收](../pool/pool_test.go)、挂起生成器与 1,000 万次试算均通过 |
| HTTP | 回环测试 131,072 次请求全部成功。另一次开启竞态检测的回环测试通过 16,384 次。单 P 连续模拟压力下的 8 次超时和恢复过程见[过载与内存](WEB_BENCH.md#load) |
| 模糊测试 | 9 个入口各 120 秒，共 13,556,860 次执行，其中订单解码 848,183 次。计数包含重复输入 |
| 平台 | Linux amd64 和 386 实测，Linux arm64、macOS arm64、Windows amd64 仅交叉编译。未用最低版本 Go 1.22 工具链实测 |

## 首版验证记录

[首版验证记录](bench/verification.txt) · [首版摘要](bench/v1-source.sha256) · [脚本覆盖范围](COMPATIBILITY.md) · [速度测试](PERFORMANCE.md) · [复测命令](BENCHMARKING.md)

首版 `40ca659` 在 Linux amd64 使用 Go 1.27.5 和 PHP 8.5.4。默认测试包含 146 个顶层测试、4,708 个子测试和 8 个模糊测试入口。带扩展标签的 9 个包通过了竞态检测，解释器根包的语句覆盖率为 93.4%。

| 验证项 | 实测范围 |
| --- | --- |
| 固定对照 | PHP 8.5.4 核对 956 组预期值。Go 分别用关闭优化、默认优化、明文和加密指令重放 |
| 双列稳定排序 | 512 组输入共 26,831 行。2 种函数 × 4 种方向组合 × 4 条路径，累计核对 858,592 行 |
| 变化输入 | 每条路径对照 64 × 37 个整数和有序键，并比较四条路径的执行计量 |
| 上游测试 | 24 个选定 PHPT，分别打开和关闭优化。缓存另验证损坏、缺失、重复下载与并发写入 |
| 并发和隔离 | 竞态检测下以 1、2、4、8、14 个 P 各跑两次。单次 128 个 VM、每个两轮会话，每轮 128 次有状态调用。合计 327,680 次 |
| 回收与换版 | [2,000 个挂起的生成器](../gc_test.go)、[500 万次操作](PERFORMANCE.md#gc)、[加密模块在线换版](RELOAD.md)及[大包边界](LARGE.md) |
| 模糊测试 | 8 个目标各 120 秒，共 11,703,180 次执行。次数包含重复输入，不代表覆盖了同样数量的不同程序 |

当前模块声明 Go 1.26。旧版记录中的 Go 1.22 对应当时的 `go.mod`。上述数据不能代替在目标操作系统和最低版本工具链上验证。脚本超限采用协作式中止。运行未受信代码前请阅读[进程与权限边界](../SECURITY.md)。
