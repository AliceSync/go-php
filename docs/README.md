# 文档索引

| 目标 | 文档 |
| --- | --- |
| 把 PHP 嵌入 Go | [最小可运行程序](../README.md) · [函数绑定、值转换、对象与生成器](USAGE.md) |
| 运行 PHP 示例 | [六组脚本、输入与预期结果](SHOWCASE.md) · [执行与调用开销](SHOWCASE_BENCH.md) |
| 运行 Web 服务 | [订单试算与 HTTP 接口](WEB.md) · [池的使用约定](WEB.md#pool) · [本轮实测](SHOWCASE_BENCH.md) · [Web 初版](WEB_BENCH.md) |
| 评估现有脚本 | [不兼容点与迁移写法](COMPATIBILITY.md#gaps) · [语言与对象](COMPATIBILITY.md#language) · [内建函数](COMPATIBILITY.md#builtins) |
| 保留数组顺序 | [键转换、追加与引用](ARRAYS.md) · [Go 传值示例](ARRAYS.md#host) · [排序函数表](COMPATIBILITY.md#sort) · [顺序测试](TESTING.md#array-checks) |
| 控制执行 | [运行限制与错误处理](OPERATIONS.md) · [安全边界](../SECURITY.md) |
| 打包与部署 | [预编译与加密](OPCODE.md) · [模块换版](RELOAD.md) · [大包加载](LARGE.md) |
| 阅读实现 | [架构设计](ARCHITECTURE.md) · [62 条指令](INSTRUCTIONS.md) · [优化与回退](OPTIMIZER.md) |
| 对比性能 | [本轮 50 项、六组规则与并发](SHOWCASE_BENCH.md) · [首版多核、GC 及尾延迟](PERFORMANCE.md) · [首版 50 项脚本](TIMINGS.md) · [复测命令](BENCHMARKING.md) |
| 选择接入方式 | [7 种订单请求策略](SERVICE.md) · [只读数据复用](PREPARED.md) · [Go PGO 复测方法](PGO.md) |
| 核对测试与提交代码 | [离线测试与外部用例](TESTING.md) · [贡献指南](../CONTRIBUTING.md) · [MIT 许可](../LICENSE) |
