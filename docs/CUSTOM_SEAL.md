# 自定义字节码加密与密钥轮换

`php.OpcodeCipher` 让 Go 宿主按密钥 ID 选择已审核的 [`cipher.AEAD`](https://pkg.go.dev/crypto/cipher#AEAD)。单程序和整个模块集均可封装。构建阶段加密一次，运行时认证、解密和加载一次，再由多个 VM 共享只读程序。执行 PHP 时无需访问密钥服务。

默认的 [`Seal`、`OpenProgram`、`OpenModules` 和 gophp 命令](OPCODE.md)沿用 GPHS 格式。`OpcodeCipher` 使用独立的 GPHA 格式，仅用于字节码。两种格式不自动互认，也不会在认证失败后尝试明文加载。

## 接入

下例使用 Go 标准库 AES-GCM。`keys` 是宿主已审核的只读密钥表，每个条目为独立生成的 32 字节随机密钥。调用方负责保管和轮换。

```go
func ordersCipher(keys map[string][]byte) php.OpcodeCipher {
	return php.OpcodeCipher{
		KeyID: "orders-v3",
		Resolve: func(ctx context.Context, id string) (cipher.AEAD, error) {
			key, ok := keys[id]
			if !ok || len(key) != php.KeySize {
				return nil, php.ErrAuthentication
			}
			block, err := aes.NewCipher(key)
			if err != nil {
				return nil, err
			}
			return cipher.NewGCM(block)
		},
	}
}
```

导入 `context`、`crypto/aes`、`crypto/cipher` 和 `php "github.com/AliceSync/go-php"`。设 `c := ordersCipher(keys)`，`aad := []byte("acme/orders/release-17")`。每步检查返回的 `error`。

| 目标 | 构建 | 服务启动 |
| --- | --- | --- |
| 单程序 | `box, err := c.SealProgram(ctx, p, aad)` | `p, err := c.OpenProgram(ctx, box, aad)` |
| 模块集 | `box, err := c.SealModules(ctx, m, aad)` | `m, err := c.OpenModules(ctx, box, aad)` |

[可执行示例](../custom_seal_example_test.go)使用临时密钥，编译两个文件、封装、加载和执行。预期输出 `42`。

```sh
go test -count=1 -run '^(ExampleOpcodeCipher|TestOpcodeCipher.*)$' .
```

## 轮换和边界

- `KeyID` 只用于写入。读取时，`Resolve(ctx, id)` 接收包内 ID。该值在回调时**尚未通过认证**。按可信的租户、业务和 ID 白名单选择密钥与算法。接入 KMS 时，先把 ID 映射到预设资源，限制调用频率和超时。不要直接拼接文件路径、URL 或远端资源名。
- 轮换时先让读取方识别新旧两个 ID，再切换构建端的 `KeyID`，最后在旧包退出使用后禁用旧 ID。使用不可变配置快照或同步保护更新，同一 ID 始终绑定一种算法、一个密钥和一种 nonce 模式。并发调用时，解析器应返回独立或可并发使用的 AEAD。
- 由宿主从可信配置提供相同的外部 AAD，最多 64 KiB。建议绑定租户、用途和期望的发布版本。使用有明确字段边界的编码。防止回滚还需保存可信版本状态，见[在线换版](RELOAD.md)。
- 支持固定密文增量 16 至 256 字节。显式 nonce 长度须为 12 至 32 字节，封装器用 [`crypto/rand`](https://pkg.go.dev/crypto/rand#Read) 随机生成。仅使用允许随机 nonce 的实现。`NonceSize() == 0` 时，提供方负责安全生成并封装 nonce，例如 Go 1.24 起的 [`cipher.NewGCMWithRandomNonce`](https://pkg.go.dev/crypto/cipher#NewGCMWithRandomNonce)。随机 96 位 nonce 的 AES-GCM 密钥应在累计封装达到 2³² 次前轮换。大小检查不能验证自定义实现的密码学安全性。
- `Resolve` 接收非空上下文，调用方传入 `nil` 时使用 `context.Background()`。取消检查覆盖密钥解析、封装和解密的边界，以及字节码加载。阻塞的宿主回调、序列化和单次 AEAD 运算无法中途抢占。库会清空临时明文字节切片。Go 对象、密钥服务和已加载程序仍需[宿主管理](../SECURITY.md)。

## GPHA v1 格式

多字节整数用大端编码。完整包上限为 `php.MaxOpcodeEnvelopeSize`。读取文件或网络输入时，宿主应在整包进入内存前限制字节数。

| 字节偏移 | 字段 |
| --- | --- |
| 0–3 | `GPHA` |
| 4–5 | 版本 1 |
| 6 | 程序 1，模块集 2 |
| 7 | 密钥 ID 长度 1 至 128。首字符为 ASCII 字母或数字，后续还可用 `.`、`_`、`-` |
| 8–9 | 显式 nonce 长度，随后一个保留零字节 |
| 10–11 | 固定密文增量，含 AEAD 自行封装的 nonce |
| 12–15 | GPHO 明文长度，最多 32 MiB |
| 16 起 | 公开密钥 ID、显式 nonce、AEAD 密文 |

认证数据按顺序拼接固定头、密钥 ID、显式 nonce 和外部 AAD。包内不写入外部 AAD。解密时，格式错误、未知 ID、解析器故障和认证失败均返回 `php.ErrAuthentication`。认证成功后仍执行完整的 GPHO 加载校验。写入端配置或密钥解析失败返回 `php.ErrOpcodeCipher`。超出外部 AAD 上限返回 `php.ErrLimit`。上下文取消或超时可用 `errors.Is` 判断。

[实现](../custom_seal.go) · [格式、错误与并发轮换测试](../custom_seal_test.go) · [自动 nonce 测试](../custom_seal_nonce_test.go)
