# PHP 性能分析和调试

[完整示例与测试](../inspect_test.go) · [指令与行号](INSTRUCTIONS.md) · [执行配额](OPERATIONS.md#limits) · [强制停止](ERRORS.md)

在仓库根目录执行 `go test -run '^ExampleWithDebugger$' -v .`。示例在 `price.php` 第 3 行返回前检查 `$total`，得到 100。文件执行两次函数调用，分别为入口 `{main}` 和 `price`。

```go
prof := php.NewProfiler(256)
vm := php.New(php.WithProfiler(prof), php.WithDebugger(php.Debugger{
    Breakpoints: []php.Breakpoint{{File: "price.php", Line: 3}},
    Watch:       []string{"total"},
    OnPause: func(_ context.Context, e php.DebugEvent) php.DebugAction {
        top := e.Stack[0]
        fmt.Println(top.File, top.Line, top.Function, e.Variables[0].Text)
        return php.DebugContinue
    },
}))
```

在池中传入 `pool.Config.Profiler` 或 `pool.Config.Debugger`。选项、分析器和调试回调可跨槽位共享。`pool.Deployments.Publish` 的预热调用也会采集，按需分开记录。[池内验证](../pool/runtime_test.go)

两个选项均默认关闭，可独立使用。任一启用时 VM 会禁用可选执行优化，避免跳过函数帧或指令。`WithOptimizations(true)` 无法覆盖此选择。定位热点后，在关闭分析和调试的 VM 上复测业务性能。

## 分析结果

执行后读取 `s := prof.Snapshot()`。`s.Functions` 按文件、作用域类、函数名和定义行聚合。`s.Classes` 按文件和类汇总，`s.Files` 按文件汇总。同一行的同名闭包可能合并。行按上述标识排序。快照可以保存和修改。

| 字段 | 口径 |
| --- | --- |
| `Calls` | PHP 函数帧进入次数，包括入口、方法、闭包和生成器创建。异常退出也计入 |
| `Resumes` | 生成器实际恢复的次数，包含推进、投递和关闭时的恢复。暂停等待时间不计入 |
| `Total`、`Self` | 建立帧后到返回、抛错或挂起的墙钟时间。`Self` 扣除嵌套 PHP 帧，保留 Go 回调及调试停顿 |
| `MemoryCharged`、`SelfMemoryCharged` | 解释器计费字节，含帧扩容和调试快照。后者扣除嵌套 PHP 帧。编译、进入首个 PHP 帧之前的链接等不归入函数 |

按 `Self` 和 `SelfMemoryCharged` 比较热点。汇总 `Total` 或 `MemoryCharged` 会重复统计嵌套调用。Go 绑定和内建函数没有独立行。计费字节与 Go 堆分配量及进程内存不同。

`new(php.Profiler)` 或 `NewProfiler(0)` 最多保留 4,096 个定义。`NewProfiler(n)` 可指定正数上限。超出容量的新定义及文件名、类名、函数名任一超过 1,024 字节的记录汇入 `s.Overflow`。采集器的表和快照由 Go 宿主管理。

多个 VM 可以并发共享采集器。只统计已经退出或挂起的帧。`prof.Reset()` 清空累计数据，运行中的帧退出后仍会写入。重置 VM 不清空采集器。需要隔离版本或租户时使用独立采集器。

## 断点与单步

`OnPause` 在执行指令前同步调用。`Entry: true` 在每次进入最外层 PHP 帧的首条指令暂停，包括由 Go 直接恢复生成器的情况。`Breakpoints` 匹配虚拟文件名和从 1 开始的源码行，文件名为空时匹配所有文件。非正行号和无指令的行不会命中。进入指定行或同一行的指令位置回跳时触发，嵌套调用独立判断。

| 回调返回值 | 行为 |
| --- | --- |
| `php.DebugContinue` | 继续到下一个断点或执行结束 |
| `php.DebugStep` | 在下一条实际执行的指令前暂停，可以进入子调用 |
| `php.DebugNext` | 在本帧换行、回跳或返回上层后暂停 |
| `php.DebugOut` | 返回较浅的 PHP 帧后暂停 |
| `php.DebugStop` | 立即强制停止，`errors.Is` 同时匹配 `php.ErrDebugStop` 和 `php.ErrAborted` |

显式断点在单步期间仍然生效。退出最外层 PHP 帧后，未完成的单步请求随之结束。指令位置 `PC` 从 0 开始，按当前函数编号，可对照 `Disassemble`。`Depth` 记录实际 PHP 深度，`Stack` 从当前帧开始，最多 32 层。

`Watch` 只读取当前作用域指定的前 64 个变量，名称可以带 `$`。包含文件可以读取其调用方作用域。结果 `Variables` 顺序与配置一致。`Defined` 表示存在可读取的槽值。`Text` 提供标量文本，字符串按原始字节截断至 256 字节，`Truncated` 标明截断。`Length` 是字符串原始字节数或数组项数。对象只提供类名，不触发魔术方法。快照没有可写的 PHP 对象句柄。

**宿主约束**　回调应遵守传入的 `ctx`，不要重入当前 VM 或池。调试等待仍消耗截止时间，阻塞中的 Go 回调无法被抢占。快照消耗分配预算。回调 panic 或返回未知动作会强制停止，PHP 的 `catch` 和 `finally` 均无法拦截。已经发生的写入不会回滚。共享调试配置时，回调必须能并发执行。

**隐私**　`Variables` 和 `Text` 默认不参与 JSON 序列化。路径、符号名及变量内容仍可能敏感。按需选择可查看的变量，不要向客户端公开调试事件。
