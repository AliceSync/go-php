# Go 输入转换与数组复用

这里的测量来自首版 `40ca659`。[Web 示例与虚拟机池实测](WEB_BENCH.md)单独列出。

`php.FromGo` 从 Go 数据构造 PHP 数组。只读输入可以提前转换，之后重复传给 `VM.Call`。字符串键的 map 先按原始键的字节序排列。需要指定键序时用 [`php.Array` 和 `[]php.Pair`](ARRAYS.md#host)。缓存仍需控制总大小、数据版本、过期和租户隔离。

## 包含宿主转换的调用

[基准程序](../embedding_bench_test.go)预先创建 VM 和 PHP 函数。`Integers` 每次把 128 个 Go 整数转换为数组再求和。`Rows` 每次转换 32 个三字段的 Go map 并计算两列乘积之和。`Reuse` 在计时前完成同一份数据的转换。`PairCall` 单独测两个整数参数的 PHP 调用。包含结果检查。

| 调用 | 调整前 ns | 当前 ns | 调整前 / 当前 | 调整前 B / 分配次数 | 当前 B / 分配次数 |
| --- | ---: | ---: | ---: | ---: | ---: |
| `Integers` | 4,639 | 1,721 | 2.70× | 10,600 / 131 | 9,576 / 3 |
| `Rows` | 21,939.5 | 11,547 | 1.90× | 21,864 / 515 | 13,672 / 163 |
| `Reuse` | 558.55 | 540.4 | 1.03× | 0 / 0 | 0 / 0 |
| `PairCall` | 289.1 | 33.88 | 8.53× | 64 / 1 | 0 / 0 |

## 已经是 PHP 数组时

VM 检查传入值的归属、数组宽度和嵌套深度。已共享且经过验证的纯数据数组可缓存深度和最大子数组长度，在下一次调用时直接核对限制。引用、对象、闭包和环不能复用这份摘要。缓存不保留 VM 句柄。[数组构造](../array.go) · [检查逻辑](../vm.go)

[输入](../benchmarks/transfer/transfer.php)来自脚本返回的 40 行记录，四组轮换。每行按顺序含 id、tier、aisle。`Direct` 直接传入，`Reuse` 预先用 `Pairs` 和 `php.Array` 复制，`CopyEach` 每次复制再调用。以下耗时均含校验。复用前预热 100 次，不反映首次检查的成本。

| 函数 | 调整前直接 ns | 当前直接 ns | 预复制 ns | 逐次复制 ns | 直接 B / 次数 | 预复制 B / 次数 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `pickBins` | 22,039 | 8,013 | 7,671.5 | 25,205 | 8,520 / 10 | 8,520 / 10 |
| `effectiveAccess` | 10,369.5 | 1,325 | 1,242 | 17,758 | 0 / 0 | 0 / 0 |
| `firstPage` | 5,649 | 1,715.5 | 1,740.5 | 16,275.5 | 928 / 2 | 928 / 2 |

单份复制本身为 15,024 ns，29,608 B，91 次分配。直接复用和预复制后的单次调用分配相同。

此处的 `snapshotBins` 只处理已知的 40 行数据。它验证每行的三个标量字段，再逐行重建内外两层数组。单次 `Pairs()` 只复制一层，不能隔离嵌套对象或引用。重建还会重新计算追加位置。[追加位置示例](ARRAYS.md#append)

[测试代码](../benchmarks/transfer/prepared_test.go)比较优化开关、跨 VM 复用、键序和错误输入。[6 个样本的中位数](BENCHMARKING.md) · [原始数据](bench/go.csv)

```sh
go test -count=1 -tags transfer,prepared ./benchmarks/transfer
go test -tags transfer,prepared -run='^$' -bench='^BenchmarkPrepared$' -benchmem -cpu=1 ./benchmarks/transfer
```
