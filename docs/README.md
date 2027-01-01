# 文档索引

| 目标 | 文档 |
| --- | --- |
| 把 PHP 嵌入 Go | [最小可运行程序](../README.md) · [函数绑定、值转换、对象与生成器](USAGE.md) |
| 由 Go 连续调用 PHP 对象 | [同一次执行中的会话回调](SESSION.md) · [发票示例](../examples/session/) |
| 使用内置函数 | [103 个函数的签名、示例和预期结果](BUILTINS.md) · [Go 调用和订单计价](../examples/builtins/) · [升级与部署检查](UPGRADING.md) |
| 字符串和 JSON | [内置函数、类型、错误与 SIMD](TEXT_JSON.md) · [消息预览示例](../examples/json/) |
| 多文件项目 | [虚拟文件与 SPL](PROJECT.md) · [插件示例](../examples/project/) · [加载和池性能](PROJECT_BENCH.md) |
| 处理异常 | [Go 投递、PHP 捕获、错误链和强制停止](ERRORS.md) · [异步报价](../examples/errors/main.go) · [同步异常、诊断、限额和池隔离](../examples/errors/cases.go) |
| 运行 PHP 示例 | [六组脚本、输入与预期结果](SHOWCASE.md) · [函数调用实测](BUILTIN_BENCH.md#calls) |
| 运行 Web 服务 | [订单试算与 HTTP 接口](WEB.md) · [池的使用约定](WEB.md#pool) · [Web 实测](EMBEDDING_BENCH.md#runtime) · [Web 初版](WEB_BENCH.md) |
| 评估现有脚本 | [不兼容点与迁移写法](COMPATIBILITY.md#gaps) · [语言与对象](COMPATIBILITY.md#language) · [内置函数](COMPATIBILITY.md#builtins) |
| 保留数组顺序 | [键转换、追加与引用](ARRAYS.md) · [Go 传值示例](ARRAYS.md#host) · [排序函数表](COMPATIBILITY.md#sort) · [顺序测试](TESTING.md#array-checks) |
| 限制请求、定向投递错误 | [请求预算与句柄](REQUEST.md) · [项目示例](../examples/runtime/main.go) |
| 诊断和调试 | [可过滤的 Warning 和 Notice](DIAGNOSTICS.md) · [性能分析、断点与单步](INSPECT.md) |
| 项目上线 | [依赖分析、预热、发布与回滚](DEPLOY.md) · [持续差分测试](DIFFERENTIAL.md) |
| 控制执行 | [运行限制与错误处理](OPERATIONS.md) · [安全边界](../SECURITY.md) |
| 打包与部署 | [预编译与加密](OPCODE.md) · [自定义加密和密钥轮换](CUSTOM_SEAL.md) · [模块换版](RELOAD.md) · [大包加载](LARGE.md) |
| 阅读实现 | [架构设计](ARCHITECTURE.md) · [65 条指令](INSTRUCTIONS.md) · [优化与回退](OPTIMIZER.md) |
| 对比性能 | [内置函数和池的性能](BUILTIN_BENCH.md) · [宿主调用、类、会话、JSON 与 SIMD](EMBEDDING_BENCH.md) · [自适应缓存与运行时开销](CONTROL_BENCH.md) · [上一轮方法、规则、HTTP 与并发](RUNTIME_BENCH.md) · [`0039fb0` 的 50 项原生对照](SHOWCASE_BENCH.md) · [首版多核、GC 及尾延迟](PERFORMANCE.md) · [首版 50 项脚本](TIMINGS.md) · [复测命令](BENCHMARKING.md) |
| 检查性能回退 | [数组引用、内置函数和逐轮配对测试](PERFORMANCE_CHECKS.md) · [开发版对比工具](../scripts/perf.py) |
| 选择接入方式 | [7 种订单请求策略](SERVICE.md) · [只读数据复用](PREPARED.md) · [Go PGO 复测方法](PGO.md) |
| 发布 Go 模块 | [版本号与发布命令速查](VERSIONING.md) · [发布检查与安装验证](RELEASING.md) |
| 核对测试与提交代码 | [离线测试与外部用例](TESTING.md) · [贡献指南](../CONTRIBUTING.md) · [MIT 许可](../LICENSE) |
