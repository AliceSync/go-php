# 六组 PHP 示例

Go 准备输入、注册回调、管理虚拟机池并核对结果。PHP 实现业务规则。命令行和 Web 共用[同一组脚本](../examples/showcase/rules/)及 [18 个输入](../examples/showcase/rules/cases.go)，只需本地 Go 工具链。

```sh
go run ./examples/showcase -list
go run ./examples/showcase
go run ./examples/showcase stock
go run ./examples/showcase -json stock/rollback
go run ./examples/web
```

不带参数运行全部，组名运行三例，完整 ID 运行一例。`-json` 每行输出一条记录，含 `id`、`input`、`output`、`steps` 和 `depth`，不能与 `-list` 合用。

Web 启动后打开 `http://127.0.0.1:8080/examples#stock/rollback`。切换输入会重新执行 PHP。文件标签可以查看规则、入口和依赖模块。浏览器只发送固定 ID。[HTTP 接口与限额](WEB.md#api)

## 逐例核对

| 组与脚本 | 三个输入 ID 的后缀 | 语法和预期行为 |
| --- | --- | --- |
| [积分排名](../examples/showcase/rules/ranking.php) `ranking` | `ties`、`weight`、`empty` | `??=` 聚合，闭包捕获权重，`uasort` 保留键。按积分、胜场降序，完全相同按首次出场顺序。空赛程返回两个空列表 |
| [批次调度](../examples/showcase/rules/stream.php) `stream` | `skip`、`gap`、`full` | `yield from` 委托，`send` 回传是否接受并推进，`getReturn` 取批次计数。`skip` 选中 A、C、D，空批次计为 0，容量为 0 时不选任务 |
| [内容审核](../examples/showcase/rules/review.php) `review` | `retry`、`invalid`、`unknown` | `require_once` 加载[命名空间中的字符串枚举](../examples/showcase/rules/state.php)。`match` 决定转换，异常保留原状态，`finally` 记录轨迹。未知起点返回 `unknown_state` |
| [运费策略](../examples/showcase/rules/freight.php) `freight` | `local`、`remote`、`unknown` | 接口、trait、构造器属性提升、继承和静态箭头函数。Go 回调提供分区首重价，PHP 每件加 500 分，超过 1,000 克的部分每开始 1,000 克加 200 分。跨区四件合计 8,800 分 |
| [依赖解析](../examples/showcase/rules/build.php) `build` | `shared`、`cycle`、`missing` | 递归、引用参数、关联数组插入顺序和 `finally` 清理。共享依赖只访问一次，顺序为 core、api、ui、app。另两例报告 `cycle/app` 与 `missing/core` |
| [库存预留](../examples/showcase/rules/stock.php) `stock` | `rollback`、`repeat`、`invalid` | 解构、写时复制和异常。整单成功才替换余额。重复商品累计扣减，非正数量和未知商品拒绝整单。仅模拟请求内的数组更新，没有持久化或跨请求锁 |

`ranking/ties` 同时展示 PHP 的键转换和稳定排序。字符串 `"07"` 保留原样，`"7"` 转为整数键 `7`。队伍 `7` 和 `A` 同积 6 分且胜场相同，先出现的 `7` 排在前面。`B` 同分但胜场更少。返回有序的二元组列表，保留键类型。

```json
{"arrival":["07",7,"B","A"],"table":[["07",7],[7,6],["A",6],["B",6]]}
```

`stock/rollback` 中 P1 先扣 A 再遇到 B 缺货。P1 的修改未提交，P2 仍能取走原有的 5 件 A。

```json
{"accepted":["P2"],"rejected":[["P1","B"]],"balances":[["A",0],["B",1]]}
```

## 读取执行计量

在这 18 个输入中，`ranking/ties` 用了 424 步，`ranking/empty` 用了 54 步。`freight/remote` 经过闭包、子类、父类和 trait 方法，峰值调用深度为 7。`stock/rollback` 用了 213 步，峰值深度为 4。可用 `go run ./examples/showcase -json` 逐条复核。

`steps` 是解释器的[工作量计费](OPERATIONS.md)，包含批量操作的估算。相同步数的请求会因数据、宿主回调和排队而有不同耗时。设置生产限额时还要测量业务允许的最大输入和异常分支。

## 从 Go 调用

在以本仓库为依赖的模块中运行。示例包 `rules` 只执行预设。换成自己的输入、脚本和校验逻辑时，直接使用 [pool.Config 与 Pool.Run](WEB.md#pool)。

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/AliceSync/go-php/examples/showcase/rules"
)

func main() {
	s, err := rules.New(4, 16)
	if err != nil {
		log.Fatal(err)
	}
	result, report, err := s.Run(context.Background(), "stream/skip")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(result))
	fmt.Println(report.Stats.Steps, report.Stats.PeakDepth)
}
```

1. [初始化](../examples/showcase/rules/suite.go)将入口编译一次，将七个依赖文件编译为只读模块集。每个 VM 都绑定 `go_zone_fee`。同一 `Suite` 可并发调用，展示用的元数据只读。
2. [入口](../examples/showcase/rules/dispatch.php)解构 `$input`，按组名选择固定的 `require`。每次请求独占一个 VM，执行完清空 PHP 会话。等待上限为 16 时，第 17 个等待者会收到 `pool.ErrFull`。实际服务应给排队和执行设置请求截止时间。
3. [结果编码](../examples/showcase/rules/result.go)在归还槽位前调用 [PairAt](ARRAYS.md#host)，只带出独立的 JSON 字节。顶层为 1 到 16 个字符串键的记录，值限整数、最多 128 字节的 UTF-8 字符串、最多两层的连续列表。键、值和列表元素合计最多 256 项。其他形状返回错误。
4. 未知 ID 返回 `rules.ErrUnknown`。缺货、循环依赖、非法事件等是 PHP 的业务结果。脚本超限、回调错误和结果校验失败通过 Go 的 `error` 返回。

## 修改示例

- 只改输入时，编辑 [`cases.go`](../examples/showcase/rules/cases.go) 中对应的预设。顺序有业务含义时使用列表或 [`[]php.Pair`](ARRAYS.md#host)。用 `go run ./examples/showcase -json 组名/输入名` 核对结果和执行计量。
- 改 PHP 规则时，重启 Web 程序以重新嵌入脚本。按业务要求核对预期值，审核脚本差异后再更新[原生对照的 SHA-256](../examples/showcase/rules/testdata/native.sha256)。普通测试也会检查这份清单。
- 处理真实请求可参考[订单示例](WEB.md)。Go 负责解析、校验和授权，只传入数据。模块路径和可调用的 Go 函数由宿主指定。

[精确预期值](../examples/showcase/rules/engine_test.go) · [源码、指令与加密包对照](../examples/showcase/rules/suite_test.go) · [原生 PHP 对照](../examples/showcase/rules/native_test.go) · [函数调用实测](BUILTIN_BENCH.md#calls) · [含 VM 重置的历史数据](EMBEDDING_BENCH.md#runtime)
