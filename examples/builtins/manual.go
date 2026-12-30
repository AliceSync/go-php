package main

import (
	"fmt"
	"strings"

	php "github.com/AliceSync/go-php"
)

const intro = "在仓库根目录运行。默认逐项验证示例，再运行 [Go 绑定](../examples/builtins/main.go) 和 [订单脚本](../examples/builtins/orders.php)。\n" +
	"\n" +
	"```bash\n" +
	"go run ./examples/builtins\n" +
	"go run ./examples/builtins -list\n" +
	"go run ./examples/builtins array_column\n" +
	"go run ./examples/errors -all\n" +
	"```\n" +
	"\n" +
	"Go 通过 `php.BuiltinNames()` 取得按名称排序的独立切片。它只列出内置全局函数，排除宿主绑定、PHP 声明、方法和 `isset`、`empty`、`require` 等语言结构。升级前检查同名 Go 绑定，见 [迁移说明](UPGRADING.md)。\n" +
	"\n" +
	"每行在新 VM 中执行，用 `===` 校验末尾表达式，数组会同时比较类型、键和值的顺序。`&` 标记可写参数，方括号表示可以省略的参数，`...` 表示可变参数。支持固定形参的命名传参，不能使用未知参数名填充可变参数。实参个数、类型、取值或引用错误可在 PHP 中捕获，见 [错误处理](ERRORS.md)。资源限制由 Go 处理。\n" +
	"\n" +
	"本表以 64 位 PHP 8.5 为对照，列出本项目实现的范围。差异见 [兼容性](COMPATIBILITY.md#builtins)。由 [示例清单](../examples/builtins/catalog.go) 生成，修改后运行 `go run ./examples/builtins -markdown > docs/BUILTINS.md`。\n"

func cell(s string) string {
	return "`" + strings.ReplaceAll(s, "|", "\\|") + "`"
}

func manual() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 内置函数手册（%d 个）\n\n%s", len(php.BuiltinNames()), intro)
	for _, g := range catalog {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n\n", g.title, g.note)
		b.WriteString("| 签名 | PHP 示例 | 预期结果 |\n| --- | --- | --- |\n")
		for _, e := range g.rows {
			src := strings.TrimSpace(e.setup + " " + e.expr)
			fmt.Fprintf(&b, "| %s | %s | %s |\n", cell(e.signature), cell(src), cell(e.want))
		}
	}
	return b.String()
}
