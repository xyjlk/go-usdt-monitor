package main

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	monitor "github.com/xyjlk/go-usdt-monitor"
)

// subscription is a compiled set of transfer filters. An empty map for a
// dimension means "no restriction".
type subscription struct {
	chains    map[uint64]struct{}
	contracts map[common.Address]struct{}
	addresses map[common.Address]struct{}
	// direction is "any", "in", or "out" and only applies when addresses is
	// non-empty.
	direction string
	// minAmount is expressed in whole token units and compared with the
	// event's exact raw amount scaled by its decimals.
	minAmount *big.Rat
}

func newSubscription(req clientRequest) (*subscription, error) {
	sub := &subscription{
		chains:    make(map[uint64]struct{}, len(req.Chains)),
		contracts: make(map[common.Address]struct{}, len(req.Contracts)),
		addresses: make(map[common.Address]struct{}, len(req.Addresses)),
		direction: "any",
	}

	for _, chainID := range req.Chains {
		if chainID == 0 {
			return nil, fmt.Errorf("chains must contain non-zero chain IDs")
		}
		sub.chains[chainID] = struct{}{}
	}
	for _, raw := range req.Contracts {
		address, err := parseAddress(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid contract address %q: %w", raw, err)
		}
		sub.contracts[address] = struct{}{}
	}
	for _, raw := range req.Addresses {
		address, err := parseAddress(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid address %q: %w", raw, err)
		}
		sub.addresses[address] = struct{}{}
	}

	switch direction := strings.ToLower(strings.TrimSpace(req.Direction)); direction {
	case "", "any":
	case "in", "out":
		if len(sub.addresses) == 0 {
			return nil, fmt.Errorf("direction %q requires at least one address", direction)
		}
		sub.direction = direction
	default:
		return nil, fmt.Errorf("direction must be any, in, or out")
	}

	if raw := strings.TrimSpace(req.MinAmount); raw != "" {
		value, ok := new(big.Rat).SetString(raw)
		if !ok {
			return nil, fmt.Errorf("minAmount %q is not a decimal number", raw)
		}
		if value.Sign() < 0 {
			return nil, fmt.Errorf("minAmount must not be negative")
		}
		sub.minAmount = value
	}
	return sub, nil
}

func parseAddress(raw string) (common.Address, error) {
	trimmed := strings.TrimSpace(raw)
	if !common.IsHexAddress(trimmed) {
		return common.Address{}, fmt.Errorf("not a 0x-prefixed 20-byte hex address")
	}
	return common.HexToAddress(trimmed), nil
}

// matches reports whether event satisfies every configured filter.
func (s *subscription) matches(event monitor.TransferEvent) bool {
	if len(s.chains) > 0 {
		if _, ok := s.chains[event.ChainID]; !ok {
			return false
		}
	}
	if len(s.contracts) > 0 {
		if _, ok := s.contracts[event.TokenAddress]; !ok {
			return false
		}
	}
	if len(s.addresses) > 0 {
		_, from := s.addresses[event.From]
		_, to := s.addresses[event.To]
		switch s.direction {
		case "in":
			if !to {
				return false
			}
		case "out":
			if !from {
				return false
			}
		default:
			if !from && !to {
				return false
			}
		}
	}
	return s.matchesAmount(event)
}

func (s *subscription) matchesAmount(event monitor.TransferEvent) bool {
	if s.minAmount == nil {
		return true
	}
	raw := event.RawAmount
	if raw == nil {
		raw = new(big.Int)
	}
	amount := new(big.Rat).SetInt(raw)
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(event.Decimals)), nil)
	amount.Quo(amount, new(big.Rat).SetInt(scale))
	return amount.Cmp(s.minAmount) >= 0
}

// matchesReorg applies chain and contract filters. Address, direction, and
// amount filters describe transfers and are ignored for reorg notices.
func (s *subscription) matchesReorg(event monitor.ReorgEvent) bool {
	if len(s.chains) > 0 {
		if _, ok := s.chains[event.ChainID]; !ok {
			return false
		}
	}
	if len(s.contracts) > 0 {
		if _, ok := s.contracts[event.TokenAddress]; !ok {
			return false
		}
	}
	return true
}
