# 多文件项目性能

[加载与部署](PROJECT.md) · [基准源码](../project_benchmark_test.go) · [原始记录](bench/project/) · [源码摘要](bench/project-source.sha256) · [验证记录](bench/project/verification.txt)

## 256 个派生类

同一个 88,985 字节模块包，包含一个接口、一个 trait、一个抽象基类、256 个派生类和三个入口。每个请求执行入口、校验整数结果并调用 `ResetForReuse`。不含启动、加解密、HTTP 和 JSON 编码。`Modules` 和 `Project` 使用同一份已解码字节码，均开启解释器优化。

| 请求与加载方式 | µs/次 | B/次 | 分配次数 |
| --- | ---: | ---: | ---: |
| 使用全部，Modules 显式加载 260 文件 | 404.100 | 295,352 | 3,123 |
| 使用全部，Project 显式加载 260 文件 | 185.030 | 32,801 | 514 |
| 使用 4 个类，Modules 显式加载 260 文件 | 256.870 | 263,096 | 2,619 |
| 使用 4 个类，Project 显式加载 260 文件 | 33.227 | 545 | 10 |
| 使用 4 个类，Project 按需加载 8 文件 | 4.926 | 1,136 | 22 |

全量执行时，项目路径用时降低 54.2%，比值 2.18×。差异包含跨文件预链接、单类型登记和清空后复用较大的表。只用四个类时，在同一 Project 上改用按需加载，执行文件从 260 减到 8，耗时比为 6.75×。按需路径利用项目索引，没有注册自定义 PHP 加载器。真实项目若依赖其他文件正文的副作用，不能直接省去显式引入。

## 启动成本

| 同一批内存输入 | ms/次 | B/次 | 分配次数 |
| --- | ---: | ---: | ---: |
| CompileModules + Prepare | 4.301 | 5,851,057 | 35,794 |
| LoadModules + Prepare | 1.394 | 1,418,384 | 14,116 |
| 单独 Prepare | 0.452 | 620,608 | 4,935 |

每版本做一次 `Prepare`，由多个 VM 共享。以全量执行的单次差额估算，约 2.1 次请求可抵消单独准备的耗时。该估算没有计入常驻堆、I/O、密钥解析和机器负载。B/次是 Go 累计分配量。

## 字节码解码对照

[独立样本](../opcode_package_test.go)含一个共享接口及指定数量的实现类。仅计 `LoadModules`。两版都先检查重新编码与原包逐字节相同。基线为本轮开始前的[本地源码快照](bench/runtime-source.sha256)，已包含 `0039fb0` 之后上一轮未提交的优化。本轮减少重复名称和临时布局分配，提前跳过无法在单个文件内完成的预链接。

| 实现类 | ms/次，旧 → 新 | B/次，旧 → 新 | 分配次数，旧 → 新 | 耗时减少 |
| ---: | ---: | ---: | ---: | ---: |
| 128 | 0.973 → 0.615 | 1,018,953 → 712,305 | 14,891 → 7,239 | 36.8% |
| 512 | 4.565 → 2.997 | 4,071,195 → 2,837,975 | 59,436 → 28,819 | 34.4% |

## 虚拟文件系统

[测试](../module_fs_test.go)使用只返回 `7*6` 的内存文件。每格为 ns/次和分配次数。Cold 包含重置，FS 每次读取并编译。Warm 在同一会话重复 `include`。Once 已完成首次引入，只检查 `require_once` 命中。

| 来源 | Cold | Warm | Once |
| --- | ---: | ---: | ---: |
| Modules | 177.4 / 1 | 142.6 / 0 | 111.3 / 0 |
| FS | 2891.0 / 41 | 149.1 / 0 | 100.1 / 0 |

## 多核池吞吐

每个 P 配一个槽位和一个并发调用者，计入借还、写入输入、执行、结果校验及重置。Full 使用全部类，Sparse 使用四个类并按需加载。每秒完成量取每组 `ns/op` 中位数的倒数，不代表请求延迟。

| 负载 | 1P 次/秒 | 4P 次/秒 | 8P 次/秒 | 8P / 1P |
| --- | ---: | ---: | ---: | ---: |
| Full | 5,305 | 16,291 | 22,753 | 4.29× |
| Sparse | 180,963 | 504,032 | 600,962 | 3.32× |

## 复测

Linux amd64，Intel Core Ultra 5 225H，14 个逻辑 CPU，Go 1.27.5，`CGO_ENABLED=0`、`GOGC=100`。每项 7 轮，各列分别取中位数。单核固定在逻辑 CPU 2，多核使用系统调度。两版解码逐轮交替先后顺序，表中的比值按各组中位数计算。所有结果只适用于这些合成负载，没有测量原生 PHP 的吞吐量。

```bash
export GOTOOLCHAIN=local GOPROXY=off GOWORK=off CGO_ENABLED=0 GOGC=100
out=$(mktemp -d)
go test -c -o "$out/project.test" .
taskset -c 2 "$out/project.test" -test.run '^$' -test.cpu 1 \
  -test.bench '^Benchmark(Project256|ModuleLookup|LoadClassPackage)$' \
  -test.benchtime 300ms -test.benchmem -test.count 7
"$out/project.test" -test.run '^$' -test.cpu 1,4,8 \
  -test.bench '^BenchmarkProjectPool$' -test.benchtime 350ms \
  -test.benchmem -test.count 7
```

复测旧版解码时，将本版的 `opcode_package_test.go` 放入基线的独立副本，再构建测试程序。只选择 `^BenchmarkLoadClassPackage$`，每次一轮，依次执行旧新、新旧，共 7 对。对照数据见[旧版](bench/project/before.txt)、[新版](bench/project/after.txt)、[请求与启动](bench/project/single.txt)和[多核池](bench/project/pool.txt)。
