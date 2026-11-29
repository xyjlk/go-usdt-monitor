// Package testrpc provides a deterministic in-memory EVM JSON-RPC server for
// tests. It is internal and is not part of the public SDK API.
package testrpc

import (
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/xyjlk/go-usdt-monitor/parser"
)

var (
	symbolSelector   = crypto.Keccak256([]byte("symbol()"))[:4]
	decimalsSelector = crypto.Keccak256([]byte("decimals()"))[:4]
)

// Block is one canonical block.
type Block struct {
	Hash      common.Hash
	Parent    common.Hash
	Timestamp time.Time
}

// FilterCall records an eth_getLogs request.
type FilterCall struct {
	FromBlock uint64
	ToBlock   uint64
	Address   common.Address
	Topics    []common.Hash
}

// Chain is a deterministic fake EVM chain.
type Chain struct {
	mu sync.Mutex

	chainID  uint64
	latest   uint64
	token    common.Address
	symbol   string
	decimals uint8
	blocks   map[uint64]Block
	logs     map[uint64][]types.Log

	rangeLimit  uint64
	filterCalls []FilterCall
	headerCalls map[uint64]int
}

// New creates a fake chain with blocks 0..latest.
func New(chainID, latest uint64, token common.Address, symbol string, decimals uint8) *Chain {
	c := &Chain{
		chainID:     chainID,
		latest:      latest,
		token:       token,
		symbol:      symbol,
		decimals:    decimals,
		blocks:      make(map[uint64]Block),
		logs:        make(map[uint64][]types.Log),
		headerCalls: make(map[uint64]int),
	}
	for n := uint64(0); n <= latest; n++ {
		c.ensureBlockLocked(n)
	}
	return c
}

func (c *Chain) ensureBlockLocked(n uint64) Block {
	if b, ok := c.blocks[n]; ok {
		return b
	}
	parent := common.Hash{}
	if n > 0 {
		parent = c.ensureBlockLocked(n - 1).Hash
	}
	b := Block{
		Hash:      crypto.Keccak256Hash([]byte(fmt.Sprintf("chain-%d-block-%d", c.chainID, n))),
		Parent:    parent,
		Timestamp: time.Unix(1_700_000_000+int64(n)*2, 0).UTC(),
	}
	c.blocks[n] = b
	return b
}

// SetLatest advances the fake chain head.
func (c *Chain) SetLatest(n uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.latest = n
	c.ensureBlockLocked(n)
}

// SetRangeLimit makes eth_getLogs fail when the requested range is larger than
// limit blocks. Zero disables the limit.
func (c *Chain) SetRangeLimit(limit uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rangeLimit = limit
}

// AddTransfer appends a Transfer log to block n.
func (c *Chain) AddTransfer(n uint64, txHash common.Hash, logIndex uint, from, to common.Address, amount *big.Int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.ensureBlockLocked(n)
	log := types.Log{
		Address: c.token,
		Topics: []common.Hash{
			parser.TransferTopic,
			common.BytesToHash(from.Bytes()),
			common.BytesToHash(to.Bytes()),
		},
		Data:        common.LeftPadBytes(amount.Bytes(), 32),
		BlockNumber: n,
		BlockHash:   b.Hash,
		TxHash:      txHash,
		TxIndex:     uint(n % 11),
		Index:       logIndex,
	}
	c.logs[n] = append(c.logs[n], log)
}

// ReplaceBlock changes a block hash and replaces its logs.
func (c *Chain) ReplaceBlock(n uint64, hash common.Hash, logs []types.Log) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.ensureBlockLocked(n)
	b.Hash = hash
	c.blocks[n] = b
	for i := range logs {
		logs[i].BlockNumber = n
		logs[i].BlockHash = hash
		logs[i].Address = c.token
	}
	c.logs[n] = logs
}

// Block returns a copy of block n.
func (c *Chain) Block(n uint64) (Block, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.blocks[n]
	return b, ok
}

// FilterCalls returns a copy of all eth_getLogs requests.
func (c *Chain) FilterCalls() []FilterCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]FilterCall, len(c.filterCalls))
	copy(out, c.filterCalls)
	return out
}

// HeaderCalls returns how many times a block header was requested.
func (c *Chain) HeaderCalls(n uint64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.headerCalls[n]
}

// Handler returns a JSON-RPC HTTP handler.
func (c *Chain) Handler() http.Handler {
	return http.HandlerFunc(c.serveHTTP)
}

type request struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      json.RawMessage   `json:"id"`
	Method  string            `json:"method"`
	Params  []json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (c *Chain) serveHTTP(w http.ResponseWriter, r *http.Request) {
	var req request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, nil, -32700, "parse error")
		return
	}
	result, rpcErr := c.dispatch(req.Method, req.Params)
	w.Header().Set("Content-Type", "application/json")
	if rpcErr != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"error":   rpcErr,
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      req.ID,
		"result":  result,
	})
}

func writeError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   rpcError{Code: code, Message: message},
	})
}

