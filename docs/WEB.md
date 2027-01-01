# Go Web 服务与 PHP 虚拟机池

Go 接收订单、检查输入、管理商品价格和并发。PHP 计算会员优惠、满减、运费与应付金额。双方在同一个进程中按值交换数据。示例只做试算，不创建订单，也不发起支付。

[PHP 示例集](SHOWCASE.md)与订单页共用 HTTP 服务。两个池的 VM、脚本、宿主函数、执行限额和计数分别管理。它们共享进程内存、CPU 和连接资源。

## 启动

在仓库根目录运行，使用本地 Go 工具链。无需 PHP、Node.js、数据库或前端构建步骤。

```sh
go run ./examples/web -port 8080 -pool 4 -queue 16
```

打开 `http://127.0.0.1:8080/`。初始订单自动试算，结果为 **¥735.65**。增加一件机械键盘，选金卡和加急配送，点击“运行试算”，结果为 **¥1,003.40**。点击“并发试算”可发出 12 个真实请求，核对成功响应的五项金额。浏览器可能分批发送，使用过的槽位数不能代表同一时刻的并行度。

- `-port` 取 0 到 65535，0 自动选端口。仅监听 IPv4 回环地址。按 Ctrl+C 停止接收请求，最多等 6 秒再强制关闭连接。[启动与停机](../examples/web/main.go) · [Go Server.Shutdown](https://pkg.go.dev/net/http#Server.Shutdown)
- `-pool` 和 `-queue` 分别设置**每个池**的槽位数（1 到 64）和等待上限（0 到 1024）。默认两个池总计 8 个槽位、32 个等待位置，不能相互借用。等待上限为 0 表示池忙即拒绝。订单页显示最近完成试算所用的槽位，最多展示 8 个槽位。最近 30 次请求只保留在当前页面。
- 打开 `http://127.0.0.1:8080/examples#stream/skip` 查看示例集。选择规则和输入，切换标签查看真实脚本与依赖。
- 商品、[示例集](../examples/showcase/rules/)、[计价脚本](../examples/web/pricing.php)和[界面](../examples/web/ui/)都随程序编译。修改后重新启动。页面可以查看和复制实际运行的规则。

## 一次订单试算

1. [启动探针](../examples/web/pricing.go)只编译一次 `pricing.php`。独立 VM 运行默认订单核对已知结果。探针失败则不开始监听，成功后创建正式池，统计从零开始。
2. [HTTP 入口](../examples/web/http.go)限制请求体并检查来源。[解码器](../examples/web/input.go)拒绝重复字段、额外字段和非法数量。Go 按商品目录的固定顺序构造 PHP 关联数组，记录用于核对的小计。
3. 池独占一个 VM，把订单写入 `$input`。PHP 按序遍历 `items`，用 `go_unit_price($sku)` 回调 Go 取价。每笔请求都执行入口，脚本不能从客户端指定。
4. Go 检查返回的五个整数、范围、小计、优惠上限和合计等式。只复制通过检查的数据。此检查不能证明优惠策略正确，规则变更还需[业务测试](../examples/web/pricing_test.go)。
5. 清除 PHP 会话并归还槽位，然后向客户端返回 JSON。未捕获异常、超限或结果校验失败时丢弃 VM。下次借用该槽位时按同一配置重建。

<a id="api"></a>

## HTTP 接口

### PHP 示例

```sh
curl --noproxy '*' -sS -X POST http://127.0.0.1:8080/api/examples/stock/rollback
```

`POST /api/examples/<组名>/<输入名>` 只接受[固定的 18 个 ID](SHOWCASE.md)。不接受请求体、分块传输、`Content-Encoding`、查询参数或转义路径。成功响应包含 `id`、PHP 返回的 `result` 和本次执行的 `vm`。缺货、未知状态和循环依赖等业务结果仍返回 HTTP 200。接口不接收脚本、模块路径或自定义输入。

### 订单试算

```sh
curl --noproxy '*' -sS http://127.0.0.1:8080/api/quote \
  -H 'Content-Type: application/json' \
  --data '{"tier":"silver","delivery":"standard","items":{"K75":1,"M20":1,"H80":1}}'
```

| 输入 | 允许值 |
| --- | --- |
| `tier` | `regular`、`silver`、`gold`，分别减免 0%、5%、10% |
| `delivery` | `standard` 满 299 元免运费，否则 12 元。`express` 固定 20 元 |
| `items` | 非空对象。`K75`、`M20`、`H80` 单价为 399、129、299 元。每个商品最多出现一次，数量必须是 1 到 20 的 JSON 整数。数量为 0 时省略该商品 |

三项必填，键名区分大小写。价格、代码和规则路径均不接受。会员优惠按整单商品原价计算，四舍五入到分。满减也看原价，满 500 元减 50 元，满 1,000 元减 120 元，只取最高档。运费最后加上。

`POST /api/quote` 成功返回 `quote`、`vm`、`pool` 三个对象。上例的 `quote` 如下，单位为分，优惠以正数表示。

```json
{"subtotal":82700,"member":4135,"promotion":5000,"shipping":0,"total":73565}
```

### 执行指标与响应状态

- `vm.slot` 在每个池内从 1 开始。`wait_ns` 只测获取槽位，`execution_ns` 只测 `VM.Run`，包含进入 PHP 和回调 Go 的时间。二者之和不包含读请求、转换、重建、结果校验、重置与响应编码。
- `vm.steps`、`peak_depth`、`memory_charged` 来自 `LastStats`。计费字节与实际堆分配不同。[执行计量](OPERATIONS.md#limits)
- `GET /api/pool` 仅返回订单池的进程内统计，与 `pool` 同结构。`GET /healthz` 返回 `ok`，仅表示 HTTP 服务存活，不执行 PHP。两者均支持 `HEAD`。

| 状态 | 含义 |
| --- | --- |
| 400、413、415 | 请求体或订单无效、超过 4,096 字节、媒体类型或编码不符 |
| 403、404、405 | 不满足本机来源检查、路径不开放、方法不符 |
| 408、504 | 上下文取消、排队或执行超过截止时间。断开的客户端可能收不到响应 |
| 503 | 槽位和等待位置都已用完，返回 `pool_full` 及 `Retry-After: 1` |
| 500 | 脚本错误、执行预算超限或结果不符合约定。仅返回 `pricing_failed` 或 `example_failed` |

<a id="pool"></a>

## 在自己的服务中使用池

导入 [`github.com/AliceSync/go-php/pool`](../pool/pool.go)。[完整可运行用例](../pool/example_test.go)可用 `go test -run '^ExamplePool_Run$' ./pool` 验证。

| 接口 | 约定 |
| --- | --- |
| `pool.New(cfg)` | 指定 `Program` 或 `Entry`，配置 `Limits`、`Size` 和 `MaxWaiting`。库允许 1 到 65,536 个槽位，等待上限非负，启动时逐个创建 VM。零值预算沿用 [VM 默认值](OPERATIONS.md#limits)，预算字段为负时返回 `php.ErrInvalidLimits` |
| `cfg.Project`、`cfg.Modules` | 最多选一个。可另配 `cfg.FS`、`cfg.PSR4`。`Entry` 通过 `RunFile` 执行，[完整示例](PROJECT.md) |
| `cfg.Diagnostics` | 非空时启用[诊断](DIAGNOSTICS.md)，重置前复制本次计数到 `Report.Diagnostics` |
| `cfg.Profiler`、`cfg.Debugger` | [性能分析和断点](INSPECT.md)。分析器可跨槽位汇总，调试器按 VM 维护单步状态。观察器和调试回调必须支持并发 |
| `cfg.Bind` | 每个新 VM 调用一次，重建时可能并发。只注册 Go 函数，不保留 VM。初始 PHP 声明和全局变量在绑定后清除。请求身份通过调用上下文传递 |
| `cfg.OnError` | 同步获取[捕获及失败事件](ERRORS.md)，不同槽位可能同时调用。不要重入池，panic 会中止请求并丢弃 VM |
| `p.Run(ctx, input, read)` | 输入为 `php.Value`，建议只用标量与无引用的数组。持有槽位时同步调用 `read`。提取所需 Go 数据后返回，传 `nil` 可忽略结果。不要在回调里再次借同一个池，也不要把对象、闭包、引用或生成器带出会话 |
| `pool.Report` | 返回槽位、等待与执行耗时及 VM 计量。`LastError` 是最后捕获的异常或最终 VM 错误，即便请求成功也可能有值。未获准执行时槽位为 0。用 `errors.Is(err, pool.ErrFull)` 判断过载。只有返回的错误为 `nil` 才使用读出的数据 |
| `p.Stats()` | `Idle` 是可借槽位数，含等待重建的空槽。`Waiting` 是当前等待数。`Completed`、`Failed` 统计取得槽位后的成功和失败。`Rejected`、`Canceled` 统计满载拒绝和准入前取消。`Rebuilt` 统计成功重建数。并发读取时各字段可能采自略有差异的时刻 |

需要继续操作 PHP 对象或生成器时用 [`p.RunSession(ctx, input, fn)`](SESSION.md)。会话回调计入执行时间与预算。成功后只使用已提取的纯数据。

可向 `p.Run` 和 `p.RunSession` 传入[单次限制、请求预算或一次性句柄上下文](REQUEST.md)。需要预热和发布时使用 [`pool.Deployments`](DEPLOY.md)。诊断、分析、调试都会关闭可选优化。共享分析器会把预热样本计入汇总。

池可并发使用，不可复制。没有后台工作协程，无需 `Close`。由宿主停止接收新请求并等待现有请求退出。已发生的外部副作用不会回滚。

`Bind`、`read` 和会话回调发生 panic 时，池返回同时匹配 `php.ErrHostPanic` 和 `php.ErrAborted` 的错误。`read` 在执行结束后运行，其错误须检查 `p.Run` 的返回值。创建时绑定失败会使 `pool.New` 失败。请求开始处理后失败，池丢弃 VM 并归还槽位，下次借用时重建。[故障恢复测试](../pool/boundary_test.go)

默认调用 `VM.ResetForReuse`，仅复用已清空的小型存储，下一次按冷会话计费。设置 `DiscardBuffers: true` 改用 `VM.Reset`。两者都会清除 PHP 状态，使旧句柄失效，但都会保留 Go 绑定。绑定函数捕获的对象和外部资源由 Go 管理。[重置实现](../vm.go) · [隔离与故障恢复测试](../pool/pool_test.go)

## 部署边界

- 示例只接受本机主机名，检查浏览器来源，禁用跨域读取。没有登录、租户鉴权、TLS、持久订单或按用户限流，且公开展示规则和统计。请勿直接反向代理到公网。
- HTTP 读头、读请求、写响应、空闲连接的超时分别为 2、3、5、30 秒。请求体通过 [MaxBytesReader](https://pkg.go.dev/net/http#MaxBytesReader) 限制。订单解码后创建 250 ms 的上下文，用于转换、排队和试算。示例接口检查请求后也给排队和调用合计 250 ms。池只限制进入执行阶段的并发和等待量，连接数和前置解析需由接入层另限。
- 两个池的脚本均限 100 ms。订单限 10,000 步、16 层、单数组 32 项、累计计费 256 KiB、输出 128 字节。示例集限 50,000 步、48 层、单数组 512 项、累计计费 1 MiB、输出 256 字节。输出限额是脚本写出的字节数，HTTP 结果另行验证。Go 回调和结果处理需要主动响应取消。运行第三方脚本应使用[进程隔离](../SECURITY.md)。
- 商用时从授权数据源取得身份和会员等级，配合真实流量做容量与故障演练。结算需在可信服务端重新计价，并处理库存、幂等与事务。

[Web 性能数据](EMBEDDING_BENCH.md#runtime) · [订单池初版实测](WEB_BENCH.md) · [测试入口](TESTING.md) · [模块换版](RELOAD.md)
