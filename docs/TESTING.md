# 验证与测试数据

普通构建和 `go test ./...` 只需要本地 Go。仓库没有第三方 Go 模块。下表中的 Bash 脚本均从项目根目录运行。

| 目的 | 命令 | 需要联网 |
| --- | --- | --- |
| 运行默认测试 | `go test ./...` | 否 |
| [请求计量、预热及回滚](REQUEST.md) | `go run ./examples/runtime` | 否 |
| [多态与异常的五条执行路径](DIFFERENTIAL.md) | `go test -count=1 -run "^TestRuntimeCorpus$" ./scripts` | 否 |
| [投递错误与捕获诊断](#error-bridge) | `go run ./examples/errors` | 否 |
| 静态检查、乱序测试、业务样例、缓存策略和变化输入 | `bash scripts/test.sh check` | 否 |
| [逐步核对数组顺序](#array-checks) | `go run scripts/checks/arrays.go` | 否 |
| 检测数据竞争，需本地受信的 C 编译器 | `bash scripts/test.sh race` | 否 |
| 对照 956 组预期值、512 组排序输入、512 组整数输入、1,074 笔试算订单、594 个示例输入、128 组对象与生成器输入和一组多文件异常与 SPL 流程，需显式提供本地 64 位 PHP 8.5 CLI | `PHP_CLI=/usr/bin/php8.5 bash scripts/test.sh reference` | 否 |
| 池隔离、故障、HTTP 输入与停机 | `go test -count=1 ./pool ./examples/web` | 否 |
| [千万次试算与 GC](bench/showcase/verification.txt) | `go test -count=1 -v -tags soak -run '^TestPricingSoak$' ./examples/web` | 否 |
| [六组规则与 18 个输入](SHOWCASE.md) | `go test -count=1 ./examples/showcase/...` | 否 |
| [六组规则轮换与 GC](../examples/showcase/rules/soak_test.go) | `go test -count=1 -cpu=4 -v -tags soak -run '^TestShowcaseSoak$' ./examples/showcase/rules` | 否 |
| [4 槽位的排队延迟](RUNTIME_BENCH.md#latency) | `python3 -I scripts/bench.py --latency` | 否 |
| [两池混合回环](../examples/web/loopback_test.go) | `go test -count=1 -v -tags loopback -run '^TestLoopbackExamples$' ./examples/web` | 仅本机回环 |
| [真实 HTTP 回环](SHOWCASE_BENCH.md) | `go test -count=1 -v -tags loopback -run '^TestLoopback$' ./examples/web` | 仅本机回环 |
| 只补齐并校验上游数据 | `bash scripts/test.sh fetch` | 缺文件时 |
| 补齐、校验并测试上游数据 | `bash scripts/test.sh upstream` | 缺文件时 |
| 严格使用现有缓存，缺文件就失败 | `bash scripts/test.sh offline` | 否 |

[脚本](../scripts/test.sh)默认执行 `check`，指定本地 Go 工具链，关闭模块代理和工作区。脚本按 Linux、Bash 4 及以上和 GNU coreutils 编写。首次获取上游文件另需支持 `--proto` 与 `--max-filesize` 的本地 curl。原生对照需 Python 3 和可信 PHP。脚本不会安装这些工具。

## 哪些内容进入 Git

| 位置 | 内容 | 原因 |
| --- | --- | --- |
| [examples](../examples/) | 18 份示例脚本和 1 份原生计时驱动 | Go 示例通过 `go:embed` 使用真实模块。[原生计时驱动](../examples/showcase/rules/testdata/timing.php)单独运行 |
| [testdata](../testdata/) | 6 份工作负载、1 个共用计时驱动、[956 组输入和预期值](../testdata/php85.json) | Go 与 PHP 使用同一份业务逻辑。断网仍能发现类型、排序、返回值或输出变化 |
| [benchmarks](../benchmarks/) | 2 份轮换输入脚本、订单服务的 2 个模块和 1 个参考入口 | 供完整请求及不同输入复测 |
| [scripts/checks](../scripts/checks/) | 3 份原生对照脚本、变化输入预期值、数组顺序模型及校验工具 | 用原生结果或独立的 Go 模型检查 VM 输出 |
| [scripts/php-src.lock](../scripts/php-src.lock) | 上游提交、文件数、相对路径和 SHA-256 | 固定测试范围与内容，不包含上游测试正文 |
| [docs/bench](bench/) | 本次报告使用的样本、运行配置与验证记录 | 无需重跑数千次计时即可复核结果 |
| `.phpt-cache/`、`.bench/` | 上游原文、本机基准、临时构建和历史中间数据 | [Git 忽略](../.gitignore)，不随源码分发 |

项目内的 28 份 PHP 文件是本项目编写的脚本。不要全局忽略 `*.php`，否则新克隆的仓库会缺少编译输入。Git 的[忽略规则](https://git-scm.com/docs/gitignore)只影响未跟踪文件。发布前用 `git ls-files -- .phpt-cache .bench` 检查，预期无输出。用文件管理器压缩整个工作目录时，忽略规则不会生效。发布源码包时仅纳入已审核的项目文件。

<a id="array-checks"></a>

## 数组顺序验证

以下命令都可离线运行。前两组包含在 `go test ./...` 中。第三条是可选检查，需单独运行。

```sh
go test -count=1 -run '^Test(ArrayLayouts|ArrayValidationCache|IterationOrderChanges|ShortArrayGrowth|HostContainerAgreement|LiveForeach|ReferenceBoundaries)$' .
go test -count=1 -run '^Test(Baseline|Opcode|Sealed)?PHP85$/^(array-order|key-coercion|negative-keys|array-union|array-copy|array-equality|asort-ties-SORT_NUMERIC)$' .
go run scripts/checks/arrays.go
```

| 检查 | 核对方式 |
| --- | --- |
| [键、下标与引用游标](../array_compact_test.go) | 检查字符串键标准化、有序映射、整数溢出、写时复制、引用和遍历中切换索引。另有[生成器挂起时的跨会话拒绝测试](../reuse_test.go) |
| [存储和查找](../array_layout_test.go) | `TestArrayLayouts` 对照独立的键序切片和键值表执行 6,000 次操作。逐步检查条目顺序、值、列表判定和键查找，覆盖复制与索引切换 |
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

接着，[排序对照](../scripts/sort_reference_test.go)用固定种子生成 512 组记录。每组含 0 至 257 行，覆盖整数边界、相等的数字字符串、长字符串、NUL 和 Unicode。仅通过标准输入把 JSON 数据传给固定的 PHP 比较器，取回键和原始行号。两列分别升降序，以 `usort`、`uasort` 的结果核对四条 VM 执行路径的稳定性、键序、类型和值。每一列都为整数或都为字符串，不覆盖任意混合类型的比较器。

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

## 请求、诊断与自适应执行

[本轮源码摘要](bench/source.sha256) · [验证记录](bench/control/verification.txt) · [性能与复测](CONTROL_BENCH.md)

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

项目声明 Go 1.22。上述数据不能代替在目标操作系统和最低版本工具链上验证。脚本超限采用协作式中止。运行未受信代码前请阅读[进程与权限边界](../SECURITY.md)。
