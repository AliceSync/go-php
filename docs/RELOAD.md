# 加密模块的在线换版演练

当前的池发布接口可用 [`pool.Deployments`](DEPLOY.md) 预热、换版和单步回滚。本文是独立的加密模块演练。这里的测量来自首版 `40ca659`。[Web 示例与虚拟机池实测](WEB_BENCH.md)单独列出。

[示例](../scripts/checks/reload.go)在同一进程中生成临时密钥、构建模块并处理请求。它检查新旧请求并存、拒绝回滚以及失败时继续提供旧版本。

## 在源码目录运行

```sh
export GOTOOLCHAIN=local GOPROXY=off GOWORK=off GOENV=off CGO_ENABLED=0
go run -mod=readonly -buildvcs=false scripts/checks/reload.go
```

默认有 16 个并行请求，预热后切换 512 次。`-workers` 在 1 到 128 之间，`-rounds` 在 1 到 10,000 之间。示例会强制 GC、在回调中设置同步点，并检查每个请求的结果。用独立进程运行，不要把测试流程接入线上请求。

## 换版顺序

1. 构建端把固定的 `entry.php` 与 `rates.php` 编译成模块集。入口重复 `require_once` 加载同一个模块。宿主以业务名、环境和版本构成 AAD，用该版本的独立密钥执行 `Modules.Seal`。
2. 发布端用自己信任的期望版本和对应的密钥调用 `OpenModulesContext`，优先拒绝过期版本。校验失败直接返回。不要让包内字段决定目标租户、版本或读取哪个密钥。
3. 通过认证后，只在候选模块集上新建受限 VM，绑定无副作用的探针函数，运行一条期望答案已知的脚本。这样能发现加密正确但内容发错、缺声明或绑定不兼容的版本。只对受信构建物做这一步，因为入口会执行 PHP。
4. 用 `atomic.Pointer[release]` 发布包含版本号和只读模块集的一份快照。交换时再次检查单调递增，避免较慢的旧发布覆盖较新的版本。请求在开始时读取一次快照，整个调用链只使用这一版。
5. 每个请求新建 VM，设置步数、内存、数组、深度、输出和时间限制。Go 回调遵守传入的 `context.Context`。已有请求保有旧快照的引用，结束后由 Go 回收。VM 及其中的对象、生成器、闭包不跨版本传递。

示例的单调版本号只在进程内有效。生产要从可信配置或持久化发布记录恢复最低允许版本，防止重启回滚。在集群中按实例验证版本和覆盖率。需要回退业务逻辑时用更高发布号重新打包。认证和探针无法替代代码审核或独立的发布签名。

## 如何检测版本混用

每轮先让一批旧请求在受控的 `request_id` 回调里等待。发布端依次尝试错误 AAD、损坏的包、已取消的操作及认证正确但计算结果错误的包，确认活动指针不变。随后发布新版本，拒绝重复版本和较旧版本。最后解除等待，在每个工作 goroutine 内核对旧请求和随后的新请求。每条结果都必须同时匹配请求号和价目表版本，静态变量只能计到一次。

本测试密钥在用后清理临时字节，密文缓冲在换版后清零，活动模块不依赖原缓冲。运行时中仍有明文指令和常量。不能承诺清空 Go 运行时产生的所有副本。不要将密钥、明文包、反汇编结果或客户数据写入日志。

## 压力与竞态测试

```sh
GOMAXPROCS=4 go run -mod=readonly -buildvcs=false scripts/checks/reload.go -rounds 4096 -workers 32
```

如需单独检查竞态，并且已经有本地受信的 C 编译器，可另运行

```sh
CGO_ENABLED=1 GOMAXPROCS=4 go run -race -mod=readonly -buildvcs=false \
    scripts/checks/reload.go -rounds 512 -workers 16
```

[普通执行记录](bench/reload.txt)和[竞态检测记录](bench/reload-race.txt)的 `checked_requests` 仅统计预热后核对的旧版与新版请求。预热、候选探针与失败尝试未计入。堆差值来自强制 GC 后的整个进程，包含调度、栈和运行时开销的变化。适合观察对象是否随换版次数持续增长，不能从这个数字推断每个模块的大小或请求耗时。

生产策略请结合[密钥与格式](OPCODE.md)、[运行边界](OPERATIONS.md)和[性能报告](PERFORMANCE.md)。
