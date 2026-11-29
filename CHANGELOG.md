# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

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

[Unreleased]: https://github.com/xyjlk/go-usdt-monitor/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/xyjlk/go-usdt-monitor/releases/tag/v0.1.0
