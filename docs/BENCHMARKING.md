# 复测与读数

从仓库根目录校验[请求控制和自适应测试](CONTROL_BENCH.md)、[项目加载测试](PROJECT_BENCH.md)、[运行时测试](RUNTIME_BENCH.md)、[六组规则初版](SHOWCASE_BENCH.md)、[Web 初版](WEB_BENCH.md)与[首版报告](PERFORMANCE.md)。以下命令不执行 PHP 或测试程序。

```sh
sha256sum -c docs/bench/source.sha256
python3 -I scripts/report.py
```

[源码清单](bench/source.sha256)覆盖当前源文件、测试、工具、示例输入、[请求控制与优化样本](CONTROL_BENCH.md)。[前一版清单](bench/errors-source.sha256)对应[错误接口测试](TESTING.md#error-bridge)。[项目清单](bench/project-source.sha256)对应[项目加载测试](PROJECT_BENCH.md)。[上一轮运行时清单](bench/runtime-source.sha256)与[运行时测试](RUNTIME_BENCH.md)对应。[示例版清单](bench/showcase-source.sha256)对应 `0039fb0`，保留该版 `source.sha256` 的原始内容，需在对应提交核对。[订单池清单](bench/web-source.sha256)对应 `dd294ce`。[首版清单](bench/v1-source.sha256)对应 `40ca659`，仅含模块声明和根包运行时代码。修改解释器后校验不通过是正常现象。[统计脚本](../scripts/report.py)仅汇总历史数据，不计算本轮自适应缓存和请求控制的耗时。它检查样本数量、进程顺序、PHP 模式、迭代次数、大包加载及在线换版记录，再列出各项中位数。结果中的 `lower` 是当前版中位耗时较低的项数。另两列分别要求三轮都低至少 10% 或都高至少 10%。`median_ratio` 对每项以对照耗时除以当前耗时，再取中位数，各项权重相同。

## 在本机运行

需要 Linux、Bash、taskset、awk、Python 3 和受信任的本地 Go 工具链。CPU 2 可改成当前进程允许使用的逻辑 CPU。所有构建和测量结果都写入新的 `.bench/` 子目录。脚本不下载工具、不改系统配置，也不覆盖随仓库发布的结果。

```bash
bash scripts/test.sh check
taskset -cp $$
python3 -I scripts/bench.py --core 2 --smoke
python3 -I scripts/bench.py --core 2
bash scripts/bench-go.sh --smoke 2
bash scripts/bench-go.sh 2
```

上面的命令仅测 Go。去掉 `--smoke` 才做正式计时。将任一正式运行输出的目录传给 `python3 -I scripts/report.py 目录`，可单独读取该组 CSV。复测时尽量保持供电、散热、CPU 频率策略与后台负载稳定，避免同时运行其他基准。

要与本地 PHP 8.5 CLI 对比，检查[计时驱动](../testdata/measure.php)和[脚本列表](TIMINGS.md)，然后提供可信的可执行文件绝对路径。此模式要求 `php -n` 下可用 OPcache 和 tracing JIT。需要额外动态库时加 `--library-dir` 和单个受信任目录的绝对路径。

```bash
python3 -I scripts/bench.py --core 2 --php /usr/bin/php8.5 --smoke
python3 -I scripts/bench.py --core 2 --php /usr/bin/php8.5
```

[脚本计时器](../scripts/bench.py)可另加 `--before /绝对路径`，而 [Go 计时器](../scripts/bench-go.sh)接收 CPU 编号之后的基线目录。它们会**编译并执行该目录中的代码**。仅使用审查过的本地副本，确保模块声明、基准程序和输入一致。路径相同或摘要相符不能代替代码审查。

比较两份 Go 实现时也可执行逐项配对测试。下例把一组 4 个逻辑 CPU 限定为 0 到 3，单并发固定在 CPU 2。请根据可用 CPU 调整。先加 `--smoke` 验证命令，再完整计时。

```bash
python3 -I scripts/bench.py --core 2 --before /绝对路径 --pair-cores 0,1,2,3
```

## 六组示例

```sh
python3 -I scripts/bench.py --runtime --core 2 --before /已审核的旧版目录
python3 -I scripts/bench.py --showcase --core 2 --smoke
python3 -I scripts/bench.py --latency --smoke
python3 -I scripts/bench.py --latency
python3 -I scripts/bench.py --showcase --core 2 --before /已审核的旧版目录
python3 -I scripts/bench.py --calls --core 2 --before /已审核的旧版目录 --php /usr/bin/php8.5
python3 -I scripts/bench.py --core 2 --before /已审核的旧版目录 --pair-cores 0,2,4,6 \
  --repeat Mixed/stockRange/1 --repeat Mixed/sortLabels/1 --repeat Extended/totalStream/1
```

- `--runtime` 对照本地 `0039fb0`，8 轮、每项交替次序，每个样本目标 420 ms。两版都编译同一份[实例方法基准](../method_benchmark_test.go)，并检查规则和 Web 示例源码相同。`ShowcaseVM` 不含结果编码，`ShowcaseParallel` 包含有序 JSON 核验，`HTTPQuote` 在进程内执行。单 P 固定在 `--core`，多 P 使用默认调度。加 `--smoke` 只做预检。
- `--showcase` 测量进入池到重置、生成 JSON 结果、混合并发和 128 项数组读取。`--calls` 单测已加载的函数。两种模式都可省略 `--before`，加 `--smoke` 只做预检。`--calls` 省略 `--php` 时只执行 Go。
- 指定旧版后，脚本在临时 Go 模块里把[同一套代码与输入](../examples/showcase/rules/engine_test.go)分别链接到两个版本。旧版需要相同的 `go.mod` 和 `pool` 接口。仅对比双方共有的调用路径，包含 `PairAt` 的新编码器只测当前版。
- 原生调用需要先审核[脚本及计时程序](../examples/showcase/rules/testdata/native.sha256)。脚本逐个核对摘要后在临时目录运行本地 PHP。复查输入、轮数与各引擎耗时见[运行时对照](RUNTIME_BENCH.md)。
- `--latency` 默认调度 4 个 P、4 个槽位，按轮换顺序测试 4、8、16 个客户端和 `GOGC=50/100/200`。每组独立进程，每个正式样本 103,680 次调用。这个模式不使用 `--core` 绑核。可以直接运行 `go test -count=1 -cpu=4 -tags soak -v -run '^TestShowcaseLatency$' ./examples/showcase/rules` 观察当前 GC 设置下的一轮结果。
- `--repeat` 每次选一项，格式为基准组名、用例名及 P 数，用斜线分隔。只接受 64 个配对项目中的组合。每项交替运行 24 轮，每样本目标 850 ms。输出 `repeat.csv`，与标准六轮数据分开。

## 定位混跑开销

进入 `--runtime` 输出的目录。当前构建的 `current-rules.test` 包含 18 个输入、池和编码逻辑。只运行已审核的本机构建。

```bash
GOMAXPROCS=1 GOGC=100 taskset -c 2 ./current-rules.test \
  -test.run='^$' -test.cpu=1 -test.bench='^BenchmarkShowcaseParallel$' \
  -test.benchtime=4s -test.cpuprofile=mixed.cpu -test.memprofile=mixed.mem
go tool pprof -top ./current-rules.test mixed.cpu
go tool pprof -top -alloc_space ./current-rules.test mixed.mem
```

## 定位示例函数开销

`--calls` 在本次新建的计时目录写入 `current-engine.test`。进入这个目录，用同一份已审核的可执行文件采样。下例只采集运费规则。把 `freight` 换为其他组名即可复测。原始文件可能含本机路径和符号，保留在本地。

```bash
GOMAXPROCS=1 GOGC=100 taskset -c 2 ./current-engine.test \
  -test.run='^$' -test.cpu=1 -test.bench='^BenchmarkShowcaseCall$/^freight$' \
  -test.benchmem -test.count=1 -test.benchtime=4s \
  -test.cpuprofile=freight.cpu -test.memprofile=freight.mem
go tool pprof -top ./current-engine.test freight.cpu
go tool pprof -top -alloc_space ./current-engine.test freight.mem
```

`flat` 只统计函数本身，`cum` 还包括它调用的函数。`alloc_space` 估算运行期间分配过的字节总量，不能据此推算峰值或仍存活的堆。性能采样会改变耗时，正式计时关闭采样。

## 并发与 GC

进入 `--showcase` 输出的目录，使用其中的 `encoded.test`。以下命令重现六轮的配置顺序，末尾另做 CPU 采样。每个进程运行时使用同一个共享池，工作者和槽位数都等于 P。

```bash
set -e
n=0
for order in "50 100 200" "50 200 100" "100 50 200" "100 200 50" "200 50 100" "200 100 50"; do
  n=$((n+1))
  ps="4 8 14"
  if ((n % 2 == 0)); then ps="14 8 4"; fi
  for p in $ps; do
    for gc in $order; do
      printf 'round=%s P=%s GOGC=%s\n' "$n" "$p" "$gc"
      env -i LC_ALL=C GOMAXPROCS="$p" GOGC="$gc" ./encoded.test \
        -test.run='^$' -test.cpu="$p" -test.benchmem -test.bench='^BenchmarkShowcaseParallel$' \
        -test.count=1 -test.benchtime=650ms
    done
  done
done
for p in 4 8 14; do
  env -i LC_ALL=C GOMAXPROCS="$p" GOGC=100 ./encoded.test \
    -test.run='^$' -test.cpu="$p" -test.benchmem -test.bench='^BenchmarkShowcaseParallel$' \
    -test.count=1 -test.benchtime=5s -test.cpuprofile="$p.cpu"
  go tool pprof -top -cum -nodecount=0 -nodefraction=0 ./encoded.test "$p.cpu"
done
```

固定调用次数时使用 Linux 上的 GNU Time 查看最大常驻集。下例沿用同一份 `encoded.test`。

```bash
set -e
for round in 1 2 3 4 5 6; do
  ps="8 14"
  gs="100 200"
  if ((round % 2 == 0)); then ps="14 8"; gs="200 100"; fi
  for p in $ps; do
    for gc in $gs; do
      printf 'round=%s P=%s GOGC=%s\n' "$round" "$p" "$gc"
      env -i LC_ALL=C GOMAXPROCS="$p" GOGC="$gc" /usr/bin/time -f 'RSS=%M user=%U sys=%S' \
        ./encoded.test -test.run='^$' -test.cpu="$p" -test.benchmem \
        -test.bench='^BenchmarkShowcaseParallel$' -test.count=1 -test.benchtime=1179648x
    done
  done
done
```

[三档 GC](bench/showcase/scaling.tsv) · [固定调用数](bench/showcase/memory.tsv) · [并发、GC 与等待时间](SHOWCASE_BENCH.md#scale)

## Web 与池

`python3 -I scripts/bench.py --web --core 2` 测量新建 VM、池的两种重置方式和 HTTP 处理函数。加 `--smoke` 仅检查结果。真实 TCP 回环测试需要单独运行。`0039fb0` 的实测见[示例与 Web 复测](SHOWCASE_BENCH.md)。订单池初版相对首版的 64 项回归见[历史数据](WEB_BENCH.md)。

## 首版测量

- Linux 7.0.0-48-generic amd64，Intel Core Ultra 5 225H，14 个逻辑 CPU。Go 1.27.5，`CGO_ENABLED=0`，`GOGC=100`，未使用 PGO。单核脚本固定 CPU 2。并发测试默认由操作系统调度。配对测试另行限制可用核心。
- PHP 8.5.4 CLI，`-n`，关闭 URL 文件读取与包含，限制脚本目录。CLI 关闭 OPcache。另两种配置打开 CLI 缓存并设置 `file_update_protection=0`，分别禁用 JIT 和启用 64 MiB tracing JIT。逐进程核对[缓存与 JIT 状态](bench/php.csv)，不代表每个函数都被 JIT 编译。
- 本次原生对照及竞态测试用的 PHP 和 GCC 来自 Ubuntu 归档，按签名索引核对[软件包 SHA-256](bench/tools.txt)，在临时目录解包。项目构建和普通测试不依赖这些软件包。
- “调整前”取自本次修改开始时的本地源码，统一模块路径并用相同的外部基准重编。该快照没有公开的 Git 标签。其运行时清单的 SHA-256 为 `a1e00bca92fb39929d8635335f0aa676f5932225dc40ac67db42c2e02d0f4dad`。读者可以重算[原始对照数据](bench/timings.csv)，仅凭当前树无法重建旧实现。关闭优化只能测量当前版本的通用执行路径。

## 采样规则

1. 脚本按 8 组分进程。各项先执行 100 次，计时不含启动、编译和初次装载。Go 经 `VM.Call` 进入脚本，使用 Go 基准框架自动确定迭代次数，目标 240 ms。PHP 通过变量函数调用，按驱动中每项指定的固定次数迭代，使用 `hrtime`。两端均在循环内核对每次结果。短函数受调用方式和计时框架影响更大。
2. 每组独立运行三轮，每轮每项 5 个样本。依次按“当前、调整前、JIT、缓存、CLI”“CLI、缓存、JIT、调整前、当前”“调整前、缓存、当前、JIT、CLI”运行，跳过未选择的引擎。每轮先取中位数，再对三个中位数取中位数。原始数据的 `n` 是该样本的循环次数。
3. [Go 样本](bench/go.csv)中，接入、数据复用、订单请求与并行吞吐量按“当前、调整前、调整前、当前”顺序测量，每次 3 个样本，目标 230 ms，每版取 6 个样本的中位数。仅测当前版的加载和调用用 5 个样本、目标 240 ms，优化开关各 3 个、目标 180 ms。并行的 ns/op 为总墙钟时间除以总操作数，其倒数表示总吞吐。
4. [配对数据](bench/paired.csv)对 50 个脚本、4 个接入测试和 10 项并发配置分别做 6 轮。每轮每项各运行一次，目标 185 ms。奇数轮先测当前实现，偶数轮先测调整前实现。每一对紧邻计时，各自取调整前 / 当前，再汇总 6 个比值的中位数。该值与两个独立中位数相除的结果可能不同。
5. [延迟与 GC](bench/gc.csv)单独采集。每轮 10 万次操作，按单次耗时排位计算百分位数。GOGC 变化、循环引用及回收后的堆变化见[结果说明](PERFORMANCE.md#gc)。

本机 CPU 0～3 的标称最高频率为 4.9 GHz，4～11 为 4.4 GHz，12～13 为 2.5 GHz。没有锁频。调度、功耗和其他负载均会影响结果。配对测试和默认调度下的吞吐量应分开解读。

相同机器也可能有明显波动。这些值没有根据生产流量加权，不是容量承诺。评估自己的服务时还要包含数据转换、Go 回调、每请求的状态隔离以及运行限制。
