# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `cmd/gateway`: a standalone WebSocket gateway that scans the configured
  contracts through Infura, Chainstack, or any Ethereum-compatible JSON-RPC
  endpoint and pushes decoded transfers to subscribers. Subscriptions support
  optional chain, contract, address, direction, and minimum-amount filters, plus
  reorg notices, `/healthz`, and `/stats`. The WebSocket API has no
  authentication in this version and defaults to `127.0.0.1:8787`.
- `rpc.ProviderConfig.MinRequestInterval` paces consecutive requests for one
  provider, so chains that share an API key are staggered instead of issuing
  requests in the same instant and tripping per-second 429 limits.
  `Monitor.LimiterStats()` now reports `MinRequestInterval`, `PacedWaits`,
  `TotalPaceWait`, and `LastPaceWait`.
- `ChainConfig.BlockRange` and `ChainConfig.MaxBlockRange` override the global
  `eth_getLogs` range for one chain, so a provider with a hard block-span cap
  (such as Chainstack Developer's 100-block limit) does not force smaller
  batches on every other chain.

### Changed

- Gateway defaults now target low-credit operation and larger single requests:
  `pollInterval` 3m, `blockRange` 2000, `maxBlockRange` 10000,
  `growThreshold` 5000, `shrinkThreshold` 10000, `staggerDelay` 1s.
  `timestampMode` defaults to `auto` on Ethereum and Tron and to `none` on other
  chains, so providers without log timestamps no longer trigger one header
  request per block containing logs. A chain entry can override
  `timestampMode`, `blockRange`, and `maxBlockRange`.
- The gateway websocket send buffer is larger, so an unfiltered all-chain
  subscriber can drain the burst produced by a 3-minute scan cycle without
  dropping events.

## [0.1.6] - 2026-12-05

### Changed

- `eth_getLogs` `-32005` query timeouts and result overflow are now classified
  as range errors, so the scanner shrinks the block range instead of retrying
  the same request up to six times.
- `BlockRange` and `MaxBlockRange` now default to 1000 blocks, so a 3-minute
  window on fast chains such as Arbitrum fits in one `eth_getLogs` call.
- The scanner uses the block hashes included in `eth_getLogs` as reorg anchors
  and no longer requests the target header on every poll. The cursor advances to
  the highest block that returned logs; trailing blocks are re-scanned on the
  next poll so a reorg cannot hide a transfer there. A target header is fetched
  only when a cycle spans at least one full chunk.
- Reorg detection binary-searches cached log block hashes instead of walking
  back one block per request.

### Fixed

- Rate-limit messages such as `Too Many Requests` are matched before the
  generic range heuristics, so they still back off instead of shrinking the
  range. `-32005` without a rate-limit message is treated as a range
  constraint.

### Docs

- Updated the documented credit cost per cycle (415 instead of 495), the
  defaults, and the adaptive scan behavior in both READMEs.

## [0.1.5] - 2026-11-30

### Added

- Per-chain `TimestampMode` override (`ChainConfig.TimestampMode`).
- `-timestamp-mode auto|block|none` in `cmd/credits-test`.
- A startup warning when auto mode is used on Polygon/Arbitrum, where Infura's
  `eth_getLogs` responses do not include `blockTimestamp`.

### Docs

- Clarified that the v0.1.4 `blockTimestamp` optimization applies to Ethereum
  and Tron, but Infura omits the field on Polygon and Arbitrum. On those chains,
  `auto` falls back to header timestamps; use `TimestampNone` to eliminate them.

## [0.1.4] - 2026-11-30

### Fixed

- Reduced `eth_getBlockByNumber` usage that consumed Infura/Tron credits.
  `eth_getLogs` responses from both providers include a `blockTimestamp` field;
  the scanner now decodes and uses it instead of fetching a header for every
  block containing logs.
- `eth_getBlockByNumber` is now limited to one target-header call and one
  cursor-reorg check per poll, plus a fallback timestamp lookup only when the
  provider omits `blockTimestamp`.

### Added

- `Config.TimestampMode` (`auto`, `block`, `none`) to control the
  timestamp/header tradeoff.
- `rpc.Log` with optional provider `blockTimestamp` decoding.
- Tests proving log-timestamp mode avoids per-block header calls and that
  `block`/`none` modes behave as documented.

### Docs

- Explained what `eth_getBlockByNumber` is used for and why
  `eth_getFilterLogs` is not a replacement.

## [0.1.3] - 2026-11-30

### Added

- Tron Mainnet support through Tron's Ethereum-compatible `/jsonrpc` API.
- `chain.Tron()` metadata for the canonical USDT TRC-20 contract.
- Base58Check address support in `ChainConfig.TokenAddress` for Tron.
- `chain.TronAddressFromHex` / `chain.TronAddressToHex` conversion helpers with
  checksum validation.
- `examples/tron` runnable integration.
- Documentation and tests for Tron chain ID, contract address, event scanning,
  and Base58 conversion.

### Changed

- `chain.Info` now includes `USDTBase58` for Tron while retaining the 20-byte
  `USDT` address used by the JSON-RPC scanner.

## [0.1.2] - 2026-11-30

### Added

- Bubble Tea + Lip Gloss terminal UI for `cmd/credits-test`.
- Animated token-bucket visualization refreshed at the configured
  `-window` interval.
- Live credit meter, per-chain/per-method breakdowns, transfer counter,
  429 panel, and formatted SDK log stream.
- TUI keys: `q`/`Esc`/`Ctrl+C` to quit, `r` to refresh.
- Plain-dashboard fallback for non-TTY output and `-plain`.

## [0.1.1] - 2026-11-30

### Fixed

- Replaced the bursty credit token bucket with a strict rolling-window limiter.
  The previous 500-credit burst could spend a full second's allowance instantly
  and then refill during the same wall-clock second, causing unexpected
  provider HTTP 429 responses even when the daily quota was far from exhausted.
- Added a default 20% credit safety margin (`CreditSafetyFactor: 0.8`) and
  smooth request pacing at the effective credit rate.
- Added exact per-chain/per-method credit accounting and the most recent 429
  snapshot to limiter diagnostics.

### Added

- `CreditWindow` and `CreditSafetyFactor` provider settings.
- `Monitor.LimiterStats()` with rolling-window, total, wait, and rate-limit
  diagnostics.
- `cmd/credits-test`, a live diagnostics program that accepts an API key and
  polling interval and distinguishes local credit overspend from key-side or
  shared-key 429s.
- Documentation explaining why a token-bucket burst is unsafe for Infura's
  credits-per-second limit.

## [0.1.0] - 2026-11-29

### Added

- Initial public SDK.
- Multi-chain USDT `Transfer` event scanning through `eth_getLogs`.
- Ethereum, Polygon, and Arbitrum chain presets with verified contract
  addresses.
- Exact `math/big` amount handling and on-chain `symbol()` / `decimals()`
  discovery with overrides.
- Confirmation-depth scanning, block-hash reorg detection, reorg callback, and
  conservative cursor rollback.
- At-least-once callback delivery with configurable retries.
- Adaptive block ranges that shrink on result-size errors and grow on
  low-volume chunks.
- HTTP 429, JSON-RPC `-32005`, timeout, connection, 5xx, invalid-argument, and
  range-too-large classification.
- Provider-scoped request and credit limiters shared across chains.
- Configurable structured logging, error channel, and endpoint redaction.
- English and Chinese documentation, runnable examples, CI, issue templates,
  and pull request template.

[Unreleased]: https://github.com/xyjlk/go-usdt-monitor/compare/v0.1.6...HEAD
[0.1.6]: https://github.com/xyjlk/go-usdt-monitor/compare/v0.1.5...v0.1.6
[0.1.5]: https://github.com/xyjlk/go-usdt-monitor/compare/v0.1.4...v0.1.5
[0.1.4]: https://github.com/xyjlk/go-usdt-monitor/compare/v0.1.3...v0.1.4
[0.1.3]: https://github.com/xyjlk/go-usdt-monitor/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/xyjlk/go-usdt-monitor/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/xyjlk/go-usdt-monitor/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/xyjlk/go-usdt-monitor/releases/tag/v0.1.0
