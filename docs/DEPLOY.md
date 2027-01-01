# 项目依赖检查、预热与换版

[多文件项目](PROJECT.md) · [池配置](WEB.md#pool) · [包认证](OPCODE.md) · [换版测试与完整示例](../pool/deploy_test.go)

```sh
go test -count=1 -run 'Analyze|Deployments' . ./pool
go test -run '^$' -bench '^BenchmarkDeploy256$' -benchmem .
```

## 编译后检查依赖

调用 `report, err := modules.Analyze(ctx)`，检查报告后再用 `project, err := modules.Prepare(ctx)` 构建可共享的类型索引。已持有项目可直接调用 `project.Analyze(ctx)`。分析只扫描编译指令，无需源码，不读动态文件，不运行 PHP 或宿主回调。加载预编译包后可执行相同流程。

| [报告](../analyze.go)字段 | 含义 |
| --- | --- |
| `Files`、`Types` | 按路径排序的模块列表和去重后的顶层类型数。计入延迟声明，不把条件声明加入类型索引 |
| `Dependencies` | 每处引用的 `File`、`Line`、`Kind`、`Name`、`State` 和命中的 `Target`。顶层类型声明的依赖另带 `Owner`，行号取声明行 |
| `Duplicates` | 顶层类型或函数同名时给出两处位置。类型名和函数名分别按 ASCII 忽略大小写。`Prepare` 拒绝重复类型，同名函数可能在加载第二个文件时冲突 |
| `FileCycles` | 直接引入及跨文件类型引用形成的强连通分量，包含显式自引入。`require_once` 等可能让循环安全结束 |
| `TypeCycles` | 继承、接口与 trait 引用形成的强连通分量。包含同一文件内的循环，跳过名称有歧义的类型 |

`State` 可为 `DependencyResolved`、`DependencyBuiltin`、`DependencyMissing`、`DependencyDynamic`、`DependencyInvalid` 或 `DependencyAmbiguous`。分别表示命中静态模块、内建类型、在静态集合中缺失、须在运行时确定、非法模块路径和重复类型目标。报告顺序确定，调用者可修改返回的切片。文件名、类型名和路径可能含私有信息。

分析会扫描函数、方法、闭包和未执行分支。`require`、`include` 及其一次性形式可识别字符串、`__DIR__`、`__FILE__` 和两个相邻常量的直接拼接。文件查找采用[运行时规则](ARCHITECTURE.md#modules)。`new`、静态方法、静态属性读取及类常量读取只在最多 64 条简单直线指令中回找字面类名。复杂表达式、`self`、`parent` 和 `static` 可能标为动态。名称以字节码为准，部分已转小写。

报告不推断变量值、实际分支、加载顺序或宿主行为，也不覆盖普通函数调用、`::class`、`instanceof`、类型注解、反射式查找和任意 SPL 路径。模块缺失可能由 `WithFS` 或 SPL 补足，`include` 还可能用于探测可选文件。循环组列出成员，顺序不代表执行轨迹。发布策略由宿主决定，`Publish` 不会自动拒绝报告中的项目。

[分析器](../analyze.go)最多接受 16,384 个模块，顶层声明总数和依赖条数各限 131,072。模块名、声明名和引用名等累计计量上限为 32 MiB，扫描与解析工作量上限为 8,388,608 个计量单位。超过限制可用 `errors.Is(err, php.ErrLimit)` 判断。取消或超限时不返回部分报告。

## 验证并发布

`pool.Deployments` 零值可用，不可复制。下例假定已准备好 `project`，其入口对输入 7 返回整数 14。

```go
func publish(ctx context.Context, d *pool.Deployments, project *php.Project, number uint64) error {
    cfg := pool.Config{
        Project: project, Entry: "main.php",
        Size: 4, MaxWaiting: 8,
        Limits: php.Limits{Timeout: 100 * time.Millisecond},
    }
    probe := pool.Probe{
        Input: php.Int(7),
        Check: func(v php.Value) error {
            if v != php.Int(14) {
                return errors.New("unexpected amount")
            }
            return nil
        },
    }
    return d.Publish(ctx, number, cfg, probe)
}
```

1. 从可信发布记录读取大于零、严格递增的发布号。单独完成包认证与版本授权。`Publish` 使用 [`pool.New`](../pool/pool.go) 创建独立候选池，逐个槽位绑定函数。
2. 每个槽位按顺序执行一次实际入口，传入同一个纯数据 `Probe.Input`，`Check` 和 [`Session`](SESSION.md) 必须提供且只提供一个。前者在入口结束后校验数据，后者在同一次执行中继续调用 PHP。请用带字段名的 `Probe` 字面量。即使返回正确，`Report.LastError` 有值也默认拒绝。允许脚本主动降级时显式设置 `AllowCaught: true`。执行错误、校验错误或重置错误均会阻止发布。
3. 每次探针后照常清空 PHP 会话。默认保留可复用的空缓冲区，`DiscardBuffers` 开启时连这些缓冲区也丢弃。探针不会保留已执行声明或动态文件缓存，不计入池的 `Completed`。预热会触发已配置的性能分析、调试和诊断。仅探测选定输入，其他业务分支还需单独测试。
4. 全部成功后一次原子交换发布。`d.Run(ctx, input, read)` 和 `d.RunSession(ctx, input, fn)` 返回版本、报告和错误。两者在排队前固定版本，进行中的请求继续使用原池。`d.Stats()` 返回当前池版本及其计数。旧池回滚后沿用原计数。

[运行示例](../examples/runtime/main.go)将预热和用户调用分开计量。`Publish` 传入请求上下文时，每个槽位都会消耗一次执行预算。多槽位预热不要复用[一次性执行句柄](REQUEST.md)。

预热会真实执行 Go 绑定、PHP 代码与观察器。应使用无副作用的测试输入，设置上下文截止时间和 VM 限制。`Bind`、`Check`、`Session` 与宿主 I/O 须自行配合取消。`Bind`、`Check`、`Session` 和 `read` 发生 panic 时，返回的错误同时匹配 `php.ErrHostPanic` 和 `php.ErrAborted`。预热失败保留当前版本，外部副作用不会自动撤销。不同版本使用独立且稳定的脚本来源和宿主配置，动态文件系统若会变动，回滚也无法还原已改动的外部内容。

## 回滚和并发边界

`current, previous := d.Versions()` 返回同一快照中的两个版本。`Number` 是发布号，`Source` 是最初构建该池时的发布号，零表示不存在。先后发布 10 和 11 后，授权调用 `d.Rollback(ctx, 12, 10)` 会恢复第 10 版的池，新请求看到 `Number=12`、`Source=10`。第三个实参匹配 `previous.Number`。回滚无需再次预热，仅可恢复上一池一次，之后必须重新发布才能再次获得回滚目标。

| 结果 | 处理 |
| --- | --- |
| `pool.ErrUnpublished` | 尚无可用版本，先执行并检查 `Publish` |
| `pool.ErrVersion` | 发布号过期、目标不存在或预热期间发生回滚，重新读取版本并核对授权 |
| `pool.ErrPublishing` | 已有候选池正在构建，避免并发重复构建 |
| `pool.ErrDraining` | 上一池或回滚撤下的池仍有在途请求，待请求结束后重试发布 |

当前池、上一池与候选池可能同时占用内存。阻塞的旧请求可能阻止下一次发布。限制槽位数、请求时长和宿主资源，留出多池同时存在的容量。请求不会因换版自动重试。换版状态仅在进程内，集群协调、持久化版本下限、回滚授权、密钥和外部资源生命周期由宿主负责。[加密模块换版演练](RELOAD.md)使用独立的示例流程。
