package monitor

import (
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
)

// Sentinel errors returned by the SDK.
var (
	// ErrAlreadyStarted means Start was called more than once.
	ErrAlreadyStarted = errors.New("monitor: already started")
	// ErrStopped means the monitor was stopped before or during Start.
	ErrStopped = errors.New("monitor: stopped")
	// ErrNotStarted means Wait was called before Start.
	ErrNotStarted = errors.New("monitor: not started")
	// ErrNoTransferHandler means Start was called without OnTransfer.
	ErrNoTransferHandler = errors.New("monitor: transfer handler is required")
	// ErrChainIDMismatch means the configured chain ID does not match the RPC
	// endpoint.
	ErrChainIDMismatch = errors.New("monitor: chain ID mismatch")
	// ErrTokenMetadata means symbol() or decimals() could not be read and no
	// override was supplied.
	ErrTokenMetadata = errors.New("monitor: token metadata unavailable")
)

// ConfigError identifies an invalid Config field.
type ConfigError struct {
	Field string
	Err   error
}

// Error implements error.
func (e *ConfigError) Error() string {
	if e.Field == "" {
		return "monitor: invalid config: " + e.Err.Error()
	}
	return fmt.Sprintf("monitor: invalid config %s: %v", e.Field, e.Err)
}

// Unwrap returns the underlying validation error.
func (e *ConfigError) Unwrap() error { return e.Err }

// ChainError identifies a failure on one chain.
type ChainError struct {
	ChainID   uint64
	ChainName string
	Op        string
	Err       error
}

// Error implements error.
func (e *ChainError) Error() string {
	label := e.ChainName
	if label == "" {
		label = fmt.Sprintf("chain-%d", e.ChainID)
	}
	if e.Op != "" {
		return fmt.Sprintf("monitor: %s (%s): %v", label, e.Op, e.Err)
	}
	return fmt.Sprintf("monitor: %s: %v", label, e.Err)
}

// Unwrap returns the underlying error.
func (e *ChainError) Unwrap() error { return e.Err }

// CallbackError reports a handler that failed after all retry attempts.
type CallbackError struct {
	ChainID   uint64
	ChainName string
	TxHash    common.Hash
	LogIndex  uint
	Attempts  int
	Err       error
}

// Error implements error.
func (e *CallbackError) Error() string {
	return fmt.Sprintf("monitor: callback failed for chain %d tx %s log %d after %d attempts: %v",
		e.ChainID, e.TxHash, e.LogIndex, e.Attempts, e.Err)
}

// Unwrap returns the handler's error.
func (e *CallbackError) Unwrap() error { return e.Err }
