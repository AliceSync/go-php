# GPHO v1 指令速查

下面使用 [workloads.php](../testdata/workloads.php) 中的整数求和函数。按[离线发布](OPCODE.md)的步骤运行 `gophp disasm` 即可查看原始指令和候选优化。清单会暴露名称和控制流，只应在授权环境中保存。

```text
 function "sum10000" slots=3 args=0 generator=false
    pc   line  opcode             A      B      C  detail
     0      6  CONST             1      0      0  int
     1      6  MOVE              0      1      0
     2      7  CONST             1      0      0  int
     3      7  MOVE              2      1      0
     4      7  LOAD              1      1      0
     5      7  BRANCH_LT         9      2     -1  immediate int  [range.reduce]
     6      8  ADD_SLOT          0      2      0
     7      7  INC_SLOT          2      1      0
     8      7  JUMP              5      0      0
     9     10  LOAD              1      0      0
    10     10  RETURN            1      0      0
```

寄存器 0 保存总数，2 保存循环变量，1 保存临时值。PC 5 读取变量 2 与附带整数比较，比较为假时跳至 PC 9。PC 6、7 更新结果和循环变量，PC 8 回到条件。`[range.reduce]` 表示可在满足类型、溢出、别名和预算条件时合并执行。该标记不会改变 GPHO 文件内的指令。用 `stats, err := vm.LastStats()` 取得的 `stats.Steps` 对应逻辑工作量，部分操作会额外计费，例如 BRANCH_LT 含另外三步比较成本。

## 读表方法

编号从 0 开始。每个函数的 PC 和寄存器槽号独立从 0 计数。表中形状的三个字符依次对应 A、B、C。未特别说明时，运算结果写入 A。

| 符号 | 解释 |
| --- | --- |
| `t`、`v`、`r` | 临时寄存器、变量槽、两者之一 |
| `?`、`V` | 临时寄存器或 -1、变量槽或 -1 |
| `j` | 当前函数内的跳转目标，可以指向函数结尾 |
| `b`、`d`、`n` | 值为 0 或 1 的标志、增减量 +1 或 -1、受限的容量 |
| `0` | 保留字段，必须为零 |

除了三个整数操作数，每条指令还带源行号，部分指令含类型、名称、访问路径、参数、声明、异常区间等元数据。反汇编不会把它们全部展开。这里只说明如何阅读，加载器也检查元数据、引用、跳转区间和长度。

