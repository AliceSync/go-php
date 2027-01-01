# 运行限制与故障处理

[Go 接入](USAGE.md) · [架构与状态归属](ARCHITECTURE.md) · [部署安全](../SECURITY.md)

<a id="limits"></a>

## 配置限制

```go
func newSession(w io.Writer) (*php.VM, error) {
	return php.NewChecked(
		php.WithOutput(w),
		php.WithLimits(php.Limits{
			Timeout:   75 * time.Millisecond,
			MaxSteps:  500_000,
			MaxDepth:  64,
			MaxMemory: 8 << 20,
			MaxOutput: 64 << 10,
			MaxArray:  20_000,
		}),
	)
}
```

示例依赖 `io`、`time` 和 `php "github.com/AliceSync/go-php"`。只配置超时可用 `php.WithTimeout(d)`。`WithLimits` 用正值覆盖已有配置，零值沿用原值。初始值见 [`php.DefaultLimits()`](../vm.go)。

- `Limits.Validate()` 拒绝任何负数，返回 `php.ErrInvalidLimits`。`WithTimeout`、`WithLimits`、`WithRunLimits` 和池的 `Config.Limits` 均遵循此规则。
- `php.NewChecked` 在配置失败时返回 `nil, err`。传入 `nil` 选项返回 `php.ErrInvalidOption`，选项 panic 可用 `php.ErrHostPanic` 识别。`php.New` 保留配置错误，后续执行、查询 `vm.Limits()`、调用 `Reset()` 或 `ResetForReuse()` 时返回该错误。对零值 VM 或 `nil` 接收者执行这些操作返回 `php.ErrUninitialized`。
- 空闲时用 `limits, err := vm.Limits()` 读取实际配置，执行中返回 `php.ErrBusy`。按调用收紧限制用 [`php.WithRunLimits`](REQUEST.md)。

| 字段 | 默认值 | 范围 |
| --- | ---: | --- |
| `Timeout` | 0 | 仅遵从调用者的 `context`。设置超时后取两者中较早的截止时间 |
| `MaxSteps` | 10,000,000 | 逻辑指令与部分批量操作的工作量，包含调用、排序比较和长字符串处理等 |
| `MaxDepth` | 256 | PHP 调用、Go 回调、模块和生成器共用，最大 1,024 |
| `MaxMemory` | 64 MiB | 解释器对部分数组、帧、对象、字符串等的累计分配估算。无法限制进程实际堆峰值 |
| `MaxOutput` | 1 MiB | `echo`、`print` 和模板的累计字节，丢弃时也计费 |
| `MaxArray` | 250,000 | 单个数组的项数、单个 JSON 解码对象的属性数、部分预分配检查及 `MapInts` 的批量长度 |

展开数组实参按元素数扣步数和分配额度。复制含有显式引用的数组时，若只检查当前变量不足以确定引用是否仍共享，VM 会[检查可达的引用](ARCHITECTURE.md)。直接绑定计数足以判定时可跳过扫描。为保留回调的写回能力，分离带有已解绑引用的表、写入或排序有存储历史的空表时，也可能需要检查当前持有者。完整扫描每次访问一个值计 1 步和 48 个逻辑字节。按值闭包可省去引用实参的临时帧。跨版本的计费会随实际执行路径变化，升级前用 `LastStats` 复核预算。

