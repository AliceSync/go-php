# 复测与读数

先从仓库根目录校验[Web 试算](WEB_BENCH.md)与[首版报告](PERFORMANCE.md)。以下命令不执行 PHP 或测试程序。

```sh
sha256sum -c docs/bench/source.sha256
python3 -I scripts/report.py
```

[源码清单](bench/source.sha256)覆盖模块声明、根包运行时代码、池和 Web 示例，以及相关测试、计时工具和 4 份 Web 测量 CSV。[首版清单](bench/v1-source.sha256)对应 `40ca659`，仅含模块声明和根包运行时代码。修改解释器后校验不通过是正常现象。[统计脚本](../scripts/report.py)检查样本数量、进程顺序、PHP 模式、迭代次数、大包加载及在线换版记录，再列出各项中位数。结果中的 `lower` 是当前版中位耗时较低的项数。另两列分别要求三轮都低至少 10% 或都高至少 10%。`median_ratio` 对每项以对照耗时除以当前耗时，再取中位数，各项权重相同。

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

## Web 与池

`python3 -I scripts/bench.py --web --core 2` 测量新建 VM、池的两种重置方式和 HTTP 处理函数。加 `--smoke` 仅检查结果。真实 TCP 回环测试需要单独运行。各档并发度、复测命令与本版对首版的 64 项回归见[Web 测试](WEB_BENCH.md)。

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
