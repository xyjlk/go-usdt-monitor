# go-usdt-monitor

[![CI](https://github.com/xyjlk/go-usdt-monitor/actions/workflows/ci.yml/badge.svg)](https://github.com/xyjlk/go-usdt-monitor/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/xyjlk/go-usdt-monitor.svg)](https://pkg.go.dev/github.com/xyjlk/go-usdt-monitor)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

A small, production-oriented Go SDK that scans **all ERC-20/TRC-20 `Transfer`
events** for one USDT contract per chain and delivers decoded events to your
code.

The SDK owns the chain mechanics: RPC access, `eth_getLogs`, block cursors,
confirmation depth, reorg detection, retries, and rate limiting. It does **not**
own recipient addresses, balances, orders, or accounting. Those belong to the
calling application.

```
USDT contract ──eth_getLogs(Transfer)──> parser ──> TransferEvent ──> your callback
      ▲                                                                    │
      └──────────── scanner cursor / confirmations / reorg ◄────────────────┘
```

## Contents

- [Features](#features)
- [Non-goals](#non-goals)
- [Supported chains](#supported-chains)
- [Install](#install)
- [Quick start](#quick-start)
- [Multi-chain and shared Infura credits](#multi-chain-and-shared-infura-credits)
- [WebSocket gateway](#websocket-gateway)
- [Tron](#tron)
- [Event fields](#event-fields)
- [Configuration](#configuration)
- [RPC rate limiting and Infura credits](#rpc-rate-limiting-and-infura-credits)
- [Confirmations and chain reorganizations](#confirmations-and-chain-reorganizations)
- [Delivery guarantees and reliability boundaries](#delivery-guarantees-and-reliability-boundaries)
- [Error handling](#error-handling)
- [Logging](#logging)
- [Examples](#examples)
- [Testing](#testing)
- [Project layout](#project-layout)
- [License](#license)

## Features

- One scanner per chain, with an independent in-memory block cursor.
- `eth_getLogs` batched over configurable, adaptive block ranges.
- `Transfer(address,address,uint256)` topic filtering only: **no recipient or
  sender topic filters**.
- Exact integer amount handling with `math/big`; no floating point.
- On-chain `symbol()` and `decimals()` detection, with optional overrides.
- Confirmation-depth scanning and `BlockHash`-based reorg detection.
- At-least-once callback delivery with configurable retries.
- Exponential backoff with jitter for HTTP 429, JSON-RPC `-32005`, timeouts,
  connection failures, and provider 5xx responses.
- Provider-scoped request and **credit** limiters shared by all chains that use
  the same RPC provider/API key.
- No database, ORM, address book, or business framework.

## Non-goals

This SDK deliberately does **not**:

- add, remove, or manage monitored addresses;
- filter by sender or recipient;
- maintain users, wallets, deposits, or balances;
- query account balances or create orders;
- bind to a database or web framework;
- persist the scan cursor.

## Supported chains

| Chain | Chain ID | Canonical USDT contract | Symbol | Decimals |
|---|---:|---|---|---:|
| Ethereum Mainnet | 1 | `0xdAC17F958D2ee523a2206206994597C13D831ec7` | USDT | 6 |
| Polygon PoS Mainnet | 137 | `0xc2132D05D31c914a87C6611C10748AEb04B58e8F` | USDT0 | 6 |
| Arbitrum One | 42161 | `0xFd086bC7CD5C481DCC9C85ebE478A1C0b69FCbb9` | USD₮0 | 6 |
| Tron Mainnet | 728126428 | `TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t` (`0xa614f803b6fd780986a42c78ec9c7f77e6ded13c`) | USDT | 6 |

Tron is supported through its Ethereum-compatible JSON-RPC endpoint
(`/jsonrpc`). The SDK uses the 20-byte hex form internally and accepts either
the Base58Check `T...` address or the hex form in `TokenAddress`.

At the time of writing, the Polygon and Arbitrum contracts return the newer
`USDT0` / `USD₮0` symbol strings from `symbol()`. The SDK reads the symbol from
the contract at startup, so event data always reflects the actual contract.
Presets are available in [`chain`](chain/chain.go), but **any** compatible
contract address can be supplied.

Address sources and verification performed on 2026-11-29/30:

- Ethereum: [Tether supported protocols](https://tether.to/en/supported-protocols/)
  and [Etherscan](https://etherscan.io/token/0xdac17f958d2ee523a2206206994597c13d831ec7).
- Polygon: [Polygon stablecoin documentation](https://docs.polygon.technology/payment-services/stablecoins/available-stablecoins.md)
  (listed as USDT0).
- Arbitrum: [Blockscan multichain](https://blockscan.com/Address/0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9)
  and the live contract.
- Tron: [Tether supported protocols](https://tether.to/en/supported-protocols/)
  and [TronScan USDT](https://tronscan.org/#/token20/TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t);
  `eth_chainId`, `eth_call`, `eth_getBlockByNumber`, and `eth_getLogs` were
  verified against the Tron `/jsonrpc` endpoint.
- `symbol()` and `decimals()` were additionally read from all four live
  contracts during development.
- Live smoke runs delivered confirmed events from Ethereum, Polygon, Arbitrum,
  and Tron. Infura HTTP 429 responses were retried with backoff automatically.

Adding BSC, Optimism, Base, Avalanche, or another EVM network only requires a
new `ChainConfig`; no scanner changes are needed.

## Install

```bash
go get github.com/xyjlk/go-usdt-monitor
```

Go 1.24 or newer is required.

## Quick start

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
		log.Printf(
			"chain=%s from=%s to=%s amount=%s tx=%s block=%d confirmations=%d status=%s",
			event.ChainName,
			event.From,
			event.To,
			event.Amount,
			event.TxHash,
			event.BlockNumber,
			event.Confirmations,
			event.Status,
		)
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

`Start` validates the configured chain IDs and token metadata, then returns.
`Wait` blocks until the context is canceled or `Stop` is called. A minimal
program can use `m.Start(context.Background())` followed by `m.Wait()`.

Idempotency key: **`ChainID + TxHash + LogIndex`**.

## Multi-chain and shared Infura credits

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
			// Stagger chains that share this API key.
			MinRequestInterval: 250 * time.Millisecond,
			CreditsPerSecond:  500, // Infura Free; verify your plan.
			CreditWindow:       time.Second,
			CreditSafetyFactor: 0.8, // use at most 400 credits/s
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

All three chains share one limiter because they use the same `Provider` key. If
exactly one entry exists in `Providers`, chains may omit `Provider` and they
automatically share it. Otherwise, `Provider` is required when more than one
provider is configured.

A complete runnable example is in
[`examples/multichain`](examples/multichain/main.go).

## WebSocket gateway

[`cmd/gateway`](cmd/gateway/main.go) turns the SDK into a standalone service
for other projects: it scans the configured contracts through Infura,
Chainstack, or any other Ethereum-compatible JSON-RPC endpoint and pushes every
decoded transfer to websocket subscribers.

```bash
export INFURA_API_KEY=...
go run ./cmd/gateway -config cmd/gateway/gateway.example.json
```

The config file declares providers, chains, and contracts. `${VAR}` references
in `rpcUrl` are expanded from the environment, and a missing variable fails
startup instead of silently producing a broken endpoint:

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

Chainstack and other compatible providers use the same shape: set `rpcUrl` to
the provider endpoint and give every chain that shares one API key the same
`provider` name. They then share one limiter and one request pacer, so their
requests are spaced by `minRequestInterval` instead of firing in the same
second.

Gateway defaults are tuned for low-credit operation: `pollInterval` 3m,
`blockRange` 2000, `maxBlockRange` 10000, `growThreshold` 5000,
`shrinkThreshold` 10000, `staggerDelay` 1s, and `confirmations` 12.
`timestampMode` defaults to `auto` on Ethereum and Tron, where the provider
includes the log timestamp, and to `none` on other chains, which avoids one
`eth_getBlockByNumber` request per block with logs. Set `timestampMode`
globally or inside a chain entry to override it.

### Provider limits used for request sizing

Free-plan `eth_getLogs` limits verified on 2026-12-11:

| Provider / plan | `eth_getLogs` limit |
|---|---|
| Infura Free | 10,000 results per query, 10 s query duration, no documented block-range cap; 255 credits per call |
| Chainstack Developer (free) | 100 blocks per query; 25 requests/second |

Because the limits differ, the range is configurable per chain. The gateway
defaults (2000 initial, 10000 maximum) suit Infura-style endpoints, where the
result count and query duration are the real caps. A Chainstack Developer
chain must override both values to 100:

```json
{
  "chainId": 728126428,
  "name": "Tron",
  "tokenAddress": "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
  "blockRange": 100,
  "maxBlockRange": 100
}
```

`growThreshold` 5000 and `shrinkThreshold` 10000 keep the adaptive range near
the provider's result cap, so the scanner stops splitting at the old
5,000-log boundary and each request carries as much data as the free plan
allows.

### WebSocket protocol

Connect to `ws://<listen>/ws` and send JSON messages:

```json
{"op":"subscribe","id":"deposits","chains":[1],"addresses":["0x..."],"direction":"in","minAmount":"100"}
```

Every filter is optional. `addresses` matches either side unless `direction` is
`in` (recipient) or `out` (sender); `minAmount` is expressed in whole token
units. The reply confirms the subscription:

```json
{"op":"subscribed","id":"deposits"}
```

Matching transfers are pushed with the client-chosen subscription ID:

```json
{"type":"transfer","subscription":"deposits","data":{"chainId":1,"from":"0x...","to":"0x...","amount":"250","txHash":"0x...","blockNumber":123,"status":"confirmed"}}
```

Reorg notices use `{"type":"reorg",...}`. `{"op":"unsubscribe","id":"deposits"}`
removes a subscription and `{"op":"ping"}` returns `{"op":"pong"}`. Invalid
subscriptions return `{"op":"error","id":"...","error":"..."}`. Events are
dropped for clients whose send buffer is full; `/healthz` exposes client,
subscription, and drop counters, and `/stats` also includes limiter statistics.

The websocket API has **no authentication** in this version, so the default
listen address is `127.0.0.1:8787`. Put it behind a reverse proxy that adds
authentication before exposing it to a network.

## Tron

Tron exposes an Ethereum-compatible `/jsonrpc` endpoint. No separate scanner is
needed:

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
	Confirmations:  20, // Tron solidified blocks are commonly ~19 deep.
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

- `ChainID` is `728126428`.
- `TokenAddress` accepts the Base58Check `T...` contract address or its
  20-byte `0x...` form.
- `event.From` and `event.To` are 20-byte addresses for consistency across
  chains. Convert them back to Tron Base58 with `chain.TronAddressFromHex`.
- The SDK uses Tron's `eth_getLogs`, `eth_getBlockByNumber`, `eth_call`, and
  `eth_chainId` methods.
- Do not commit the RPC URL: it usually contains an API key. Use
  `TRON_RPC_URL`.

Complete runnable example:
[`examples/tron`](examples/tron/main.go).

## Event fields

`TransferEvent` contains:

| Field | Type | Meaning |
|---|---|---|
| `ChainID` | `uint64` | EVM-compatible chain ID (Tron: `728126428`). |
| `ChainName` | `string` | Configured or preset name. |
| `TokenAddress` | `common.Address` | USDT contract that emitted the log. |
| `Symbol` | `string` | On-chain `symbol()` or configured override. |
| `Decimals` | `uint8` | On-chain `decimals()` or configured override. |
| `From` | `common.Address` | Sender (zero address possible for mints). |
| `To` | `common.Address` | Recipient (zero address possible for burns). |
| `Amount` | `string` | Exact human-readable decimal, e.g. `"1.234567"`. |
| `RawAmount` | `*big.Int` | Exact base-unit integer, e.g. `1234567`. |
| `TxHash` | `common.Hash` | Transaction hash. |
| `BlockNumber` | `uint64` | Block containing the log. |
| `BlockHash` | `common.Hash` | Canonical block hash at scan time. |
| `TxIndex` | `uint` | Transaction index in the block. |
| `LogIndex` | `uint` | Log index in the block. |
| `Timestamp` | `time.Time` | Block timestamp, UTC. Zero only when `TimestampMode: none` and the provider omits `blockTimestamp`. |
| `Confirmations` | `uint64` | `latestBlock - BlockNumber + 1` at scan time. |
| `Status` | `EventStatus` | `confirmed` when `Confirmations >= required`; otherwise `pending`. |

`Amount` is built by integer string manipulation. It never goes through
`float32` or `float64`, so values such as 2^256-1 remain exact. Trailing
fractional zeros are removed: `1500000` with 6 decimals becomes `"1.5"`, not
`"1.500000"`.

For Tron events, `From`/`To` are the same 20-byte form; use
`chain.TronAddressFromHex(event.From)` to display the Base58Check address.

`EventStatusReorged` is reserved for caller-defined state. The SDK does not
mutate an already-delivered event; it reports a replacement through `OnReorg`.

## Configuration

`monitor.Config` defaults:

| Field | Default | Meaning |
|---|---|---|
| `PollInterval` | `30s` | Target delay between scan cycles. |
| `Confirmations` | `12` | Required confirmation depth. |
| `BlockRange` | `1000` | Initial `eth_getLogs` range in blocks. |
| `MinBlockRange` | `1` | Minimum adaptive range. |
| `MaxBlockRange` | `1000` | Maximum adaptive range. |
| `GrowThreshold` | `100` | Grow range when a chunk has fewer logs. |
| `ShrinkThreshold` | `5000` | Halve range when a chunk has more logs. |
| `ReorgDepth` | `128` | In-memory block-hash history for reorg lookup. |
| `TimestampMode` | `auto` | `auto` uses log `blockTimestamp`; `block` always fetches headers; `none` skips headers. Override per chain with `ChainConfig.TimestampMode`. |
| `StaggerDelay` | `250ms` | Per-chain startup offset. |
| `PollJitter` | `0.1` | Random fraction added to each poll interval. |
| `RequestTimeout` | `30s` | Timeout for one RPC HTTP attempt. |
| `Retry` | see below | Transient RPC retry policy. |
| `CallbackRetry` | see below | Callback retry policy. |

Retry defaults: 6 attempts, 500ms initial delay, 20s maximum delay, multiplier
2, jitter 0.2. All fields are configurable through `monitor.RetryConfig`.

Token metadata is read from the contract. If a non-standard token cannot
return `symbol()` or `decimals()`, set `TokenSymbol` and/or `TokenDecimals` in
`ChainConfig` to skip those calls.

`ChainConfig.BlockRange` and `ChainConfig.MaxBlockRange` override the global
`eth_getLogs` range for one chain. Use them when a provider caps the query by
block span (for example Chainstack Developer's 100-block limit); otherwise the
global range applies. The adaptive growth and shrink bounds stay per chain, so
one restrictive provider does not force smaller batches on the others.

To eliminate per-block timestamp headers on providers such as Polygon/Arbitrum
that omit `blockTimestamp`, override the mode for those chains:

```go
cfg.Chains[1].TimestampMode = monitor.TimestampNone // event.Timestamp may be zero
```

## RPC rate limiting and Infura credits

The limiter has three independent dimensions:

- `RequestsPerSecond` + `RequestBurst` — request count.
- `CreditsPerSecond` + `CreditWindow` + `CreditSafetyFactor` — provider credits,
  weighted per JSON-RPC method using `CreditCosts` and `DefaultCreditCost`.
- `MinRequestInterval` — minimum spacing between consecutive requests for the
  provider, shared by every chain that uses the same API key. This staggers
  chains so their requests do not land in the same instant and trip a
  per-second 429.

Credits are enforced with a **strict rolling window**, not a large token bucket.
For a 500 credit/second allowance and the default 0.8 safety factor, the SDK
allows at most 400 credits in any one-second window and also smooths requests at
that effective rate. This leaves 20% headroom for provider accounting and
avoids the burst pattern (500 credits immediately, then another 500 over the
next second) that can produce HTTP 429. If a provider documents a different
window, set `CreditWindow`.

All three dimensions are optional. A single `ProviderConfig` is shared by every
chain whose `ChainConfig.Provider` names it, so concurrent chains cannot
accidentally exceed one API key's budget. The SDK does **not** hard-code any
provider quota or credit table.

### Infura costs used in the examples

According to Infura's [credit cost table](https://docs.infura.io/get-started/pricing/credit-cost)
and [pricing page](https://docs.infura.io/get-started/pricing) consulted on
2026-11-29:

| Method | Credits |
|---|---:|
| `eth_chainId` | 5 |
| `eth_blockNumber` | 80 |
| `eth_getBlockByNumber` | 80 |
| `eth_call` | 80 |
| `eth_getLogs` | 255 |

Infura Free is **500 credits/second** and 3,000,000 credits/day at that time.
Verify the current values for your plan; they are configuration, not SDK
constants. A typical scan cycle per chain now costs approximately
`80 (blockNumber) + 255 (getLogs) + 80 (reorg check) = 415` credits, plus one
`eth_getLogs` per extra chunk. The target block hash is taken from the
`eth_getLogs` response instead of a separate header request. Previously, each
block with logs also triggered an 80-credit timestamp header; v0.1.4 removes
that cost on Infura Ethereum and Tron by reading the `blockTimestamp` returned
by `eth_getLogs`. Infura Polygon/Arbitrum omit that field, so use
`TimestampMode: none` if timestamps are not required.

`CreditBurst` is retained for backward compatibility and is validated, but the
rolling window and smoothing determine actual scheduling. New code should set
`CreditWindow` and `CreditSafetyFactor` instead.

| Provider field | Default | Meaning |
|---|---|---|
| `CreditWindow` | `1s` | Rolling accounting window. |
| `CreditSafetyFactor` | `0.8` | Fraction of the provider allowance the SDK may use. |
| `RequestBurst` | `1` | Request-count burst; independent of credits. |
| `MinRequestInterval` | `0` (disabled) | Minimum spacing between consecutive requests; staggers chains sharing one API key. |

### Measuring credits in real time

`Monitor.LimiterStats()` returns a snapshot per provider with:

- current rolling-window credits and limit;
- breakdown by chain ID and JSON-RPC method;
- cumulative credits and requests;
- limiter wait count/time;
- the last 429 chain, method, and local window usage at the time.

The diagnostics program at
[`cmd/credits-test`](cmd/credits-test/main.go) prints this live, consumes
`Errors()`, and explains whether a 429 happened while the local window was
saturated or while local usage was still below the configured limit:

```bash
export INFURA_API_KEY=...
go run ./cmd/credits-test -poll 10s -duration 2m
```

See [Credits test program](#credits-test-program) for details.

### Credits test program

[`cmd/credits-test`](cmd/credits-test/main.go) runs the real SDK against
Ethereum, Polygon, and/or Arbitrum in a Bubble Tea terminal UI. It includes a
live **token bucket** visual, a credit meter, per-chain/per-method breakdowns,
formatted SDK logs, and a 429 diagnosis panel:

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

Run it with an API key and polling interval:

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

Use `-timestamp-mode none` to measure the log-only cost on Polygon/Arbitrum:

```bash
go run ./cmd/credits-test -timestamp-mode none -poll 10s -duration 2m
```

The bucket refreshes at the `-window` interval. `q`, `Esc`, or `Ctrl+C` quits,
and `r` forces an immediate refresh. Use `-log-level debug` to stream every
admitted RPC request and its credit cost into the log panel. The TUI is built
with Bubble Tea and Lip Gloss. If stdout is not a terminal, the program
automatically falls back to a plain dashboard; `-plain` forces that mode.

Important for Polygon/Arbitrum: Infura returns `blockTimestamp` in
`eth_getLogs` on Ethereum, but **not** on Polygon or Arbitrum. With the default
`-timestamp-mode auto`, exact timestamps on those two chains therefore fall back
to `eth_getBlockByNumber`. Use `-timestamp-mode none` if you do not need event
timestamps and want to eliminate those header calls:

The display includes:

- current rolling-window credits and the effective limit;
- credits split by chain ID and JSON-RPC method;
- cumulative credits, requests, waits, and transfers;
- the chain/method of the most recent 429 and the local window usage at that
  moment; `RateLimitEvents` counts every 429 response, including retries;
- a diagnosis that distinguishes local overspend from a shared/key-side limit.

If a 429 happens while the local window is far below its configured limit, the
SDK is not over-spending; check whether the same API key is used by another
process, whether the Infura Dashboard sets a lower per-second key limit, or
whether the plan quota is lower than the configured 500 credits/s.

### Troubleshooting HTTP 429

A 500 credits/second allowance is a **throughput** limit, not permission to
spend 500 credits instantly. The old v0.1.0 limiter used a 500-credit burst
plus another 500 credits/s of refill; that could consume up to roughly 1,000
credits in a rolling second and produce `429 Too Many Requests` even with an
almost untouched daily quota. The current limiter uses:

- a strict rolling one-second window capped at `CreditsPerSecond ×
  CreditSafetyFactor` (400 by default);
- smooth pacing at the effective rate;
- a 255-credit maximum single request cost for the methods this SDK calls.

To diagnose a 429:

1. Run `cmd/credits-test` or call `Monitor.LimiterStats()`.
2. Read `LastRateLimitChainID`, `LastRateLimitMethod`, and
   `LastRateLimitWindowCredits`/`LastRateLimitWindowLimit`.
3. If local usage is under the limit, the SDK did not exceed its budget:
   - another process may use the same API key;
   - the Infura Dashboard may have a lower per-second key limit;
   - the plan may be lower than the configured `CreditsPerSecond`.
4. If local usage is at the limit, lower `-safety` or `-credits`. Do not rely on
   `PollInterval` alone: a single catch-up scan can fetch many timestamp blocks,
   and each `eth_getBlockByNumber` costs 80 credits.

A shorter poll interval does not bypass the limiter; it only makes the scanner
queue more work. If the provider is already rate-limiting the key, no amount of
client-side range shrinking will fix a key-side limit.

### Adaptive scan behavior

- On startup the scanner reads the latest block and starts at the current safe
  head (`latest - confirmations + 1`). It does not backfill stopped periods.
- Each cycle fetches the head once, computes the safe head, and scans only
  blocks after the in-memory cursor.
- `eth_getLogs` is called once per chunk for the contract and the Transfer
  topic. Addresses are never placed in `topics[1]` or `topics[2]`.
- Range-too-large, too-many-results, and `-32005` query-timeout errors halve the
  range and retry the same chunk; they are never retried unchanged.
- HTTP 429 and JSON-RPC rate-limit messages trigger exponential backoff; they do
  **not** shrink the block range.
- Provider log timestamps (`blockTimestamp`) are used when available. Infura
  supplies it on Ethereum, and Tron does too, so those chains avoid per-block
  header requests. Infura omits it on Polygon and Arbitrum; `auto` falls back
  to `eth_getBlockByNumber` there. `TimestampMode: block` always fetches
  headers; `TimestampMode: none` avoids the fallback and leaves `Timestamp`
  zero when the provider has no log timestamp.
- Log block hashes double as reorg anchors, so the cursor advances to the
  highest block that returned logs. `eth_getBlockByNumber` is therefore used
  only for the reorg check (one call per poll); a target header is fetched only
  when the unverified tail after the last log block exceeds one chunk, which
  keeps quiet ranges from being re-read as growing multi-chunk queries.
- Successful low-volume chunks grow the range up to `MaxBlockRange`.

### Why not use eth_getFilterLogs?

`eth_getFilterLogs` cannot replace `eth_getBlockByNumber`:

- A filter is stateful: you must create it with `eth_newFilter`, keep the filter
  ID, and handle expiry/restart. This conflicts with the SDK's stateless
  in-memory cursor and multi-chain restart behavior.
- Filter APIs return the same logs, not block timestamps. You would still need
  block headers for `Timestamp`.
- Filter support and semantics vary by provider; Tron JSON-RPC compatibility is
  not guaranteed across providers.
- `eth_getFilterChanges` can be cheaper per poll, but it introduces a stateful
  subscription lifecycle and does not remove the timestamp requirement.

The chosen design is therefore: **stateless `eth_getLogs` + provider
`blockTimestamp` + log-hash reorg anchors with one reorg-check call per poll.**
`eth_getBlockByNumber` remains necessary only for cursor hashes, reorg
verification, and fallback timestamps.

## Confirmations and chain reorganizations

Definitions:

- `Confirmations = latestBlock - BlockNumber + 1` (the event block counts as the
  first confirmation).
- Safe head = `latestBlock - requiredConfirmations + 1`.
- The scanner only asks for logs up to the safe head, so a normal event is
  delivered only when it already has at least the configured depth.
- `StatusConfirmed` is therefore never assigned to an event below the required
  depth. `StatusPending` is a defensive status if a provider/head race produces
  fewer confirmations.

Reorg handling:

- The scanner remembers the canonical hash of its cursor block.
- Every cycle it checks that hash. A mismatch means a reorg reached the cursor.
- It walks back within `ReorgDepth` to find a cached canonical hash, emits
  `ReorgEvent` through `OnReorg`, resets the cursor, and rescans the canonical
  range.
- `ForkBlock` is conservative. If no cached hash is found inside the window,
  the scanner reports the oldest possible fork and rescans from there.
- Already-delivered events from the old chain cannot be retracted. Callers must
  use the reorg notification plus idempotency key to reconcile them.
- If an `OnReorg` callback is configured and keeps failing, the cursor is not
  advanced over the unreported reorg; the next cycle retries the notification.

`StatusConfirmed` is **not** a promise of finality. It means the configured
depth was reached at scan time. Deep reorgs are still possible in principle.

## Delivery guarantees and reliability boundaries

- Delivery is **at least once**. Duplicates are allowed and expected after a
  callback failure or reorg. Use `ChainID + TxHash + LogIndex` for idempotency.
- Within one chain, events are delivered in `eth_getLogs` order and callbacks
  run sequentially. Different chains run concurrently; a slow callback on one
  chain does not block the others.
- The cursor advances to the highest block that returned logs, only after every
  chunk up to the safe target has been fetched and every matching event has
  been successfully handled (or skipped as malformed with a diagnostic). Blocks
  after the last log block are re-scanned on the next poll, so a reorg cannot
  hide a transfer there.
- A failed callback is retried according to `CallbackRetry`. If all attempts
  fail, the cursor stays where it was; the next poll retries the same range and
  may redeliver earlier events in that range. Nothing is silently dropped while
  the process is alive.
- The cursor is **in memory only**. On restart, the SDK starts at the then
  current safe head and does not replay the downtime window. A crash can lose
  events between the last committed cursor and the new safe head. This SDK does
  not claim crash-safe, exactly-once delivery.
- If a process is killed mid-callback, the event may or may not have reached
  your business logic; idempotency is required.
- Malformed logs that match the contract/topic but cannot be decoded are logged
  and skipped rather than wedging the scanner forever. They are also reported
  on `Errors()` when a Monitor is used.

`Monitor.Errors()` is a buffered, non-blocking diagnostic channel. It is closed
after `Wait` returns. Configure `Logger` to receive the same diagnostics through
structured logging.

## Error handling

`Start` returns configuration, connection, chain-ID, and token-metadata errors.
A chain-ID mismatch wraps `monitor.ErrChainIDMismatch`; an unreadable token
metadata call wraps `monitor.ErrTokenMetadata`.

At runtime, each scan loop logs and reports errors and continues on the next
cycle. Public error helpers:

- `rpc.KindOf(err)` returns `rate_limited`, `timeout`, `connection`,
  `range_too_large`, `unavailable`, `invalid_argument`, `canceled`, or
  `unknown`.
- `rpc.IsRetryable(err)`, `rpc.IsRateLimited(err)`,
  `rpc.IsRangeTooLarge(err)`.
- `errors.Is(err, rpc.ErrRateLimited)`, and the other sentinel errors.

RPC endpoint URLs are redacted from error messages and logs because they often
contain API keys.

## Logging

`monitor.Logger` is a small `Debug/Info/Warn/Error` interface. The SDK never
prints business logs directly. Without a logger, diagnostics are discarded.
Use `monitor.NewSlogLogger(*slog.Logger)` to adapt the standard library's
structured logger. A logger must be safe for concurrent use.

## Examples

- [`examples/basic`](examples/basic/main.go) — one chain, signal handling,
  retries, bounded lifecycle.
- [`examples/multichain`](examples/multichain/main.go) — Ethereum + Polygon +
  Arbitrum with one shared Infura credit budget.
- [`examples/tron`](examples/tron/main.go) — Tron Mainnet USDT via a Tron
  Ethereum-compatible `/jsonrpc` endpoint.
- [`cmd/credits-test`](cmd/credits-test/main.go) — live credit usage and 429
  diagnosis with a configurable API key and poll interval.

Run them with the required endpoint in the environment:

```bash
export INFURA_API_KEY=your_key_here
go run ./examples/basic
go run ./examples/multichain

export TRON_RPC_URL=https://your-tron-jsonrpc-provider/jsonrpc
go run ./examples/tron
```

Never commit API keys or private RPC URLs. The repository does not contain any.

## Testing

```bash
go test ./...
go test -race ./...
go vet ./...
go build ./...
```

All tests run against a deterministic in-memory JSON-RPC server. A paid RPC
provider is not required. The suite covers:

- Transfer log decoding and amount formatting (including 2^256-1 and
  non-6-decimal tokens);
- chain presets and configuration validation, including Tron Base58 addresses;
- Tron address round-trip conversion and bad-checksum rejection;
- multi-chain concurrent scanning and shared provider limiters;
- strict rolling-window credit accounting and the old-burst regression;
- HTTP 429, JSON-RPC `-32005`, timeouts, 5xx, invalid-parameter and
  too-many-results classification/retry behavior;
- 429 local-window snapshots and per-chain/per-method diagnostics;
- callback success, failure, retry, and cursor preservation;
- reorg detection, notification, conservative reset, and rescan;
- adaptive range shrink/grow;
- full mocked-RPC flows through the public API.

## Project layout

```
.
├── chain/              verified chain and USDT metadata
├── parser/             Transfer log decoding and exact amount formatting
├── rpc/                JSON-RPC client, classification, retry, limiters
├── internal/testrpc/   deterministic fake JSON-RPC server for tests
├── examples/           runnable integrations
├── cmd/credits-test/   live credit/429 diagnostics tool
├── cmd/gateway/        websocket subscription gateway and example config
├── tests/              black-box public API integration test
├── monitor.go          public lifecycle and multi-chain orchestration
├── scanner.go          per-chain scan loop, confirmations, reorg
├── types.go            public event/handler types
├── config.go           configuration and defaults
├── errors.go           public error types
└── logger.go           Logger interface and slog adapter
```

The root package is the SDK entry point. `chain`, `parser`, and `rpc` are
independently usable where helpful; `internal` is not public API.

## License

MIT — see [LICENSE](LICENSE).
