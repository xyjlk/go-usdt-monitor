# go-usdt-monitor

[![CI](https://github.com/xyjlk/go-usdt-monitor/actions/workflows/ci.yml/badge.svg)](https://github.com/xyjlk/go-usdt-monitor/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/xyjlk/go-usdt-monitor.svg)](https://pkg.go.dev/github.com/xyjlk/go-usdt-monitor)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

一个轻量、可复用、面向生产环境的 Go SDK：监听指定链上**某一个 USDT 合约的全部
ERC-20/TRC-20 `Transfer` 事件**，解析后通过回调交给调用方。

SDK 只负责链上扫描：RPC、`eth_getLogs`、区块游标、确认数、链重组、重试和限流。
**不负责**收款地址管理、余额、订单或业务入账。

## 特性

- 每条链独立扫描任务和内存区块游标，支持多链并发。
- `eth_getLogs` 按可配置、自适应调整的区块范围批量查询。
- 只按 `Transfer(address,address,uint256)` 事件签名过滤，不设置
  `topics[1]` / `topics[2]` 地址过滤。
- 使用 `math/big` 精确处理金额，绝不使用浮点数。
- 启动时自动读取 `symbol()` 和 `decimals()`，也支持手动覆盖。
- 支持确认数、`BlockHash` 链重组检测和 `OnReorg` 通知。
- 回调至少一次投递，失败可重试；调用方使用
  `ChainID + TxHash + LogIndex` 实现幂等。
- 区分 HTTP 429、JSON-RPC `-32005`、超时、连接失败、返回日志过多、参数错误。
- 按 Provider 共享请求限流和 **Credits** 限流，避免多链突破同一个 API Key 配额。
- 可按 Provider 配置 `MinRequestInterval`，让共享同一 API Key 的多链请求错峰发送。
- 附带 `cmd/gateway` 服务，把解析后的转账通过 WebSocket 推送给其他项目。
- 不依赖数据库、Web 框架或地址簿。

## 不做什么

- 不添加/删除/维护监控地址。
- 不过滤收款地址或发送地址。
- 不维护用户与钱包映射。
- 不查询余额、创建充值订单或更新业务余额。
- 不持久化扫描游标。

## 支持的链

| 链 | Chain ID | USDT 合约 | 精度 |
|---|---:|---|---:|
| Ethereum Mainnet | 1 | `0xdAC17F958D2ee523a2206206994597C13D831ec7` | 6 |
| Polygon PoS | 137 | `0xc2132D05D31c914a87C6611C10748AEb04B58e8F` | 6 |
| Arbitrum One | 42161 | `0xFd086bC7CD5C481DCC9C85ebE478A1C0b69FCbb9` | 6 |
| Tron Mainnet | 728126428 | `TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t`（`0xa614f803b6fd780986a42c78ec9c7f77e6ded13c`） | 6 |

Tron 通过其 Ethereum-compatible `/jsonrpc` 接口接入。SDK 内部使用 20 字节 hex
地址，`TokenAddress` 同时接受 Base58Check `T...` 地址和 hex 形式。

地址在 2026-11-29/30 通过 Tether、Polygon 官方文档、Blockscan/Etherscan、TronScan
以及真实主网 `symbol()` / `decimals()` 调用核实。当前 Polygon / Arbitrum 合约返回
的新 symbol 分别为 `USDT0` / `USD₮0`；SDK 会在启动时动态读取合约值。`chain` 包
仅提供便利预设，调用方始终可以传入任意兼容合约地址。后续增加 BSC、Optimism、
Base、Avalanche 等 EVM 链不需要修改扫描器。

开发阶段使用 Infura 对 Ethereum / Polygon / Arbitrum 三条主网、并使用 Tron
`/jsonrpc` 对 Tron 主网进行了真实冒烟测试，四条链均成功收到事件；Tron 事件地址
可以通过 `chain.TronAddressFromHex` 转回 Base58。共享 Provider 遇到 HTTP 429 时
会自动退避重试。

## 安装

```bash
go get github.com/xyjlk/go-usdt-monitor
```

需要 Go 1.24 或更高版本。

## 快速开始

```go
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	monitor "github.com/xyjlk/go-usdt-monitor"
)

func main() {
	apiKey := os.Getenv("INFURA_API_KEY")
	if apiKey == "" {
		log.Fatal("INFURA_API_KEY is required")
	}

	cfg := monitor.Config{
		Chains: []monitor.ChainConfig{
			{
				ChainID:      1,
				Name:         "Ethereum",
				RPCURL:       "https://mainnet.infura.io/v3/" + apiKey,
				TokenAddress: "0xdAC17F958D2ee523a2206206994597C13D831ec7",
			},
		},
		PollInterval:  30 * time.Second,
		Confirmations: 12,
	}

	m, err := monitor.New(cfg)
	if err != nil {
		log.Fatal(err)
	}

	m.OnTransfer(func(ctx context.Context, event monitor.TransferEvent) error {
		log.Printf("chain=%s from=%s to=%s amount=%s tx=%s block=%d status=%s",
			event.ChainName, event.From, event.To, event.Amount,
			event.TxHash, event.BlockNumber, event.Status)
		return nil
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := m.Start(ctx); err != nil {
		log.Fatal(err)
	}
	if err := m.Wait(); err != nil {
		log.Fatal(err)
	}
}
```

`Start` 完成链 ID 校验、代币元数据读取并启动扫描后返回；`Wait` 阻塞到上下文取消
或 `Stop()` 被调用。最小程序也可以直接使用
`m.Start(context.Background())` 然后 `m.Wait()`。

**幂等键：`ChainID + TxHash + LogIndex`。**

## 多链与共享 Infura Credits

```go
cfg := monitor.Config{
	Chains: []monitor.ChainConfig{
		{
			ChainID: 1, Name: "Ethereum",
			RPCURL:       "https://mainnet.infura.io/v3/" + apiKey,
			TokenAddress: "0xdAC17F958D2ee523a2206206994597C13D831ec7",
			Provider:     "infura",
		},
		{
			ChainID: 137, Name: "Polygon",
			RPCURL:       "https://polygon-mainnet.infura.io/v3/" + apiKey,
			TokenAddress: "0xc2132D05D31c914a87C6611C10748AEb04B58e8F",
			Provider:     "infura",
		},
		{
			ChainID: 42161, Name: "Arbitrum",
			RPCURL:       "https://arbitrum-mainnet.infura.io/v3/" + apiKey,
			TokenAddress: "0xFd086bC7CD5C481DCC9C85ebE478A1C0b69FCbb9",
			Provider:     "infura",
		},
	},
	Providers: map[string]monitor.ProviderConfig{
		"infura": {
			RequestsPerSecond: 10,
			RequestBurst:      5,
			// 让共用这个 API Key 的多链请求错峰。
			MinRequestInterval: 250 * time.Millisecond,
			CreditsPerSecond:  500, // Infura Free；请按实际套餐修改
			CreditWindow:       time.Second,
			CreditSafetyFactor: 0.8, // 最多使用 400 credits/s
			DefaultCreditCost: 80,
			CreditCosts: map[string]int{
				"eth_chainId":          5,
				"eth_blockNumber":      80,
				"eth_getBlockByNumber": 80,
				"eth_call":             80,
				"eth_getLogs":          255,
			},
		},
	},
	PollInterval:  30 * time.Second,
	Confirmations: 12,
	StaggerDelay:  250 * time.Millisecond,
}
```

相同 `Provider` 的链共享同一个限流器。若 `Providers` 只有一个条目，可以省略
`Provider`，所有链自动共享；配置多个 Provider 时必须显式指定。

完整示例：[`examples/multichain`](examples/multichain/main.go)、
[`examples/tron`](examples/tron/main.go)；实时 Credits 诊断程序：
[`cmd/credits-test`](cmd/credits-test/main.go)。

## WebSocket 网关

[`cmd/gateway`](cmd/gateway/main.go) 把 SDK 封装成独立服务：用 Infura、Chainstack
或其他 Ethereum-compatible JSON-RPC 地址扫描配置的合约，并把解析后的每笔转账
通过 WebSocket 推送给其他项目。

```bash
export INFURA_API_KEY=...
go run ./cmd/gateway -config cmd/gateway/gateway.example.json
```

配置文件声明 Provider、链和合约。`rpcUrl` 中的 `${VAR}` 会从环境变量展开；变量
缺失时启动直接失败，而不是生成一个不可用的地址：

```json
{
  "listen": "127.0.0.1:8787",
  "pollInterval": "3m",
  "providers": {
    "infura": {
      "requestsPerSecond": 10,
      "requestBurst": 1,
      "minRequestInterval": "1s",
      "creditsPerSecond": 500,
      "creditSafetyFactor": 0.8,
      "creditCosts": {"eth_blockNumber": 80, "eth_getLogs": 255}
    }
  },
  "chains": [
    {
      "chainId": 1,
      "rpcUrl": "https://mainnet.infura.io/v3/${INFURA_API_KEY}",
      "tokenAddress": "0xdAC17F958D2ee523a2206206994597C13D831ec7",
      "provider": "infura"
    }
  ]
}
```

Chainstack 及其他兼容 Provider 的写法相同：把 `rpcUrl` 换成对应地址，并把共用同一
个 API Key 的链配置成同一个 `provider`。这样它们共享同一个限流器和请求节拍器，
请求会按 `minRequestInterval` 错开，而不是在同一秒内一起发出。

网关默认值按低 Credits 消耗设置：`pollInterval` 3 分钟、`blockRange` 2000、
`maxBlockRange` 10000、`growThreshold` 5000、`shrinkThreshold` 10000、
`staggerDelay` 1 秒、`confirmations` 12。`timestampMode` 在 Ethereum 和 Tron 上
默认 `auto`（Provider 会返回日志时间戳），其他链默认 `none`，从而避免为每个有
日志的区块额外请求一次 `eth_getBlockByNumber`。可用全局或链级 `timestampMode`
覆盖。

### Provider 免费账户的查询上限

2026-12-11 核对的免费账户 `eth_getLogs` 限制：

| Provider / 套餐 | `eth_getLogs` 限制 |
|---|---|
| Infura 免费版 | 单次最多 10,000 条结果；单次查询不超过 10 秒；官方未限定区块跨度；每次 255 Credits |
| Chainstack Developer（免费） | 单次最多 100 个区块；25 请求/秒 |

由于两家的限制不同，区块范围现在支持按链覆盖。网关默认值（初始 2000、
最大 10000）适合 Infura 这类以结果数和查询耗时为上限的端点；Chainstack
Developer 的链必须把两者都覆盖为 100：

```json
{
  "chainId": 728126428,
  "name": "Tron",
  "tokenAddress": "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
  "blockRange": 100,
  "maxBlockRange": 100
}
```

`growThreshold` 5000 与 `shrinkThreshold` 10000 让自适应范围尽量贴近 Provider
的结果上限，不再像旧默认值那样在 5,000 条时就提前减半，从而让每次请求尽量取满
免费账户允许的数据量。

### WebSocket 协议

连接 `ws://<listen>/ws` 后发送 JSON：

```json
{"op":"subscribe","id":"deposits","chains":[1],"addresses":["0x..."],"direction":"in","minAmount":"100"}
```

所有过滤条件都是可选的。`addresses` 默认匹配发送方或接收方；`direction` 为 `in`
时只匹配接收方，为 `out` 时只匹配发送方；`minAmount` 使用代币整数单位。
订阅成功返回：

```json
{"op":"subscribed","id":"deposits"}
```

命中的转账会带上客户端指定的订阅 ID 推送：

```json
{"type":"transfer","subscription":"deposits","data":{"chainId":1,"from":"0x...","to":"0x...","amount":"250","txHash":"0x...","blockNumber":123,"status":"confirmed"}}
```

链重组通知使用 `{"type":"reorg",...}`。`{"op":"unsubscribe","id":"deposits"}`
删除订阅，`{"op":"ping"}` 返回 `{"op":"pong"}`，非法订阅返回
`{"op":"error","id":"...","error":"..."}`。客户端发送缓冲满时事件会被丢弃；
`/healthz` 暴露连接数、订阅数和丢弃计数，`/stats` 还会返回限流器统计。

当前版本的 WebSocket **没有鉴权**，因此默认只监听 `127.0.0.1:8787`。如果要暴露到
网络，请放在带鉴权的反向代理之后。

## Tron

Tron 提供 Ethereum-compatible `/jsonrpc` 接口，复用同一扫描器：

```go
tron := chain.Tron()

cfg := monitor.Config{
	Chains: []monitor.ChainConfig{
		{
			ChainID:      tron.ChainID, // 728126428
			Name:         tron.Name,
			RPCURL:       os.Getenv("TRON_RPC_URL"), // .../jsonrpc
			TokenAddress: tron.USDTBase58,           // TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t
		},
	},
	PollInterval:   15 * time.Second,
	Confirmations:  20, // Tron solidified 区块通常约 19 个确认
	BlockRange:     50,
	MinBlockRange:  1,
	MaxBlockRange:  200,
	RequestTimeout: 30 * time.Second,
}

m, err := monitor.New(cfg)
// ...
m.OnTransfer(func(ctx context.Context, event monitor.TransferEvent) error {
	log.Printf("from=%s to=%s amount=%s tx=%s",
		chain.TronAddressFromHex(event.From),
		chain.TronAddressFromHex(event.To),
		event.Amount,
		event.TxHash,
	)
	return nil
})
```

- `ChainID` 为 `728126428`。
- `TokenAddress` 接受 Base58Check `T...` 合约地址，也接受 20 字节 `0x...` 形式。
- `event.From` / `event.To` 为跨链统一的 20 字节地址，可用
  `chain.TronAddressFromHex` 转回 Tron Base58。
- SDK 使用 Tron 的 `eth_getLogs`、`eth_getBlockByNumber`、`eth_call` 和
  `eth_chainId`。
- RPC URL 通常包含 API Key，请用 `TRON_RPC_URL` 环境变量，不要提交到仓库。

完整示例：[`examples/tron`](examples/tron/main.go)。

## 事件字段

| 字段 | 类型 | 含义 |
|---|---|---|
| `ChainID` | `uint64` | 兼容 EVM 的链 ID（Tron 为 `728126428`） |
| `ChainName` | `string` | 链名称 |
| `TokenAddress` | `common.Address` | 发出日志的 USDT 合约 |
| `Symbol` | `string` | 链上 `symbol()` 或覆盖值 |
| `Decimals` | `uint8` | 链上 `decimals()` 或覆盖值 |
| `From` | `common.Address` | 发送方（铸造时可能为零地址） |
| `To` | `common.Address` | 接收方（销毁时可能为零地址） |
| `Amount` | `string` | 精确十进制字符串，如 `"1.234567"` |
| `RawAmount` | `*big.Int` | 原始整数金额 |
| `TxHash` | `common.Hash` | 交易哈希 |
| `BlockNumber` | `uint64` | 区块高度 |
| `BlockHash` | `common.Hash` | 扫描时的区块哈希 |
| `TxIndex` | `uint` | 交易在区块中的索引 |
| `LogIndex` | `uint` | 日志在区块中的索引 |
| `Timestamp` | `time.Time` | 区块时间（UTC）；仅 `TimestampMode: none` 且 Provider 不返回 `blockTimestamp` 时为零值 |
| `Confirmations` | `uint64` | 扫描时 `latest - block + 1` |
| `Status` | `EventStatus` | 达到确认数时为 `confirmed`，否则 `pending` |

`Amount` 通过整数和字符串运算生成，不经过 `float32/float64`，2^256-1 也能精确
表示；末尾无意义的零会删除，例如 6 位精度下的 `1500000` 输出 `"1.5"`。

Tron 事件的 `From` / `To` 同样为 20 字节地址；可用
`chain.TronAddressFromHex(event.From)` 转为 Base58 地址。

## 配置默认值

| 配置 | 默认值 | 说明 |
|---|---|---|
| `PollInterval` | `30s` | 扫描轮询间隔 |
| `Confirmations` | `12` | 确认数 |
| `BlockRange` | `1000` | 初始区块范围 |
| `MinBlockRange` / `MaxBlockRange` | `1` / `1000` | 自适应范围边界 |
| `GrowThreshold` / `ShrinkThreshold` | `100` / `5000` | 范围内日志数阈值 |
| `ReorgDepth` | `128` | 内存中用于重组回溯的区块哈希范围 |
| `TimestampMode` | `auto` | `auto` 使用日志 `blockTimestamp`；`block` 总是查区块头；`none` 不查区块头。可用 `ChainConfig.TimestampMode` 按链覆盖 |
| `StaggerDelay` | `250ms` | 多链启动错峰 |
| `PollJitter` | `0.1` | 轮询随机抖动比例 |
| `RequestTimeout` | `30s` | 单次 RPC HTTP 超时 |
| `Retry` | 6 次，500ms 起，最大 20s，×2，±20% | RPC 重试 |
| `CallbackRetry` | 同上 | 回调重试 |

所有重试次数、初始/最大等待时间、倍率、抖动均可配置。非标准代币可通过
`TokenSymbol` / `TokenDecimals` 跳过元数据 RPC。

`ChainConfig.BlockRange` 和 `ChainConfig.MaxBlockRange` 可按链覆盖全局
`eth_getLogs` 区块范围。Provider 对区块跨度有硬限制时使用（例如 Chainstack
Developer 的 100 区块限制），否则沿用全局值；自适应放大/缩小也按链独立生效，
不会因为某一条受限的链拖小其他链的批次。

对于 Polygon / Arbitrum 等不返回 `blockTimestamp` 的 Provider，可按链关闭时间戳
区块头：

```go
cfg.Chains[1].TimestampMode = monitor.TimestampNone // event.Timestamp 可能为零值
```

## RPC 限流与 Infura Credits

限流器有三个独立维度：

- `RequestsPerSecond` + `RequestBurst`：请求次数。
- `CreditsPerSecond` + `CreditWindow` + `CreditSafetyFactor`：按 JSON-RPC 方法加权的 Credits。
- `MinRequestInterval`：同一 Provider 下连续两次请求的最小间隔，由共用该 API Key
  的所有链共享。它把多链请求错开，避免它们在同一瞬间发出而触发每秒 429。

Credits 使用**严格滚动窗口**，不是大容量令牌桶。500 credits/s、默认 0.8 安全系数
时，任意 1 秒窗口最多只使用 400 Credits，并按有效速率平滑发送。这样保留了 20%
余量，也避免了“先瞬间花 500，再在下一秒花 500”的突发模式；这种突发正是很多
HTTP 429 的来源。如果 Provider 文档定义了不同窗口，可设置 `CreditWindow`。

`ProviderConfig` 由所有引用该 Provider 的链共享。SDK **不硬编码任何 Provider
的免费额度或 Credits 表**，所有参数由调用方配置。

2026-11-29 查询 [Infura Credit costs](https://docs.infura.io/get-started/pricing/credit-cost)
与 [Pricing](https://docs.infura.io/get-started/pricing) 的结果：

| 方法 | Credits |
|---|---:|
| `eth_chainId` | 5 |
| `eth_blockNumber` | 80 |
| `eth_getBlockByNumber` | 80 |
| `eth_call` | 80 |
| `eth_getLogs` | 255 |

当时 Free 套餐为 **500 credits/秒**、3,000,000 credits/天。套餐和价格会变化，请以
Infura 官网为准。现在每条链一轮扫描约消耗
`80 (blockNumber) + 255 (getLogs) + 80 (重组检查) = 415`
Credits，额外的区块范围只会增加 `eth_getLogs`。目标区块哈希直接取自
`eth_getLogs` 的返回结果，不再单独请求区块头。旧版本还会为每个有日志的区块调用
一次 80 Credits 的时间戳区块头；v0.1.4 在 Infura / Tron 上改用 `eth_getLogs`
返回的 `blockTimestamp`，不再产生这部分开销。Infura 的 Polygon / Arbitrum 不返回
该字段；如果不需要时间戳，可设置 `TimestampMode: none` 跳过回退查询。

`CreditBurst` 仅保留用于向后兼容并做校验；实际调度由滚动窗口和平滑限速决定。
新代码应使用 `CreditWindow` 和 `CreditSafetyFactor`。

| Provider 字段 | 默认值 | 含义 |
|---|---|---|
| `CreditWindow` | `1s` | 滚动统计窗口 |
| `CreditSafetyFactor` | `0.8` | 允许使用 Provider 额度的比例 |
| `RequestBurst` | `1` | 请求次数突发，与 Credits 独立 |
| `MinRequestInterval` | `0`（关闭） | 连续请求的最小间隔，用于错开共用 API Key 的多链请求 |

### 实时观察 Credits

`Monitor.LimiterStats()` 按 Provider 返回：

- 当前滚动窗口 Credits 与上限；
- 按 Chain ID、JSON-RPC 方法拆分；
- 累计 Credits、请求数；
- 限流等待次数/时间；
- 最近一次 429 的链、方法以及当时本地窗口用量。

详见 [Credits 测试程序](#credits-测试程序)。

### Credits 测试程序

[`cmd/credits-test`](cmd/credits-test/main.go) 使用真实 SDK 连接 Ethereum /
Polygon / Arbitrum，并在 Bubble Tea 终端界面中展示实时 **令牌桶**、Credits
仪表、按链/按方法拆分、格式化日志和 429 诊断：

```text
╭────────────────────────────────────────────────────────────────────────────╮
│ ◆ go-usdt-monitor  CREDITS LAB                                            │
│ Ethereum · Polygon · Arbitrum · poll 10s · refresh 1s · log INFO          │
╰────────────────────────────────────────────────────────────────────────────╯
╭──────────────────────────────────────╮ ╭─────────────────────────────────╮
│ TOKEN BUCKET                         │ │ CREDIT METER                    │
│ ╭────────────────────────────╮       │ │ LIMIT 500/s  SAFETY 80%         │
│ │░░░░░░░░░░░░░░░░░░░░░░░░░░░░│       │ │ EFFECTIVE 400/s                 │
│ │░░░░░░░░░░░░░░░░░░░░░░░░░░░░│       │ │ WINDOW USED 335 / 400 (84%)     │
│ │░░░░░░░░░░░░░░░░░░░░░░░░░░░░│       │ │ ███████████████████████░░░░░░░░ │
│ │████████████████████████████│       │ │ REQUESTS 189   TRANSFERS 431    │
│ ╰──────────────┬─────────────╯       │ │ WAITS 194      429s 0           │
│                ╱                     │ │ BY CHAIN 1=80 137=255           │
│ AVAILABLE  65 / 400 credits          │ │ BY METHOD eth_getLogs=255 ...   │
╰──────────────────────────────────────╯ ╰─────────────────────────────────╯
╭────────────────────────────────────────────────────────────────────────────╮
│ LIVE LOG  last 2                                                           │
│ 00:01:01 INFO rpc request admitted  chain_id=1 method=eth_getLogs cost=255│
╰────────────────────────────────────────────────────────────────────────────╯
q quit · r refresh · window 1s                     credits/s 500 → 400 effective
```

运行：

```bash
export INFURA_API_KEY=...
go run ./cmd/credits-test \
  -poll 10s \
  -duration 2m \
  -credits 500 \
  -safety 0.8 \
  -window 1s \
  -timestamp-mode auto
```

不需要 L2 事件时间戳时：

```bash
go run ./cmd/credits-test -timestamp-mode none -poll 10s -duration 2m
```

令牌桶按 `-window` 参数刷新。`q`、`Esc`、`Ctrl+C` 退出，`r` 立即刷新。使用
`-log-level debug` 可以把每个被放行 RPC 请求及其 Credits 成本写入日志面板。界面
使用 Bubble Tea 和 Lip Gloss 构建。如果 stdout 不是终端，程序自动回退为纯文本
面板；也可用 `-plain` 强制纯文本。

重要：Infura 的 `eth_getLogs` 在 Ethereum 上返回 `blockTimestamp`，但在 Polygon /
Arbitrum 上**不返回**。默认 `-timestamp-mode auto` 为了精确时间戳会在这些 L2 上
回退到 `eth_getBlockByNumber`。如果不需要事件时间戳，使用
`-timestamp-mode none` 可以消除这些区块头调用：

显示内容：

- 当前滚动窗口 Credits 与有效上限；
- 按 Chain ID、JSON-RPC 方法拆分；
- 累计 Credits、请求数、等待时间、已收到 Transfer 数；
- 最近一次 429 的链、方法以及当时本地窗口用量；`RateLimitEvents` 统计每一次 429
  响应（包括重试）；
- 自动区分“本地限流器确实超支”和“本地未超支，可能是共享 Key 或 Key 侧限额”。

如果 429 发生时本地窗口远低于配置上限，说明不是 SDK 在超发；应检查同一 API Key
是否被其他进程使用、Infura Dashboard 是否设置了更低的每秒 Key 限额，或实际套餐
额度是否低于配置的 500 credits/s。

### 429 排查

500 credits/秒是**吞吐速率**限制，不是允许瞬间花掉 500 Credits。v0.1.0 使用
500 Credits 的令牌桶突发额度，再加上每秒 500 的补充，可能在滚动 1 秒内接近
1,000 Credits，从而在日额度几乎未使用时也触发 `429 Too Many Requests`。当前实现：

- 严格滚动 1 秒窗口，上限为 `CreditsPerSecond × CreditSafetyFactor`（默认 400）；
- 按有效速率平滑发送；
- SDK 调用的方法中单次最大成本为 255 Credits。

排查步骤：

1. 运行 `cmd/credits-test` 或读取 `Monitor.LimiterStats()`；
2. 查看 `LastRateLimitChainID`、`LastRateLimitMethod` 和
   `LastRateLimitWindowCredits` / `LastRateLimitWindowLimit`；
3. 若本地用量低于上限，说明不是 SDK 超发：检查同一 Key 的其它进程、Infura
   Dashboard 的 Key 每秒限额、或实际套餐额度；
4. 若本地用量正好达到上限，降低 `-safety` 或 `-credits`。不要只依赖调整
   `PollInterval`：一次追赶扫描可能读取很多区块时间戳，每个
   `eth_getBlockByNumber` 消耗 80 Credits。

缩短轮询间隔不会绕过限流器，只会让扫描任务排队。如果 Provider 已经在 Key 级别
限流，客户端缩小查询范围并不能解决。

### 自适应扫描

- 启动时从当前安全高度 `latest - confirmations + 1` 开始，不补扫停机期间历史。
- 每轮只查询游标之后、安全高度之前的区块。
- 游标推进到本轮最高含日志区块；其后的空区块下一轮重扫，因此重组不会隐藏这些区块
  中的转账。已成功处理的分块不会因后续分块失败而回退。
- 查询范围过大、返回日志过多或 `-32005` 查询超时时自动减半并重试同一分块；429 /
  限流消息只退避，不缩小区块范围。
- 优先使用 Provider 在 `eth_getLogs` 中返回的 `blockTimestamp`。Infura 在
  Ethereum 上返回，Tron 也返回，因此这些链不再为每个有日志的区块额外调用
  `eth_getBlockByNumber`。Infura 的 Polygon / Arbitrum **不返回**该字段，
  `auto` 会回退到区块头；`block` 强制查头，`none` 不回退、缺失时 Timestamp
  为零值。
- 日志中的区块哈希直接用作重组锚点，`eth_getBlockByNumber` 只用于每轮一次的重组
  检查；仅当最后一个含日志区块之后的未验证区间超过一个分块时，才额外取一次目标
  区块头，避免安静区间被反复按增长的多分块查询重读。
- 日志很少时逐步扩大范围，最大到 `MaxBlockRange`。

### 为什么不用 eth_getFilterLogs？

`eth_getFilterLogs` 不能替代 `eth_getBlockByNumber`：

- Filter 是有状态的：需要 `eth_newFilter` 创建并保存 filter ID，处理过期和重启，
  与 SDK 的纯内存游标、无状态重启策略不匹配。
- Filter API 返回的仍然只是日志，不含区块时间戳；要 `Timestamp` 仍得查区块头。
- 不同 Provider 对 Filter 的支持和语义不一致，Tron 的 `/jsonrpc` 兼容性也不能
  保证。
- `eth_getFilterChanges` 每次轮询可能更便宜，但引入了有状态订阅生命周期，且不能
  消除时间戳请求。

因此当前设计是：**无状态 `eth_getLogs` + Provider `blockTimestamp` + 每轮一次
目标区块头 + 每轮一次重组检查**。`eth_getBlockByNumber` 只用于游标哈希、重组
校验以及时间戳兜底。

## 确认数与链重组

定义：

- `Confirmations = latest - BlockNumber + 1`（事件所在区块算第 1 个确认）。
- 安全高度 = `latest - requiredConfirmations + 1`。
- 扫描器只查询安全高度以内的日志，因此正常事件至少达到配置确认数。
- 只有 `Confirmations >= required` 才标记 `confirmed`。

链重组：

- 扫描器在每轮检查游标区块的规范哈希。
- 哈希变化时，在 `ReorgDepth` 内回溯缓存，触发 `OnReorg`，重置游标并重扫规范链。
- `ForkBlock` 是保守值；窗口内找不到匹配缓存时，会从最旧可能分叉点重扫。
- 已交付的旧链事件无法撤回，调用方必须结合重组通知和幂等键自行对账。
- `OnReorg` 持续失败时不会越过未通知的重组继续前进，下一轮会重试通知。

`confirmed` **不等于绝对最终性**，只表示扫描时已达到配置的确认深度。

## 投递可靠性与边界

- 投递语义为 **at-least-once**，允许重复。
- 同一条链内按日志顺序串行回调；不同链并发，慢回调不会阻塞其他链。
- 回调失败会按 `CallbackRetry` 重试；全部失败后游标不前进，下一轮会重放该范围。
- 游标只在内存中。进程重启后从新的安全高度开始，不补扫停机期间区块；崩溃可能
  导致停机窗口事件丢失。本 SDK 不宣称崩溃安全的 exactly-once。
- 无法解析的 Transfer 日志会记录告警并跳过，不会永久卡住扫描器。
- `Monitor.Errors()` 提供非阻塞诊断通道，`Wait` 返回后关闭；也可以通过 `Logger`
  接收结构化日志。

## 错误处理

- `Start` 返回配置、连接、链 ID、代币元数据错误。
- 链 ID 不匹配可用 `errors.Is(err, monitor.ErrChainIDMismatch)` 判断。
- 元数据读取失败包裹 `monitor.ErrTokenMetadata`。
- 运行期错误通过日志和 `Errors()` 报告；扫描循环继续。
- `rpc.KindOf(err)` 可区分 `rate_limited`、`timeout`、`connection`、
  `range_too_large`、`unavailable`、`invalid_argument`、`canceled`、`unknown`。
- RPC URL 可能含 API Key，SDK 会在错误和日志中脱敏。

## 日志

`monitor.Logger` 只有 `Debug/Info/Warn/Error` 四个方法；默认丢弃日志。
可用 `monitor.NewSlogLogger(*slog.Logger)` 适配 `log/slog`。SDK 不直接输出业务
日志，Logger 实现需并发安全。

## 测试

```bash
go test ./...
go test -race ./...
go vet ./...
go build ./...
```

单元测试和集成测试使用确定性的内存 JSON-RPC 服务，不需要付费 RPC。覆盖日志解析、
金额边界、链配置、Tron Base58 地址与校验和、多链并发、共享 Credits 限流、严格滚动窗口与旧突发行为回归、
429/`-32005`/超时/5xx/参数错误、按链/按方法的 429 快照诊断、回调重试、游标推进、
链重组、自适应范围和完整 Mock 流程。

## 目录结构

```
.
├── chain/              链与 USDT 预设
├── parser/             Transfer 解析与精确金额格式化
├── rpc/                JSON-RPC 客户端、错误分类、重试、限流
├── internal/testrpc/   测试用内存 JSON-RPC 服务
├── examples/           可运行示例
├── cmd/credits-test/   实时 Credits/429 诊断工具
├── cmd/gateway/        WebSocket 订阅网关与示例配置
├── tests/              仅使用公开 API 的黑盒测试
├── monitor.go          对外生命周期与多链编排
├── scanner.go          单链扫描、确认数、重组
├── types.go            公开事件和回调类型
├── config.go           配置与默认值
├── errors.go           公开错误类型
└── logger.go           Logger 接口和 slog 适配
```

## License

MIT，详见 [LICENSE](LICENSE)。
