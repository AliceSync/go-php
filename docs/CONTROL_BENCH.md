# 请求控制和自适应执行的性能

[原始样本](bench/control/) · [验证记录](bench/control/verification.txt) · [该轮清单](bench/control-source.sha256) · [旧版清单](bench/errors-source.sha256) · [复测说明](BENCHMARKING.md)

本页保留请求控制发布时的测试。当前版本见[会话、类和字符串性能](EMBEDDING_BENCH.md)。

Linux amd64，Intel Core Ultra 5 225H，Go 1.27.5，关闭 cgo。绑定逻辑 CPU 2，`GOMAXPROCS=1`、`GOGC=100`，未锁频。表中列出样本中位数。计时只比较 Go VM 路径。原生 PHP 8.5.4 用于[结果对照](DIFFERENTIAL.md)，未测量新旧版本相对原生 PHP 的吞吐。

## 自适应缓存

[计价样例](../adaptive_test.go)从同一个深继承对象反复读取公开属性、调用实例方法并判断接口。程序预编译，VM 及对象复用，计时前预热 10 次。只切换 `WithAdaptive`，静态优化始终开启。每项 7 轮，每轮目标 240 ms。

| 一次 Go 调用中的迭代数 | 关闭 ns/op | 开启 ns/op | 耗时下降 |
| ---: | ---: | ---: | ---: |
| 1 | 249.9 | 187.8 | 24.8% |
| 1,000 | 132,268 | 73,155 | 44.7% |

四项均为 0 B/op。首次建立的 VM 缓存不计入稳态样本。接收类型稳定、命中率高时收益更大。多态、槽位碰撞和短生命周期脚本可能没有收益。可用 [`vm.AdaptiveStats()`](OPTIMIZER.md#adaptive) 核对本会话命中。

## 新旧版本回归

[旧版](bench/control/prev.txt)为本轮改动前的错误接口版本，[新版](bench/control/current.txt)使用相同的[脚本](../benchmark_test.go)和[实例方法](../method_benchmark_test.go)。交替运行 8 对样本，每轮目标 210 ms。两列各取中位数。配对变化先按同轮计算新版耗时除以旧版耗时，再取中位数并减一。正值表示变慢。

| 样例 | 旧版 ns/op | 新版 ns/op | 配对变化 | B/op | 分配次数/op |
| --- | ---: | ---: | ---: | ---: | ---: |
| Sum10K | 146.95 | 151.95 | +3.65% | 0 | 0 |
| Update1K | 7,991 | 8,030.5 | +0.08% | 65,600 | 2 |
| GoNative | 230.25 | 233.25 | +1.67% | 80 | 1 |
| GoBind | 97.48 | 95.16 | −2.12% | 0 | 0 |
| MethodCalls/pair | 86.46 | 85.375 | −1.90% | 0 | 0 |
| MethodCalls/batch | 2,457 | 2,246.5 | −8.82% | 0 | 0 |

这六项的分配中位数没有变化。求和和通用 Go 回调等路径有回退。短测会受到调频和负载影响，小幅变化不代表稳定差异。

## 请求控制和观察成本

[控制基准](../request_benchmark_test.go)执行预编译的 `$n=3; return $n+4;`。各行单独测量，7 轮，目标 240 ms。请求已创建，超时关闭。诊断样例不产生警告。断点每次进入时查看一个变量，回调立即继续。

| 路径 | ns/op | B/op | 分配次数/op |
| --- | ---: | ---: | ---: |
| 无附加控制 | 104.0 | 0 | 0 |
| 复用请求预算 | 157.2 | 0 | 0 |
| 复用请求预算，每次创建专用执行句柄 | 352.2 | 336 | 4 |
| 开启诊断统计 | 109.6 | 0 | 0 |
| 分析器采集入口帧 | 194.2 | 0 | 0 |
| 入口断点及变量快照 | 269.5 | 160 | 2 |

句柄行包含上下文和通道创建，不含实际投递。仅在需要从外部定向投递时使用。复杂程序开启分析、诊断或调试会关闭可选优化，额外耗时无法用这条短脚本直接外推。

## 预检与发布

[部署样例](../deploy_benchmark_test.go)包含 262 个文件、259 个类型、1,040 处依赖。模块编译与 `Prepare` 在计时前完成。`Publish4` 创建候选池并逐槽执行和校验 `lazy.php`。两种请求路径都含借还、计量、校验和重置，单线程访问四槽池。

| 操作 | ns/op | B/op | 分配次数/op |
| --- | ---: | ---: | ---: |
| Analyze | 459,402 | 687,097 | 4,554 |
| Publish4 | 27,854 | 20,648 | 199 |
| 直接访问池 | 5,166 | 1,168 | 23 |
| 经过 Deployments | 5,203 | 1,168 | 23 |

分析扫描所有模块，探针只访问选定路径。未计解密、网络、持久化版本检查和旧版请求排空。详见[项目部署](DEPLOY.md)。

## 复测

分别在旧版和新版目录用 `CGO_ENABLED=0 go test -c -o "$bin" .` 构建可执行文件，将绝对路径赋给 `prev` 和 `current`。仅运行审核过的代码。可根据本机 CPU 分配修改 `taskset`。

```bash
export GOMAXPROCS=1 GOGC=100
for i in {1..8}; do
    order=("$prev" "$current")
    if ((i % 2 == 0)); then order=("$current" "$prev"); fi
    for bin in "${order[@]}"; do
        taskset -c 2 "$bin" -test.cpu=1 -test.run '^$' -test.benchmem \
          -test.bench '^(BenchmarkRun|BenchmarkMethodCalls)$/^(Sum10K|GoBind|GoNative|Update1K|batch|pair)$' \
          -test.benchtime 210ms
    done
done
taskset -c 2 "$current" -test.cpu=1 -test.run '^$' -test.benchmem \
  -test.bench '^Benchmark(AdaptiveSites|Deploy256|HostControls)$' \
  -test.benchtime 240ms -test.count=7
```
