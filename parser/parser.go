// Package parser decodes ERC-20 Transfer event logs into typed transfer data.
//
// The parser is intentionally independent from the monitor's scan loop so it
// can be reused and tested on its own.
package parser

import (
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// TransferTopic is the keccak256 signature of Transfer(address,address,uint256).
var TransferTopic = crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)"))

// ErrInvalidLog is returned when a log is not a well-formed ERC-20 Transfer
// event.
var ErrInvalidLog = errors.New("parser: invalid ERC-20 Transfer log")

// Transfer is the decoded payload of an ERC-20 Transfer event.
type Transfer struct {
	From      common.Address // Sender.
	To        common.Address // Recipient.
	RawAmount *big.Int       // Exact base-unit amount.
}

// ParseLog validates and decodes an ERC-20 Transfer log.
//
// A valid log must have exactly three topics: the Transfer signature, the
// sender and the recipient. Its data must be exactly one 32-byte word holding
// the unsigned integer amount. Zero addresses are accepted because mints and
// burns are also Transfer events.
func ParseLog(log types.Log) (Transfer, error) {
	if len(log.Topics) != 3 {
		return Transfer{}, fmt.Errorf("%w: got %d topics, want 3", ErrInvalidLog, len(log.Topics))
	}
	if log.Topics[0] != TransferTopic {
		return Transfer{}, fmt.Errorf("%w: unexpected topic[0] %s", ErrInvalidLog, log.Topics[0])
	}
	if len(log.Data) != 32 {
		return Transfer{}, fmt.Errorf("%w: got %d data bytes, want 32", ErrInvalidLog, len(log.Data))
	}

	// Copy the bytes so the result does not alias the RPC decoder's buffer.
	amount := new(big.Int).SetBytes(log.Data)
	return Transfer{
		From:      common.BytesToAddress(log.Topics[1].Bytes()),
		To:        common.BytesToAddress(log.Topics[2].Bytes()),
		RawAmount: amount,
	}, nil
}

// FormatAmount converts an integer base-unit amount into an exact decimal
// string. It never uses floating point arithmetic. Trailing fractional zeros
// are removed, so 1_500_000 with 6 decimals becomes "1.5".
//
// A nil amount is treated as zero.
func FormatAmount(raw *big.Int, decimals uint8) string {
	if raw == nil || raw.Sign() == 0 {
		return "0"
	}

	negative := raw.Sign() < 0
	absolute := new(big.Int).Abs(raw)
	digits := absolute.String()

	if decimals > 0 {
		if len(digits) <= int(decimals) {
			digits = strings.Repeat("0", int(decimals)-len(digits)+1) + digits
		}
		split := len(digits) - int(decimals)
		integerPart := digits[:split]
		fractionPart := strings.TrimRight(digits[split:], "0")
		if fractionPart != "" {
			digits = integerPart + "." + fractionPart
		} else {
			digits = integerPart
		}
	}

	if negative {
		return "-" + digits
	}
	return digits
}
