package main

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	monitor "github.com/xyjlk/go-usdt-monitor"
)

func testTransferEvent() monitor.TransferEvent {
	return monitor.TransferEvent{
		ChainID:      1,
		ChainName:    "Ethereum",
		TokenAddress: common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"),
		Symbol:       "USDT",
		Decimals:     6,
		From:         common.HexToAddress("0x1111111111111111111111111111111111111111"),
		To:           common.HexToAddress("0x2222222222222222222222222222222222222222"),
		Amount:       "1.5",
		RawAmount:    big.NewInt(1_500_000),
	}
}

func TestSubscriptionMatches(t *testing.T) {
	event := testTransferEvent()
	other := common.HexToAddress("0x3333333333333333333333333333333333333333")

	tests := []struct {
		name string
		req  clientRequest
		want bool
	}{
		{
			name: "empty subscription matches everything",
			req:  clientRequest{},
			want: true,
		},
		{
			name: "chain filter matches",
			req:  clientRequest{Chains: []uint64{1}},
			want: true,
		},
		{
			name: "chain filter rejects other chain",
			req:  clientRequest{Chains: []uint64{137}},
			want: false,
		},
		{
			name: "contract filter matches",
			req:  clientRequest{Contracts: []string{"0xdAC17F958D2ee523a2206206994597C13D831ec7"}},
			want: true,
		},
		{
			name: "contract filter rejects other contract",
			req:  clientRequest{Contracts: []string{other.Hex()}},
			want: false,
		},
		{
			name: "any direction matches sender",
			req:  clientRequest{Addresses: []string{event.From.Hex()}},
			want: true,
		},
		{
			name: "any direction matches recipient",
			req:  clientRequest{Addresses: []string{event.To.Hex()}},
			want: true,
		},
		{
			name: "any direction rejects unrelated address",
			req:  clientRequest{Addresses: []string{other.Hex()}},
			want: false,
		},
		{
			name: "in direction matches recipient",
			req:  clientRequest{Addresses: []string{event.To.Hex()}, Direction: "in"},
			want: true,
		},
		{
			name: "in direction rejects sender",
			req:  clientRequest{Addresses: []string{event.From.Hex()}, Direction: "in"},
			want: false,
		},
		{
			name: "out direction matches sender",
			req:  clientRequest{Addresses: []string{event.From.Hex()}, Direction: "out"},
			want: true,
		},
		{
			name: "out direction rejects recipient",
			req:  clientRequest{Addresses: []string{event.To.Hex()}, Direction: "out"},
			want: false,
		},
		{
			name: "min amount equal",
			req:  clientRequest{MinAmount: "1.5"},
			want: true,
		},
		{
			name: "min amount below",
			req:  clientRequest{MinAmount: "0.000001"},
			want: true,
		},
		{
			name: "min amount above",
			req:  clientRequest{MinAmount: "1.500001"},
			want: false,
		},
		{
			name: "combined filters",
			req:  clientRequest{Chains: []uint64{1}, Addresses: []string{event.To.Hex()}, Direction: "in", MinAmount: "1"},
			want: true,
		},
		{
			name: "combined filters reject on chain",
			req:  clientRequest{Chains: []uint64{42161}, Addresses: []string{event.To.Hex()}, Direction: "in"},
			want: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sub, err := newSubscription(test.req)
			if err != nil {
				t.Fatalf("newSubscription() error = %v", err)
			}
			if got := sub.matches(event); got != test.want {
				t.Fatalf("matches() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestSubscriptionMatchesReorg(t *testing.T) {
	event := monitor.ReorgEvent{
		ChainID:      1,
		TokenAddress: common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"),
	}
	sub, err := newSubscription(clientRequest{Chains: []uint64{1}})
	if err != nil {
		t.Fatal(err)
	}
	if !sub.matchesReorg(event) {
		t.Fatal("matchesReorg() = false, want true")
	}
	other, err := newSubscription(clientRequest{Chains: []uint64{137}})
	if err != nil {
		t.Fatal(err)
	}
	if other.matchesReorg(event) {
		t.Fatal("matchesReorg() = true for other chain, want false")
	}
}

func TestNewSubscriptionValidation(t *testing.T) {
	tests := []struct {
		name    string
		req     clientRequest
		wantErr string
	}{
		{
			name:    "invalid contract",
			req:     clientRequest{Contracts: []string{"not-an-address"}},
			wantErr: "invalid contract",
		},
		{
			name:    "invalid address",
			req:     clientRequest{Addresses: []string{"0x1234"}},
			wantErr: "invalid address",
		},
		{
			name:    "zero chain id",
			req:     clientRequest{Chains: []uint64{0}},
			wantErr: "non-zero",
		},
		{
			name:    "direction without addresses",
			req:     clientRequest{Direction: "in"},
			wantErr: "requires at least one address",
		},
		{
			name:    "invalid direction",
			req:     clientRequest{Direction: "sideways"},
			wantErr: "direction must be",
		},
		{
			name:    "invalid amount",
			req:     clientRequest{MinAmount: "ten"},
			wantErr: "not a decimal",
		},
		{
			name:    "negative amount",
			req:     clientRequest{MinAmount: "-1"},
			wantErr: "not be negative",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := newSubscription(test.req)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("newSubscription() error = %v, want substring %q", err, test.wantErr)
			}
		})
	}
}
