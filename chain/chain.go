// Package chain contains verified metadata for the USDT contracts supported
// by this SDK.
//
// The contract addresses below were verified against public chain
// documentation and the live contracts (symbol() and decimals()) on
// 2026-11-29 and 2026-11-30. Callers are not required to use these presets:
// every ChainConfig accepts any compatible token contract address.
package chain

import "github.com/ethereum/go-ethereum/common"

// Info describes an EVM-compatible chain and its canonical USDT ERC-20/TRC-20
// contract.
type Info struct {
	ChainID    uint64         // EVM-compatible chain ID.
	Name       string         // Human-readable chain name.
	USDT       common.Address // Canonical USDT contract as a 20-byte address.
	USDTBase58 string         // Base58 form for Tron; empty for EVM chains.
	Symbol     string         // Symbol returned by the canonical contract.
	Decimals   uint8          // Decimals returned by the canonical contract.
}

var (
	ethereum = Info{
		ChainID:  1,
		Name:     "Ethereum",
		USDT:     common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"),
		Symbol:   "USDT",
		Decimals: 6,
	}
	polygon = Info{
		ChainID:  137,
		Name:     "Polygon",
		USDT:     common.HexToAddress("0xc2132D05D31c914a87C6611C10748AEb04B58e8F"),
		Symbol:   "USDT0",
		Decimals: 6,
	}
	arbitrum = Info{
		ChainID:  42161,
		Name:     "Arbitrum",
		USDT:     common.HexToAddress("0xFd086bC7CD5C481DCC9C85ebE478A1C0b69FCbb9"),
		Symbol:   "USD₮0",
		Decimals: 6,
	}
	tron = Info{
		ChainID:    TronChainID,
		Name:       "Tron",
		USDT:       common.HexToAddress("0xa614f803b6fd780986a42c78ec9c7f77e6ded13c"),
		USDTBase58: "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		Symbol:     "USDT",
		Decimals:   6,
	}
	all = []Info{ethereum, polygon, arbitrum, tron}
)

// Ethereum returns the Ethereum Mainnet USDT metadata.
func Ethereum() Info { return ethereum }

// Polygon returns the Polygon PoS Mainnet USDT metadata.
func Polygon() Info { return polygon }

// Arbitrum returns the Arbitrum One USDT metadata.
func Arbitrum() Info { return arbitrum }

// Tron returns the Tron Mainnet USDT TRC-20 metadata. USDTBase58 contains the
// canonical Base58Check contract address; USDT contains its 20-byte hex form
// used by Tron's Ethereum-compatible JSON-RPC API.
func Tron() Info { return tron }

// Lookup returns the known chain with the given EVM-compatible chain ID.
func Lookup(chainID uint64) (Info, bool) {
	for _, info := range all {
		if info.ChainID == chainID {
			return info, true
		}
	}
	return Info{}, false
}

// All returns a copy of all built-in chain metadata.
func All() []Info {
	out := make([]Info, len(all))
	copy(out, all)
	return out
}
