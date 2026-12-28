# 用 Go PGO 评估构建

这里的测量来自首版 `40ca659`。[Web 示例与虚拟机池实测](WEB_BENCH.md)单独列出。

[Go PGO](https://go.dev/doc/pgo)用 CPU 采样数据指导编译器优化。默认构建未附带采样文件。这组实验只改变 Go 构建选项，PHP 执行优化保持开启，数据与[标准构建](PERFORMANCE.md)分开。

## 结果

在 CPU 2 上先跑 4 项 `Representative` 和 8 项 `Mixed` 收集一个 CPU profile。随后用不同的 13 个脚本和 2 个订单请求策略评估。每项按关闭、开启、开启、关闭的顺序各测 3 次，每个选项共 6 次，取中位数。[180 个样本](bench/pgo.csv)

13 个脚本中 9 个用 PGO 后耗时较低，速度比中位数为 1.032×。订单请求的 `SharedNew` 为 0.979×，`Session` 为 0.878×。速度比超过 1 表示 PGO 更快。建议用真实宿主采样，再用单独流量验证。

| 场景 | 默认 ns | PGO ns | 默认 / PGO | 默认 B/次 | PGO B/次 |
| --- | ---: | ---: | ---: | ---: | ---: |
| `Scenarios/billBatch` | 10,682.5 | 10,135.5 | 1.054× | 400 | 400 |
| `Scenarios/coveredMinutes` | 7,392.5 | 5,995.5 | 1.233× | 2,592 | 2,592 |
| `Scenarios/teamBacklog` | 7,984.5 | 7,516.0 | 1.062× | 1,040 | 1,040 |
| `Scenarios/dispatchWindow` | 3,587.5 | 3,275.5 | 1.095× | 928 | 928 |
| `Scenarios/receiptBytes` | 5,126.0 | 4,965.0 | 1.032× | 836 | 836 |
| `Transfer/balances` | 2,966.5 | 2,972.5 | 0.998× | 7,064 | 7,064 |
| `Transfer/pickBins` | 7,842.5 | 7,424.5 | 1.056× | 8,520 | 8,520 |
| `Transfer/bookTotals` | 914.0 | 903.2 | 1.012× | 0 | 0 |
| `Transfer/adjustFees` | 1,130.5 | 1,185.0 | 0.954× | 176 | 176 |
| `Transfer/effectiveAccess` | 1,290.0 | 1,314.5 | 0.981× | 0 | 0 |
| `Transfer/replaceOutliers` | 1,755.0 | 1,743.0 | 1.007× | 0 | 0 |
| `Transfer/checkOrder` | 1,490.5 | 1,440.5 | 1.035× | 304 | 304 |
| `Transfer/firstPage` | 1,780.5 | 1,885.5 | 0.944× | 928 | 928 |
| `Request/SharedNew` | 20,998.5 | 21,450.0 | 0.979× | 17,968 | 17,968 |
| `Request/Session` | 14,464.5 | 16,470.5 | 0.878× | 10,224 | 10,224 |

## 复测

从仓库根目录运行，按需修改 CPU 编号。采样数据可能包含路径和业务符号，仅在受信环境中保存。

```bash
set -euo pipefail
umask 077
export GOGC=100 CGO_ENABLED=0
export GOWORK=off GOENV=off GOTOOLCHAIN=local GOPROXY=off
export GOFLAGS="-mod=readonly -buildvcs=false"
[[ ! -L .bench ]]
mkdir -p .bench
q=$(mktemp -d "$PWD/.bench/pgo.XXXXXXXX")
echo "$q"
go test -pgo=off -c -o "$q/train" .
taskset -c 2 "$q/train" -test.run='^$' -test.cpu=1 -test.bench='^Benchmark(Representative|Mixed)$' \
 -test.benchtime=350ms -test.cpuprofile="$q/train.pprof" > "$q/train.log"
for m in off on; do
 flag=off
 if [[ $m == on ]];then flag=$q/train.pprof;fi
 go test -pgo="$flag" -c -tags transfer,prepared -o "$q/$m-transfer" ./benchmarks/transfer
 go test -pgo="$flag" -c -tags embedbench -o "$q/$m-service" ./benchmarks/service
done
n=0
for m in off on on off; do
 n=$((n+1))
 echo "$m $n"
 for suite in transfer service; do
  filter='^Benchmark(Transfer|Scenarios)$'
  if [[ $suite == service ]];then filter='^BenchmarkRequest$/^(Session|SharedNew)$';fi
  taskset -c 2 "$q/$m-$suite" -test.run='^$' -test.bench="$filter" -test.benchmem -test.cpu=1 -test.count=3 -test.benchtime=200ms > "$q/$n-$m-$suite.log"
 done
done
```
