package chain

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
)

// TronChainID is the value returned by eth_chainId on Tron Mainnet.
const TronChainID uint64 = 728126428

const tronAddressPrefix byte = 0x41

const base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

// ErrInvalidTronAddress is returned for malformed Base58Check Tron addresses.
var ErrInvalidTronAddress = errors.New("chain: invalid Tron address")

// TronAddressFromHex converts a 20-byte address into the canonical Tron
// Base58Check representation, for example the USDT contract address.
func TronAddressFromHex(address common.Address) string {
	payload := make([]byte, 21)
	payload[0] = tronAddressPrefix
	copy(payload[1:], address.Bytes())
	checksum := doubleSHA256(payload)
	return base58Encode(append(payload, checksum[:4]...))
}

// TronAddressToHex decodes a Base58Check Tron address into its 20-byte form,
// suitable for Tron's Ethereum-compatible JSON-RPC API.
func TronAddressToHex(address string) (common.Address, error) {
	decoded, err := base58Decode(address)
	if err != nil {
		return common.Address{}, fmt.Errorf("%w: %v", ErrInvalidTronAddress, err)
	}
	if len(decoded) != 25 {
		return common.Address{}, fmt.Errorf("%w: decoded length %d, want 25", ErrInvalidTronAddress, len(decoded))
	}
	if decoded[0] != tronAddressPrefix {
		return common.Address{}, fmt.Errorf("%w: prefix 0x%02x, want 0x41", ErrInvalidTronAddress, decoded[0])
	}
	want := doubleSHA256(decoded[:21])
	if !bytes.Equal(decoded[21:], want[:4]) {
		return common.Address{}, fmt.Errorf("%w: checksum mismatch", ErrInvalidTronAddress)
	}
	return common.BytesToAddress(decoded[1:21]), nil
}

// ParseTokenAddress accepts a hex address on any chain, and additionally
// accepts a Base58Check Tron address when chainID is TronChainID.
func ParseTokenAddress(chainID uint64, value string) (common.Address, error) {
	if common.IsHexAddress(value) {
		return common.HexToAddress(value), nil
	}
	if chainID == TronChainID {
		return TronAddressToHex(value)
	}
	return common.Address{}, fmt.Errorf("chain: %q is not a valid hex token address", value)
}

func doubleSHA256(value []byte) [32]byte {
	first := sha256.Sum256(value)
	return sha256.Sum256(first[:])
}

func base58Encode(value []byte) string {
	zeros := 0
	for zeros < len(value) && value[zeros] == 0 {
		zeros++
	}
	number := new(big.Int).SetBytes(value)
	base := big.NewInt(58)
	mod := new(big.Int)
	encoded := make([]byte, 0, len(value)*2)
	for number.Sign() > 0 {
		number.DivMod(number, base, mod)
		encoded = append(encoded, base58Alphabet[mod.Int64()])
	}
	for i := 0; i < zeros; i++ {
		encoded = append(encoded, '1')
	}
	for left, right := 0, len(encoded)-1; left < right; left, right = left+1, right-1 {
		encoded[left], encoded[right] = encoded[right], encoded[left]
	}
	return string(encoded)
}

func base58Decode(value string) ([]byte, error) {
	zeros := 0
	for zeros < len(value) && value[zeros] == '1' {
		zeros++
	}
	number := big.NewInt(0)
	base := big.NewInt(58)
	for i := 0; i < len(value); i++ {
		index := strings.IndexByte(base58Alphabet, value[i])
		if index < 0 {
			return nil, fmt.Errorf("invalid base58 character %q", value[i])
		}
		number.Mul(number, base)
		number.Add(number, big.NewInt(int64(index)))
	}
	decoded := number.Bytes()
	out := make([]byte, zeros+len(decoded))
	copy(out[zeros:], decoded)
	return out, nil
}