func (c *Chain) dispatch(method string, params []json.RawMessage) (any, *rpcError) {
	switch method {
	case "eth_chainId":
		return hexutil.EncodeUint64(c.chainID), nil
	case "eth_blockNumber":
		c.mu.Lock()
		latest := c.latest
		c.mu.Unlock()
		return hexutil.EncodeUint64(latest), nil
	case "eth_call":
		return c.call(params)
	case "eth_getBlockByNumber":
		return c.header(params)
	case "eth_getLogs":
		return c.getLogs(params)
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found"}
	}
}

func (c *Chain) call(params []json.RawMessage) (any, *rpcError) {
	if len(params) == 0 {
		return nil, &rpcError{Code: -32602, Message: "missing call object"}
	}
	var call struct {
		To   common.Address `json:"to"`
		Data hexutil.Bytes  `json:"data"`
	}
	if err := json.Unmarshal(params[0], &call); err != nil {
		return nil, &rpcError{Code: -32602, Message: "invalid call object"}
	}
	switch {
	case len(call.Data) >= 4 && string(call.Data[:4]) == string(symbolSelector):
		c.mu.Lock()
		symbol := c.symbol
		c.mu.Unlock()
		return hexutil.Bytes(encodeABIString(symbol)), nil
	case len(call.Data) >= 4 && string(call.Data[:4]) == string(decimalsSelector):
		c.mu.Lock()
		decimals := c.decimals
		c.mu.Unlock()
		out := make([]byte, 32)
		out[31] = decimals
		return hexutil.Bytes(out), nil
	default:
		return nil, &rpcError{Code: -32000, Message: "execution reverted"}
	}
}

func (c *Chain) header(params []json.RawMessage) (any, *rpcError) {
	if len(params) == 0 {
		return nil, &rpcError{Code: -32602, Message: "missing block number"}
	}
	var tag string
	if err := json.Unmarshal(params[0], &tag); err != nil {
		return nil, &rpcError{Code: -32602, Message: "invalid block number"}
	}
	number, err := parseBlockNumber(tag)
	if err != nil {
		return nil, &rpcError{Code: -32602, Message: err.Error()}
	}
	c.mu.Lock()
	c.headerCalls[number]++
	b, ok := c.blocks[number]
	c.mu.Unlock()
	if !ok {
		return nil, &rpcError{Code: -32000, Message: "header not found"}
	}
	return map[string]any{
		"number":     hexutil.EncodeUint64(number),
		"hash":       b.Hash,
		"parentHash": b.Parent,
		"timestamp":  hexutil.EncodeUint64(uint64(b.Timestamp.Unix())),
	}, nil
}

func (c *Chain) getLogs(params []json.RawMessage) (any, *rpcError) {
	if len(params) == 0 {
		return nil, &rpcError{Code: -32602, Message: "missing filter"}
	}
	var filter struct {
		FromBlock string         `json:"fromBlock"`
		ToBlock   string         `json:"toBlock"`
		Address   common.Address `json:"address"`
		Topics    []common.Hash  `json:"topics"`
	}
	if err := json.Unmarshal(params[0], &filter); err != nil {
		return nil, &rpcError{Code: -32602, Message: "invalid filter"}
	}
	from, err := parseBlockNumber(filter.FromBlock)
	if err != nil {
		return nil, &rpcError{Code: -32602, Message: err.Error()}
	}
	to, err := parseBlockNumber(filter.ToBlock)
	if err != nil {
		return nil, &rpcError{Code: -32602, Message: err.Error()}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.filterCalls = append(c.filterCalls, FilterCall{
		FromBlock: from,
		ToBlock:   to,
		Address:   filter.Address,
		Topics:    append([]common.Hash(nil), filter.Topics...),
	})
	if c.rangeLimit > 0 && to-from+1 > c.rangeLimit {
		return nil, &rpcError{
			Code:    -32005,
			Message: "query returned more than 10000 results. Try with a smaller block range.",
		}
	}
	var out []types.Log
	for n := from; n <= to; n++ {
		for _, log := range c.logs[n] {
			if log.Address != filter.Address {
				continue
			}
			if len(filter.Topics) > 0 && (len(log.Topics) == 0 || log.Topics[0] != filter.Topics[0]) {
				continue
			}
			out = append(out, log)
		}
	}
	if out == nil {
		out = []types.Log{}
	}
	return out, nil
}

func parseBlockNumber(tag string) (uint64, error) {
	if tag == "latest" || tag == "safe" || tag == "finalized" {
		return 0, fmt.Errorf("block tag %q not supported in test server", tag)
	}
	if !strings.HasPrefix(tag, "0x") {
		return 0, fmt.Errorf("invalid block number %q", tag)
	}
	value, err := strconv.ParseUint(tag[2:], 16, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid block number %q", tag)
	}
	return value, nil
}

func encodeABIString(s string) []byte {
	out := make([]byte, 64+((len(s)+31)/32)*32)
	out[31] = 32
	out[63] = byte(len(s))
	copy(out[64:], s)
	return out
}
