package chain

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestKnownChains(t *testing.T) {
	tests := []struct {
		name     string
		info     Info
		chainID  uint64
		usdt     string
		symbol   string
		decimals uint8
	}{
		{
			name:     "Ethereum",
			info:     Ethereum(),
			chainID:  1,
			usdt:     "0xdAC17F958D2ee523a2206206994597C13D831ec7",
			symbol:   "USDT",
			decimals: 6,
		},
		{
			name:     "Polygon",
			info:     Polygon(),
			chainID:  137,
			usdt:     "0xc2132D05D31c914a87C6611C10748AEb04B58e8F",
			symbol:   "USDT0",
			decimals: 6,
		},
		{
			name:     "Arbitrum",
			info:     Arbitrum(),
			chainID:  42161,
			usdt:     "0xFd086bC7CD5C481DCC9C85ebE478A1C0b69FCbb9",
			symbol:   "USD₮0",
			decimals: 6,
		},
		{
			name:     "Tron",
			info:     Tron(),
			chainID:  TronChainID,
			usdt:     "0xa614f803b6fd780986a42c78ec9c7f77e6ded13c",
			symbol:   "USDT",
			decimals: 6,
		},
	}

	seen := make(map[uint64]bool)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.info.ChainID != tt.chainID {
				t.Errorf("ChainID = %d, want %d", tt.info.ChainID, tt.chainID)
			}
			if tt.info.Name != tt.name {
				t.Errorf("Name = %q, want %q", tt.info.Name, tt.name)
			}
			if tt.info.USDT != common.HexToAddress(tt.usdt) {
				t.Errorf("USDT = %s, want %s", tt.info.USDT, tt.usdt)
			}
			if !common.IsHexAddress(tt.info.USDT.Hex()) || tt.info.USDT == (common.Address{}) {
				t.Errorf("USDT address is not a usable non-zero address: %s", tt.info.USDT)
			}
			if tt.info.Symbol != tt.symbol {
				t.Errorf("Symbol = %q, want %q", tt.info.Symbol, tt.symbol)
			}
			if tt.info.Decimals != tt.decimals {
				t.Errorf("Decimals = %d, want %d", tt.info.Decimals, tt.decimals)
			}
			if tt.name == "Tron" && tt.info.USDTBase58 != "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t" {
				t.Errorf("USDTBase58 = %q", tt.info.USDTBase58)
			}
			if seen[tt.info.ChainID] {
				t.Errorf("duplicate chain ID %d", tt.info.ChainID)
			}
			seen[tt.info.ChainID] = true
		})
	}
}

func TestLookup(t *testing.T) {
	for _, info := range All() {
		got, ok := Lookup(info.ChainID)
		if !ok {
			t.Fatalf("Lookup(%d) not found", info.ChainID)
		}
		if got != info {
			t.Errorf("Lookup(%d) = %+v, want %+v", info.ChainID, got, info)
		}
	}

	if _, ok := Lookup(999999); ok {
		t.Fatal("Lookup(999999) unexpectedly found")
	}
}

func TestAllReturnsCopy(t *testing.T) {
	all := All()
	if len(all) != 4 {
		t.Fatalf("len(All()) = %d, want 4", len(all))
	}
	all[0].USDT = common.Address{}
	again := All()
	if again[0].USDT == (common.Address{}) {
		t.Fatal("All() exposed mutable package state")
	}
}

func TestTronAddressRoundTrip(t *testing.T) {
	base58Address := "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"
	hexAddress := common.HexToAddress("0xa614f803b6fd780986a42c78ec9c7f77e6ded13c")

	decoded, err := TronAddressToHex(base58Address)
	if err != nil {
		t.Fatalf("TronAddressToHex() error = %v", err)
	}
	if decoded != hexAddress {
		t.Fatalf("decoded = %s, want %s", decoded, hexAddress)
	}
	encoded := TronAddressFromHex(hexAddress)
	if encoded != base58Address {
		t.Fatalf("TronAddressFromHex() = %s, want %s", encoded, base58Address)
	}
	if got := TronAddressFromHex(Tron().USDT); got != Tron().USDTBase58 {
		t.Fatalf("Tron preset address mismatch: %s vs %s", got, Tron().USDTBase58)
	}
}

func TestParseTokenAddress(t *testing.T) {
	hexAddress := common.HexToAddress("0xa614f803b6fd780986a42c78ec9c7f77e6ded13c")
	got, err := ParseTokenAddress(TronChainID, "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t")
	if err != nil || got != hexAddress {
		t.Fatalf("ParseTokenAddress(tron base58) = %s, %v", got, err)
	}
	got, err = ParseTokenAddress(1, hexAddress.Hex())
	if err != nil || got != hexAddress {
		t.Fatalf("ParseTokenAddress(hex) = %s, %v", got, err)
	}
	if _, err := ParseTokenAddress(1, "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"); err == nil {
		t.Fatal("ParseTokenAddress accepted a Tron address on Ethereum")
	}
}

func TestTronAddressRejectsBadChecksum(t *testing.T) {
	if _, err := TronAddressToHex("TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6u"); err == nil {
		t.Fatal("TronAddressToHex accepted a bad checksum")
	}
}
