# 预编译与加密发布

频繁执行同一套规则时，在构建阶段编译并加密。服务启动时认证、解密并加载一次，随后共享只读的 `*Program` 或 `*Modules`。加载不会执行顶层 PHP 代码，也不会注册 Go 函数。[分阶段计时](PERFORMANCE.md#load)

| 内容 | 构建 | 加载 | 执行 |
| --- | --- | --- | --- |
| 单程序 | `php.CompileFile(name, src)` → `p.Seal(key, aad)` | `php.OpenProgramContext(ctx, key, box, aad)` | `vm.Run(ctx, p)` |
| 模块集 | `php.CompileModules(files)` → `m.Seal(key, aad)` | `php.OpenModulesContext(ctx, key, box, aad)` | `php.New(php.WithModules(m))` 后调用 `RunFile` |
| 源码原文 | `php.SealSource(key, src, aad)` | `php.OpenSource(key, box, aad)` | 重新编译。`vm.EvalSealed` 每次解密、编译并执行 |
| 自定义加密 | [`php.OpcodeCipher`](CUSTOM_SEAL.md) 的 `SealProgram` 或 `SealModules` | 同一配置的 `OpenProgram` 或 `OpenModules` | 模块集可继续 `m.Prepare(ctx)` 建立[项目索引](PROJECT.md) |
| 可信本地缓存 | `p.MarshalBinary()` 或 `m.MarshalBinary()` | `php.LoadProgramContext` 或 `php.LoadModulesContext` | 同程序或模块集 |

`MarshalBinary` 生成明文。通用序列化工具可能自动调用这个接口。不要把含有密钥、源码、指令或反汇编清单的内容写入公开日志。加密只能保护存储和分发过程，详见[安全边界](../SECURITY.md)。

## 命令行打包

在项目根目录执行，使用新的 `private-build` 目录。演示密钥仅供本机试用。生产密钥与发行包分开管理。

```sh
export GOTOOLCHAIN=local GOPROXY=off GOWORK=off CGO_ENABLED=0
umask 077
mkdir private-build
go build -mod=readonly -buildvcs=false -o ./gophp ./cmd/gophp
./gophp keygen -out private-build/demo.key
./gophp pack -key private-build/demo.key -aad 'prices/v3' \
  -name rules.php -out private-build/rules.gph testdata/workloads.php
./gophp disasm -key private-build/demo.key -aad 'prices/v3' private-build/rules.gph
```

GPHO v1 保留原编号，依次追加 `INCLUDE`（62）、`DECLARE_TYPE`（63）和 `PREPARE_UNPACK`（64）。含交集或 DNF 类型的包还设置特性位。可复用的预链接、参数布局、[内置调用计划](OPTIMIZER.md#builtin-plans)和调用缓存不写入包。新旧运行时可能支持不同的内置函数和对象协议，部署前检查[名称与兼容范围](UPGRADING.md)。

**先升级运行时，再从可信源码重编并重新封装。** 加载成功不能保证运行时支持脚本用到的所有语义。旧包也不会自动获得新的声明时序、闭包名称或生成器展开顺序。

| 新编译的程序 | `83c7515` 运行时的实际行为 |
| --- | --- |
| `f(...$g)`，`$g` 为生成器 | 最后一个实参由调用指令展开。旧版可加载，执行时因只接受数组而抛 `TypeError` |
| `f(...$g, b: 7)` | 必须在计算下一实参前消费生成器。新版发出 `PREPARE_UNPACK`，旧版加载时拒绝未知指令 |
| `function f((A&B)\|C $v){}` | 新包设置交集类型标志，旧版加载时拒绝该包 |

[升级验证](bench/embedding/verification.txt)还双向测试了 7 个只使用共有指令的单文件程序和 1 组模块，涵盖明文与认证加密。样本通过不代表所有脚本可跨版本混用。

多文件用 `-mode modules`，从模块根目录显式列出所有相对路径。工具不会执行脚本、扫描目录或自动跟踪 `require`。下例复用上一节生成的测试密钥。

```sh
(
  cd examples/modules/scripts || exit 1
  ../../../gophp pack -mode modules -key ../../../private-build/demo.key \
    -aad 'catalog/v3' -out ../../../private-build/catalog.gph main.php rules.php
  ../../../gophp disasm -mode modules -key ../../../private-build/demo.key \
    -aad 'catalog/v3' ../../../private-build/catalog.gph
)
```

- 选项放在输入文件前。`-mode source` 保留源码原文，打包时不检查语法，反汇编时先认证和编译。`-plain` 仅支持程序与模块，不能同时传密钥或 AAD。
- 输入须为普通文件。单文件最多 1 MiB，命令行打包的模块源码合计最多 32 MiB，打包后的指令另有大小限制。模块名用 `/` 分隔。
- 输出按 `0600` 独占创建，已有路径报错。Unix 下密钥文件不允许组或其他用户拥有任何权限。Windows 由宿主设置 ACL。使用受信目录，避免打包时路径被替换。[命令行源码](../cmd/gophp/main.go)

<a id="open"></a>

## 在 Go 中加载

以下函数依赖 `context`、`time` 和 `php "github.com/AliceSync/go-php"`。`key` 为演示中的 32 字节密钥，`box` 为 `rules.gph` 内容。入口声明 `sum10000`，调用结果为 `49995000`。

```go
func run(ctx context.Context, key, box []byte) (php.Value, error) {
	p, err := php.OpenProgramContext(ctx, key, box, []byte("prices/v3"))
	if err != nil {
		return php.Null(), err
	}
	vm := php.New(php.WithTimeout(75 * time.Millisecond))
	if _, err = vm.Run(ctx, p); err != nil {
		return php.Null(), err
	}
	return vm.Call(ctx, "sum10000")
}
```

服务中可把 `OpenProgramContext` 移到启动阶段。读取外部数据时先限制长度，再分配缓冲。`OpenProgramContext` 和 `OpenModulesContext` 在解密前和加载中检查取消，单次标准库认证解密操作不能中途抢占。[完整加密模块示例](../examples/opcode/main.go) · [在线换版](RELOAD.md)

## 密钥与认证

- `php.GenerateKey()` 生成 32 个随机字节，不能直接传口令。AES-256-GCM 每包使用新生成的 96 位随机 nonce 和 128 位认证标签。按同一密钥跨实例、跨用途累计的封装次数，在达到 2³² 次前轮换。[标准库说明](https://pkg.go.dev/crypto/cipher#NewGCMWithRandomNonce)
- 附加认证数据（AAD）由调用方提供，最长 64 KiB，不写入包。双方使用相同的字节序列。将应用、租户、用途和版本按无歧义格式编码，运行端从可信配置取得预期值。旧包仍可能重放，宿主需要维护允许的版本。
- 密钥、包类型、认证标签或 AAD 不符时拒绝执行。密钥长度错误为 `ErrKeySize`，认证失败为 `ErrAuthentication`。不得在失败后自动尝试明文加载。[错误处理](OPERATIONS.md#errors)
- 持有密钥的人可以制作有效包。需要分离构建和解密权限时，另用发布签名。宿主能看到明文，Go 字符串及运行时副本无法保证完全擦除。

<a id="format"></a>

## 文件格式

GPHO 和 GPHS 均为 go-php 自有格式，使用 12 字节大端包头，不能与 Zend OPcache 交换。包不保存 VM 指针、Go 函数、静态变量、枚举实例、迭代位置或优化缓存。

| 字节偏移 | 明文 GPHO | 加密 GPHS |
| --- | --- | --- |
| 0–3 | `GPHO` | `GPHS` |
| 4–5 | 指令版本 1 | 封装版本 1 |
| 6 | 1 为程序，2 为模块集 | 同左，3 为源码 |
| 7 | 特性位。`0x01` 表示使用交集类型，其余位须为零 | 算法 1 为 AES-256-GCM |
| 8–11 | 不含头和校验和的负载长度 | 加密前的字节数 |
| 12 起 | 负载和 32 字节 SHA-256，摘要覆盖头和负载 | 12 字节随机 nonce、密文、16 字节认证标签。包头与外部 AAD 参与认证 |

指令中的整数用有符号变长编码。字符串按字节计长，浮点数按 IEEE-754 位模式保存。`MaxOpcodeSize` 为 32 MiB，`MaxSealedSize` 多 40 字节。解码结构预算为 128 MiB 的估算值，声明最多嵌套 256 层。结构校验不验证来源。版本不匹配时从受信源码重建。

[65 条指令](INSTRUCTIONS.md) · [优化条件](OPTIMIZER.md) · [格式实现](../opcode.go) · [认证实现](../seal.go) · [容量测试](LARGE.md)