| 编号 | 指令 | ABC | 行为 |
| --- | --- | --- | --- |
| 0 | `CONST` | `t00` | 把元数据中的标量写入 A |
| 1 | `READ_PLACE` | `tb0` | 沿访问路径读取变量或成员到 A，B 指示安静读取 |
| 2 | `ISSET` | `tt0` | 检查 B 是否非 null |
| 3 | `NAME` | `t00` | 按主名称和回退名称解析常量 |
| 4 | `REQUIRE` | `ttb` | 用 B 请求已批准模块，C 选择 once 模式，结果写入 A |
| 5 | `YIELD` | `t??` | 产出键 B、值 C，恢复时由 A 接收发送的值 |
| 6 | `YIELD_FROM` | `tt0` | 委托 B。直接委托生成器，结束时把子生成器返回值写入 A。数组和其他 `Traversable` 写入 `null` |
| 7 | `LOAD` | `tr0` | 读 B 到 A 并保留数组快照 |
| 8 | `MOVE` | `rt0` | 把 B 写入 A 所指单元 |
| 9 | `UNARY` | `tt0` | 按指定一元运算符处理 B |
| 10 | `BINARY` | `ttt` | 按指定二元运算符处理 B 和 C |
| 11 | `ADD` | `ttt` | B 加 C |
| 12 | `SUB` | `ttt` | B 减 C |
| 13 | `MUL` | `ttt` | B 乘 C |
| 14 | `LT` | `ttt` | B 小于 C |
| 15 | `LE` | `ttt` | B 小于等于 C |
| 16 | `COUNT` | `tv0` | 取得 B 的数组长度，或调用 `Countable::count()` |
| 17 | `ADD_SLOT` | `vv0` | 将变量 B 累加到变量 A |
| 18 | `INC_SLOT` | `vd0` | 对变量 A 应用 B 的增减量 |
| 19 | `BRANCH_LT` | `jvV` | B 小于 C 时继续，否则跳到 A。C 为 -1 时使用附带整数 |
| 20 | `BRANCH_LE` | `jvV` | B 小于等于 C 时继续，否则跳到 A。C 为 -1 时使用附带整数 |
| 21 | `JUMP` | `j00` | 无条件跳到 A |
| 22 | `FALSE` | `jt0` | B 为假时跳到 A |
| 23 | `TRUE` | `jt0` | B 为真时跳到 A |
| 24 | `NOT_NULL` | `jt0` | B 非 null 时跳到 A |
| 25 | `NULL` | `jt0` | B 为 null 时跳到 A |
| 26 | `DEFINED` | `jv0` | 变量 B 已提供时跳过默认值初始化 |
| 27 | `ARRAY` | `tn0` | 在 A 新建数组，B 表示初始项数估计 |
| 28 | `EMPTY_ARRAY` | `v00` | 将变量 A 设为空数组 |
| 29 | `APPEND` | `vt0` | 将 B 追加到变量 A 的数组 |
| 30 | `SORT` | `tv0` | 对变量 B 执行内置排序，结果布尔值写入 A |
| 31 | `PUSH` | `tt0` | 向构造中的数组 A 追加 B |
| 32 | `PUT` | `ttt` | 设置构造中的数组 A 的键 B 和值 C |
| 33 | `SPREAD` | `tt0` | 将 B 中的数组或 `Traversable` 展开到数组 A |
| 34 | `INDEX` | `ttt` | 取 B 的下标 C |
| 35 | `PROP` | `ttb` | 用元数据的成员名访问对象 B |
| 36 | `PROP_TEST` | `ttb` | 对对象 B 的属性执行 isset 或 empty，C 选择测试 |
| 37 | `STATIC` | `ttb` | 读取类 B 的静态属性 |
| 38 | `CLASS_CONST` | `ttb` | 读取类 B 的常量或枚举 case |
| 39 | `WRITE` | `t00` | 把 A 指向的值写入附带位置 |
| 40 | `UPDATE` | `rt0` | 对 A 所在位置和 B 做复合赋值 |
| 41 | `INC` | `tdb` | 在附带位置应用 B 的增减量，C 选择前置或后置，结果写入 A |
| 42 | `UNSET` | `000` | 删除指定位置 |
| 43 | `ALIAS` | `000` | 将第一个位置绑定为第二个位置的引用 |
| 44 | `ADD_REF` | `t?0` | 向数组 A 以键 B 放入引用，B 为 -1 时追加 |
| 45 | `CALL` | `t00` | 调用函数、方法、构造器或建立一等可调用对象，结果写入 A |
| 46 | `CLOSURE` | `t00` | 创建捕获环境及闭包 |
| 47 | `INSTANCE` | `ttt` | 检查 B 是否为 C 指定的类型 |
| 48 | `ECHO` | `t00` | 向宿主输出 A 的文本 |
| 49 | `RETURN` | `?00` | 返回 A，省略时为 null |
| 50 | `ITER` | `t?0` | 按 B 的类型初始化数组、生成器或对象迭代状态，引用遍历使用附带位置 |
| 51 | `NEXT` | `jt0` | 推进迭代器 B，耗尽时跳到 A |
| 52 | `GLOBAL` | `v00` | 将变量 A 绑定到同名全局变量 |
| 53 | `STATIC_LOCAL` | `jv0` | 将 B 绑定到函数静态单元，已初始化时跳到 A |
| 54 | `DEFINE` | `t00` | 将 A 的值定义为命名常量 |
| 55 | `DECLARE` | `000` | 在执行到此处时登记函数或类 |
| 56 | `CHECK` | `vb0` | 检查或转换形参 A，B 标记可变参数 |
| 57 | `PROMOTE` | `v00` | 将构造参数 A 写入提升的属性 |
| 58 | `THROW` | `t00` | 抛出 A |
| 59 | `UNHANDLED` | `000` | 报告 match 无匹配项 |
| 60 | `TRY` | `000` | 按元数据进入 try、catch、finally 区间 |
| 61 | `JOIN` | `t00` | 拼接附带寄存器列表中的值到 A |
| 62 | `INCLUDE` | `ttb` | 按 B 引入文件，C 选择 once，缺失时 A 为 `false` |
| 63 | `DECLARE_TYPE` | `000` | 在顶层语句位置解析依赖并声明类型，保留此前执行的注册和引入 |
| 64 | `PREPARE_UNPACK` | `t00` | 后面还有实参时，在计算下一项前将 A 中的 `Traversable` 展开为临时数组。数组沿用快照，其他值报错 |

`[row.return]`、`[foreach.record]`、`[array.local-read]`、`[foreach.sprintf-join]` 等是[可选执行计划](OPTIMIZER.md)。`[class.prelinked]` 标注已预链接的类描述。这些标记在编译或校验加载后生成，不占用指令编号，也不写入包。

格式以[编号定义](../program.go)、[写入器](../opcode_write.go)、[读入器](../opcode_read.go)和[操作数校验](../opcode_verify.go)为准。运行逻辑见[解释器](../execute.go)、[生成器](../generator.go)和[执行计划](OPTIMIZER.md)。测试固定了版本 1 的最小程序字节和较大样本摘要。更改既有编号或含义要升级格式版本。