`MaxArray` 也限制预分配。数组字面量按语法中的项数检查，`$a + $b` 按两侧项数之和检查，即使有重复键也可能超限。`vm.Set` 使用 VM 的数组与分配上限，在创建每层数组前检查。宿主仍需限制[转换前的输入总量](USAGE.md#values)，并检查返回错误。用 `WithRunLimits` 收紧数组上限时，还会[检查会话中保留的数组](REQUEST.md#收紧单次上限)。

默认每次顶层执行单独计量。`Run` 后另调 `Call` 会获得新的单次预算。嵌套回调、自动加载、`require`、`include` 和同一次执行中的生成器恢复共用预算。`MapInts` 整批共用一次预算。[`RunSession`](SESSION.md) 的入口和 Go 回调共用一次预算。[JSON 处理](TEXT_JSON.md)计入步骤和分配，容器嵌套另有限制。连续调用 `Next` 等入口时，可用 [`php.NewRequest`](REQUEST.md) 限制整条流的步数、计费内存、输出字节、运行时间和执行次数，另行限制业务条目数。

解释器在入口固定截止时间，通过绝对时间和上下文检查取消。仅在编译或 Go 回调调用 `Call.Context()` 等需要时创建带时限的上下文，嵌套调用不延长原始期限。`Eval` 的截止时间包含编译。单独编译可用 `CompileContext` 或 `CompileFileContext`。单个源文件上限 1 MiB，词法单元最多 120,000 个，解析嵌套上限 256 层。宿主另需限定文件数、输入总量、并行编译数和回调分配。指令包限制见[格式说明](OPCODE.md#format)。

<a id="host"></a>

## 回调内计量

在 `Bind`、`Register` 和 [`RunSession`](SESSION.md) 回调里通过当前的 `*php.Call` 操作。回调结束后以下方法均返回 `php.ErrCallExpired`。

| 调用 | 含义 |
| --- | --- |
| `limits, err := c.Limits()` | 本次执行的有效上限。`Timeout` 是执行开始时距最早截止时间的时长，同一次执行中保持不变。无截止时间时为零。剩余时间按 `c.Context().Deadline()` 计算 |
| `stats, err := c.Stats()` | 从本次执行开始到当前回调的用量，包括 `Charge` 记录的用量 |
| `v, err := c.FromGo(x)` | [按本次剩余预算转换数据](USAGE.md#values) |
| `err := c.Charge(steps, bytes)` | 两个参数均为 `int64`。先扣步数，再扣分配字节。负数返回 `php.ErrInvalidLimits` |
| `err := c.Charge(0, 0)` | 检查取消、超时和待投递错误，无需申报额外用量 |

宿主应在执行耗时工作或分配内存前调用 `Charge`，出错立即返回。超限后即使回调忽略错误，PHP 也无法继续执行。VM 无法自动计算任意 Go 代码的开销或中断阻塞的 I/O。[计费测试](../conversion_test.go)

<a id="errors"></a>

## 统计与错误

执行结束后调用 `stats, err := vm.LastStats()`。运行失败也有统计。`Steps`、`PeakDepth`、`MemoryCharged`、`OutputBytes` 和 `ModulesLoaded` 分别记录逻辑步数、峰值深度、累计分配计费、输出字节和模块执行数。`Reset` 或 `ResetForReuse` 后清零。[池](WEB.md#pool)在重置前读取计量，保存在 `Report.Stats`。`MemoryCharged` 与 Go 的 `B/op` 和进程 RSS 口径不同。

执行返回错误表示失败。`vm.LastError()` 或 `pool.Report.LastError` 也可能记录 PHP 已处理的异常。需要逐次观察捕获与最终失败时，配置 [`WithErrorObserver` 或 `pool.Config.OnError`](ERRORS.md)。

用 `errors.Is` 检查错误链，`php.ErrorKind("TypeError")` 匹配链中同名类型。完整示例见[异常和宿主错误](ERRORS.md)。`var pe *php.Error` 配合 `errors.As(err, &pe)` 可取 `Kind`、`File`、`Line`、`Column`、`Code`、`Previous` 和 `Trace`。运行时通常只有行号，配置或参数错误也可能直接返回普通 Go 错误。

步数、分配、输出、深度、数组或执行次数超限时，可用 `errors.Is(err, php.ErrLimit)` 判断。也可分别匹配 `php.LimitSteps`、`php.LimitMemory`、`php.LimitOutput`、`php.LimitDepth`、`php.LimitArray` 和 `php.LimitExecutions`。声明 `var d *php.LimitError` 后，`errors.As(err, &d)` 成功时可读出以下信息。[限额测试](../limits_test.go)

- `Kind` 标明类别，`Limit` 是上限，`Used` 是拒绝前的用量，`Requested` 是本次申请量。数组预分配时 `Used` 为零，`Requested` 为目标项数。步数不足时剩余步数也会耗尽。
- `Request` 为真表示按请求累计量报告，包含单次上限与请求剩余额度相等的情形。编译等固定限制可能只匹配 `php.ErrLimit`。超时用 `context.DeadlineExceeded` 判断。

| 判断依据 | 处理 |
| --- | --- |
| `php.ErrNilSession`、`php.ErrCallExpired` | 必须提供会话回调，仅在回调有效期间同步使用 `*php.Call` |
| `php.ErrRequestBusy` | 同一个请求预算已有执行正在运行，顺序调用或按并发任务另分预算 |
| `php.ErrExecutionUsed` | 同一执行句柄已经被使用，下一次执行派生新句柄 |
| `php.ErrDebugStop` | 调试器请求停止，同时匹配 `php.ErrAborted` |
| `php.ErrBusy` | 同一 VM 正在执行。排队或另建 VM。回调内用 `*php.Call`。`vm.Get` 忙时返回 `false` |
| `php.ErrNotRunning`、`php.ErrErrorPending`、`php.ErrNilError` | 错误未投递。核对当前执行、是否有待处理的错误及传入值。不要跨请求重试 |
| `php.ErrLimit` | 结合统计和错误位置检查步数、深度、数组、分配、输出或输入大小 |
| `context.Canceled`、`context.DeadlineExceeded` | 停止下游工作。宿主回调和输出对象须配合取消，VM 不能中断任意 Go 代码 |
| `ParseError`、`TypeError` 或脚本抛出的异常 | 检查文件、行号、声明及传入类型。业务判断不要依赖错误文本 |
| `HostError`、`OutputError` | 普通回调、动态文件和输出错误可被脚本捕获。用 `pe.Catchable()` 判断，日志中保护原始原因 |
| `php.ErrAborted` | 强制停止，PHP 处理器无法拦截。宿主 panic 另匹配 `php.ErrHostPanic`，异常错误链另匹配 `php.ErrInvalidHostError` |
| `php.ErrKeySize`、`php.ErrOpcodeCipher`、`php.ErrAuthentication` | 拒绝加载，核对密钥、用途和 AAD。禁止失败后自动读取明文 |
| `php.ErrOpcodeVersion`、`php.ErrOpcode` | 先判断版本错误，它也匹配 `ErrOpcode`。从受信源码重新构建 |
| `InternalError` | 停用该实例，保留脱敏后的最小复现和配置，按[报告流程](../SECURITY.md)反馈 |

失败不会自动回滚 PHP 状态、已输出的内容或外部操作。可重试的业务由 Go 端管理幂等性与事务。取消或超限后不保证执行 PHP 的 `finally`，宿主资源用 Go 的 `defer` 释放。

<a id="fs-limits"></a>

### 动态文件计费

`WithFS` 每次查找未缓存的规范路径先扣 1 步和 `256 + len(name)` 个逻辑字节，路径长度按字节计。正文每字节再计 1 步和 8 个逻辑字节。相对路径回退可能触发第二次查找。成功编译后本会话复用缓存。[加载规则](PROJECT.md#文件与执行边界)

| 拒绝原因 | Go 端判断及统计 |
| --- | --- |
| `Stat` 报告的大小超过可用执行额度 | 正文未读。按报告大小计算 `Requested`，内存申请量乘 8，溢出时取 `math.MaxInt64` |
| 文件大小未知或偏小，读取时超限 | 最多读取剩余额度加 1 字节以确认超限。按实际读取量先计步数，再计分配。读取或关闭同时报错时，Go 可沿错误链检查底层原因 |
| 先触及固定上限 | 单文件 1 MiB、每会话累计 8 MiB 源码或 1,024 个成功缓存文件。用 `php.ErrLimit` 判断，固定上限没有对应的 `LimitKind` |

步数和内存都按剩余额度折算为可读字节数，并与单文件和会话剩余源码量取最小值。并列时依次判断步数、内存、固定源码上限。因步数不足拒绝时耗尽剩余步数，匹配 `php.LimitSteps`。因内存不足拒绝时不扣未获准的分配，匹配 `php.LimitMemory`。二者都能通过 `errors.As` 取得 `*php.LimitError`，适用于 VM、单次调用和累计请求。PHP 的 `catch` 无法拦截这些超限错误。[回归测试](../module_fs_test.go)

## 并发与换版

1. 启动时编译或打开只读程序。在独立 VM 加载入口并校验业务样例，捕获重名、类依赖、模块路径和绑定错误。
2. 每个独立请求独占一个 VM。[池](WEB.md#pool)用 `Size` 限制并行度，用 `MaxWaiting` 限制等待者数量。给每次 `Run` 传入带截止时间的上下文，处理 `pool.ErrFull`。用[完整请求](SERVICE.md)测吞吐，分别查看[排队、执行与总延迟](EMBEDDING_BENCH.md#latency)。维持槽位数不变时，增加等待者可能显著推高总延迟的 P99。
3. 升级时用新模块集创建新 VM。每个请求固定使用一个版本，旧请求结束后释放旧模块。新包验证失败时保留当前版本。[在线换版示例](RELOAD.md)
4. 记录版本、错误类别、耗时和资源统计。对脚本正文、输出、路径及错误内容做脱敏。
