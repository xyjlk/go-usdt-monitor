package parser

import (
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

func transferLog(t *testing.T, from, to common.Address, amount *big.Int) types.Log {
	t.Helper()
	return types.Log{
		Address: common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"),
		Topics: []common.Hash{
			TransferTopic,
			common.BytesToHash(from.Bytes()),
			common.BytesToHash(to.Bytes()),
		},
		Data: common.LeftPadBytes(amount.Bytes(), 32),
	}
}

func TestParseLog(t *testing.T) {
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	amount := big.NewInt(1_234_567)

	got, err := ParseLog(transferLog(t, from, to, amount))
	if err != nil {
		t.Fatalf("ParseLog() error = %v", err)
	}
	if got.From != from {
		t.Errorf("From = %s, want %s", got.From, from)
	}
	if got.To != to {
		t.Errorf("To = %s, want %s", got.To, to)
	}
	if got.RawAmount.Cmp(amount) != 0 {
		t.Errorf("RawAmount = %s, want %s", got.RawAmount, amount)
	}
}

func TestParseLogAllowsZeroAddresses(t *testing.T) {
	zero := common.Address{}
	got, err := ParseLog(transferLog(t, zero, zero, big.NewInt(0)))
	if err != nil {
		t.Fatalf("ParseLog() error = %v", err)
	}
	if got.From != zero || got.To != zero || got.RawAmount.Sign() != 0 {
		t.Fatalf("unexpected transfer: %+v", got)
	}
}

func TestParseLogRejectsInvalidLogs(t *testing.T) {
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")

	tests := []struct {
		name string
		mod  func(*types.Log)
	}{
		{
			name: "wrong event signature",
			mod: func(l *types.Log) {
				l.Topics[0] = common.HexToHash("0x01")
			},
		},
		{
			name: "missing from topic",
			mod: func(l *types.Log) {
				l.Topics = l.Topics[:2]
			},
		},
		{
			name: "missing to topic",
			mod: func(l *types.Log) {
				l.Topics = l.Topics[:2]
				l.Topics[1] = common.BytesToHash(from.Bytes())
				l.Data = common.LeftPadBytes(big.NewInt(1).Bytes(), 32)
			},
		},
		{
			name: "short data",
			mod: func(l *types.Log) {
				l.Data = make([]byte, 31)
			},
		},
		{
			name: "long data",
			mod: func(l *types.Log) {
				l.Data = make([]byte, 33)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := transferLog(t, from, to, big.NewInt(1))
			tt.mod(&log)
			_, err := ParseLog(log)
			if !errors.Is(err, ErrInvalidLog) {
				t.Fatalf("ParseLog() error = %v, want ErrInvalidLog", err)
			}
		})
	}
}

func TestFormatAmount(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		decimals uint8
		want     string
	}{
		{name: "zero", raw: "0", decimals: 6, want: "0"},
		{name: "one base unit", raw: "1", decimals: 6, want: "0.000001"},
		{name: "one token", raw: "1000000", decimals: 6, want: "1"},
		{name: "fraction", raw: "1234567", decimals: 6, want: "1.234567"},
		{name: "trim trailing zeros", raw: "1500000", decimals: 6, want: "1.5"},
		{name: "trailing zero fraction", raw: "1000010", decimals: 6, want: "1.00001"},
		{name: "zero decimals", raw: "42", decimals: 0, want: "42"},
		{name: "eighteen decimals", raw: "1", decimals: 18, want: "0.000000000000000001"},
		{name: "max uint256", raw: "115792089237316195423570985008687907853269984665640564039457584007913129639935", decimals: 18, want: "115792089237316195423570985008687907853269984665640564039457.584007913129639935"},
		{name: "negative", raw: "-1234567", decimals: 6, want: "-1.234567"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, ok := new(big.Int).SetString(tt.raw, 10)
			if !ok {
				t.Fatalf("invalid test raw amount %q", tt.raw)
			}
			if got := FormatAmount(raw, tt.decimals); got != tt.want {
				t.Errorf("FormatAmount(%s, %d) = %q, want %q", tt.raw, tt.decimals, got, tt.want)
			}
		})
	}
}

func TestFormatAmountNil(t *testing.T) {
	if got := FormatAmount(nil, 6); got != "0" {
		t.Fatalf("FormatAmount(nil, 6) = %q, want 0", got)
	}
}

func TestFormatAmountIsExact(t *testing.T) {
	// 2^256-1 must be preserved exactly; using float64 here would round it.
	raw := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	got := FormatAmount(raw, 0)
	if got != raw.String() {
		t.Fatalf("FormatAmount() = %q, want exact %q", got, raw.String())
	}
	if strings.ContainsAny(got, "eE+") {
		t.Fatalf("FormatAmount() used exponent notation: %q", got)
	}
}
