// Package monitor provides a production-oriented listener for ERC-20/TRC-20
// Transfer events emitted by a configured USDT contract.
//
// The SDK intentionally does not manage recipient addresses, balances, orders,
// or business accounting. It scans all Transfer logs for one contract per
// chain and delivers decoded events to the caller. Tron is supported through
// its Ethereum-compatible /jsonrpc endpoint.
package monitor

import (
	"context"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// EventStatus describes the confirmation state of a Transfer event.
type EventStatus string

const (
	// StatusPending means the event has fewer confirmations than configured.
	// The scanner normally only queries blocks that already meet the
	// confirmation requirement, so this status is reserved for future use and
	// defensive handling.
	StatusPending EventStatus = "pending"
	// StatusConfirmed means the event block has at least the configured number
	// of confirmations at the time the event was produced.
	StatusConfirmed EventStatus = "confirmed"
	// StatusReorged is reserved for callers that persist event state. The SDK
	// does not mutate an already-delivered TransferEvent; it reports
	// replacements through ReorgHandler.
	StatusReorged EventStatus = "reorged"
)

// TransferEvent is a decoded ERC-20/TRC-20 Transfer event.
//
// Confirmations is latestBlock - BlockNumber + 1 at the time the event was
// produced. An event is marked StatusConfirmed only when Confirmations is at
// least the configured required confirmation count. From and To are 20-byte
// addresses on every chain; use chain.TronAddressFromHex for Tron Base58
// display.
type TransferEvent struct {
	ChainID      uint64         `json:"chainId"`      // EVM-compatible chain ID.
	ChainName    string         `json:"chainName"`    // Human-readable chain name.
	TokenAddress common.Address `json:"tokenAddress"` // Emitting USDT contract.
	Symbol       string         `json:"symbol"`       // On-chain symbol or override.
	Decimals     uint8          `json:"decimals"`     // Token decimals.

	From      common.Address `json:"from"`      // 20-byte sender; zero for mints.
	To        common.Address `json:"to"`        // 20-byte recipient; zero for burns.
	Amount    string         `json:"amount"`    // Exact decimal string, no floating point.
	RawAmount *big.Int       `json:"rawAmount"` // Exact base-unit integer amount.

	TxHash      common.Hash `json:"txHash"`      // Transaction hash.
	BlockNumber uint64      `json:"blockNumber"` // Block containing the log.
	BlockHash   common.Hash `json:"blockHash"`   // Block hash at scan time.
	TxIndex     uint        `json:"txIndex"`     // Transaction index in the block.
	LogIndex    uint        `json:"logIndex"`    // Log index in the block.
	Timestamp   time.Time   `json:"timestamp"`   // Block timestamp, UTC.
	Status      EventStatus `json:"status"`      // confirmed or pending.

	Confirmations uint64 `json:"confirmations"` // latest - block + 1 at scan time.
}

// ReorgEvent notifies the caller that a previously scanned block hash is no
// longer canonical. Events from the affected range may have been delivered
// already; callers should reconcile them using ChainID + TxHash + LogIndex and
// re-process the canonical events delivered after the reorg.
//
// ForkBlock is conservative: if the scanner cannot find a matching cached hash
// within ReorgDepth, it reports the oldest possible fork and rescans from
// there. The scan cursor is only set to a canonical block after this callback
// succeeds (when a callback is configured).
type ReorgEvent struct {
	ChainID       uint64         `json:"chainId"`       // EVM-compatible chain ID.
	ChainName     string         `json:"chainName"`     // Human-readable chain name.
	TokenAddress  common.Address `json:"tokenAddress"`  // Contract being scanned.
	ForkBlock     uint64         `json:"forkBlock"`     // Conservative first affected block.
	DetectedBlock uint64         `json:"detectedBlock"` // Previously scanned block whose hash changed.
	OldBlockHash  common.Hash    `json:"oldBlockHash"`  // Hash previously stored by the scanner.
	NewBlockHash  common.Hash    `json:"newBlockHash"`  // Canonical hash at detection time.
	Depth         uint64         `json:"depth"`         // DetectedBlock - ForkBlock + 1.
	DetectedAt    time.Time      `json:"detectedAt"`    // UTC detection time.
}

// TransferHandler receives every decoded Transfer event. Returning a non-nil
// error causes the SDK to retry the callback according to CallbackRetry.
//
// Handlers for different chains may run concurrently. Handlers for one chain
// are invoked sequentially. Handlers should honor ctx cancellation so that
// Stop and Wait can complete promptly.
type TransferHandler func(ctx context.Context, event TransferEvent) error

// ReorgHandler receives chain reorganization notifications. Returning a
// non-nil error causes the SDK to retry the notification. If it still fails,
// the scanner keeps its cursor at the old position and retries on the next
// poll rather than advancing over a reorg it could not report.
type ReorgHandler func(ctx context.Context, event ReorgEvent) error
