package monitor

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/xyjlk/go-usdt-monitor/parser"
	"github.com/xyjlk/go-usdt-monitor/rpc"
)

var (
	testSymbolSelector   = crypto.Keccak256([]byte("symbol()"))[:4]
	testDecimalsSelector = crypto.Keccak256([]byte("decimals()"))[:4]
)

type fakeBlock struct {
	hash      common.Hash
	parent    common.Hash
	timestamp time.Time
}

type filterCall struct {
	from, to uint64
	topic    common.Hash
}

type fakeChain struct {
	mu sync.Mutex

	chainID  uint64
	latest   uint64
	token    common.Address
	symbol   string
	decimals uint8
	blocks   map[uint64]*fakeBlock
	logs     map[uint64][]types.Log

	tooLargeAbove uint64
	rateLimitNext bool
	includeTime   bool
	filterCalls   []filterCall
	headerCalls   map[uint64]int
	callErr       error
}

func newFakeChain(chainID, latest uint64, token common.Address, symbol string, decimals uint8) *fakeChain {
	f := &fakeChain{
		chainID:     chainID,
		latest:      latest,
		token:       token,
		symbol:      symbol,
		decimals:    decimals,
		blocks:      make(map[uint64]*fakeBlock),
		logs:        make(map[uint64][]types.Log),
		headerCalls: make(map[uint64]int),
	}
	for n := uint64(0); n <= latest; n++ {
		f.ensureBlockLocked(n)
	}
	return f
}

func (f *fakeChain) ensureBlockLocked(n uint64) *fakeBlock {
	if b, ok := f.blocks[n]; ok {
		return b
	}
	parent := common.Hash{}
	if n > 0 {
		parent = f.ensureBlockLocked(n - 1).hash
	}
	b := &fakeBlock{
		hash:      crypto.Keccak256Hash([]byte(fmt.Sprintf("block-%d", n))),
		parent:    parent,
		timestamp: time.Unix(1_700_000_000+int64(n)*12, 0).UTC(),
	}
	f.blocks[n] = b
	return b
}

func (f *fakeChain) ensureBlock(n uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureBlockLocked(n)
}

func (f *fakeChain) replaceBlock(n uint64, hash common.Hash, logs []types.Log) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old := f.ensureBlockLocked(n)
	old.hash = hash
	for i := range logs {
		logs[i].BlockHash = hash
		logs[i].BlockNumber = n
	}
	f.logs[n] = logs
}

func (f *fakeChain) addTransfer(n uint64, txHash common.Hash, logIndex uint, from, to common.Address, amount *big.Int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.ensureBlockLocked(n)
	log := types.Log{
		Address: f.token,
		Topics: []common.Hash{
			parser.TransferTopic,
			common.BytesToHash(from.Bytes()),
			common.BytesToHash(to.Bytes()),
		},
		Data:        common.LeftPadBytes(amount.Bytes(), 32),
		BlockNumber: n,
		BlockHash:   b.hash,
		TxHash:      txHash,
		TxIndex:     uint(n % 7),
		Index:       logIndex,
	}
	f.logs[n] = append(f.logs[n], log)
}

func (f *fakeChain) setLatest(n uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.latest = n
	f.ensureBlockLocked(n)
}

func (f *fakeChain) setTooLargeAbove(n uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tooLargeAbove = n
}

func (f *fakeChain) rateLimitOnce() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rateLimitNext = true
}

func (f *fakeChain) ChainID(context.Context) (uint64, error) {
	return f.chainID, nil
}

func (f *fakeChain) BlockNumber(context.Context) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.latest, nil
}

func (f *fakeChain) HeaderByNumber(_ context.Context, number uint64) (rpc.Header, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.headerCalls[number]++
	b, ok := f.blocks[number]
	if !ok {
		return rpc.Header{}, fmt.Errorf("block %d not found", number)
	}
	return rpc.Header{
		Number:     number,
		Hash:       b.hash,
		ParentHash: b.parent,
		Time:       b.timestamp,
	}, nil
}

func (f *fakeChain) FilterLogs(_ context.Context, address common.Address, from, to uint64, topic common.Hash) ([]rpc.Log, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filterCalls = append(f.filterCalls, filterCall{from: from, to: to, topic: topic})
	if f.rateLimitNext {
		f.rateLimitNext = false
		return nil, &rpc.Error{Method: "eth_getLogs", Kind: rpc.KindRateLimited, Retryable: true, Message: "rate limited"}
	}
	if f.tooLargeAbove > 0 && to-from+1 > f.tooLargeAbove {
		return nil, &rpc.Error{Method: "eth_getLogs", Kind: rpc.KindRangeTooLarge, Message: "too many results"}
	}
	var out []rpc.Log
	for n := from; n <= to; n++ {
		for _, log := range f.logs[n] {
			if log.Address == address && len(log.Topics) > 0 && log.Topics[0] == topic {
				entry := rpc.Log{Log: log}
				if f.includeTime {
					entry.BlockTimestamp = uint64(f.blocks[n].timestamp.Unix())
				}
				out = append(out, entry)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].BlockNumber != out[j].BlockNumber {
			return out[i].BlockNumber < out[j].BlockNumber
		}
		if out[i].TxIndex != out[j].TxIndex {
			return out[i].TxIndex < out[j].TxIndex
		}
		return out[i].Index < out[j].Index
	})
	return out, nil
}

func (f *fakeChain) CallContract(_ context.Context, _ common.Address, data []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.callErr != nil {
		return nil, f.callErr
	}
	switch {
	case len(data) >= 4 && string(data[:4]) == string(testSymbolSelector):
		if f.symbol == "" {
			return nil, errors.New("symbol unavailable")
		}
		return encodeABIString(f.symbol), nil
	case len(data) >= 4 && string(data[:4]) == string(testDecimalsSelector):
		out := make([]byte, 32)
		out[31] = f.decimals
		return out, nil
	default:
		return nil, errors.New("unknown selector")
	}
}

func (f *fakeChain) Close() {}

func (f *fakeChain) calls() []filterCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]filterCall, len(f.filterCalls))
	copy(out, f.filterCalls)
	return out
}

func (f *fakeChain) headerCallCount(n uint64) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.headerCalls[n]
}

func (f *fakeChain) setCallErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callErr = err
}

func encodeABIString(s string) []byte {
	out := make([]byte, 64+((len(s)+31)/32)*32)
	out[31] = 32
	out[63] = byte(len(s))
	copy(out[64:], s)
	return out
}

type eventSink struct {
	mu         sync.Mutex
	transfers  []TransferEvent
	reorgs     []ReorgEvent
	failures   map[common.Hash]int
	attempts   map[common.Hash]int
	onTransfer func(TransferEvent) error
	onReorg    func(ReorgEvent) error
}

func newEventSink() *eventSink {
	return &eventSink{
		failures: make(map[common.Hash]int),
		attempts: make(map[common.Hash]int),
	}
}

func (s *eventSink) transfer(_ context.Context, event TransferEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts[event.TxHash]++
	if s.onTransfer != nil {
		if err := s.onTransfer(event); err != nil {
			return err
		}
	}
	if s.failures[event.TxHash] > 0 {
		s.failures[event.TxHash]--
		return errors.New("callback failure")
	}
	s.transfers = append(s.transfers, event)
	return nil
}

func (s *eventSink) reorg(_ context.Context, event ReorgEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.onReorg != nil {
		if err := s.onReorg(event); err != nil {
			return err
		}
	}
	s.reorgs = append(s.reorgs, event)
	return nil
}

func (s *eventSink) events() []TransferEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]TransferEvent, len(s.transfers))
	copy(out, s.transfers)
	return out
}

func (s *eventSink) reorgEvents() []ReorgEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ReorgEvent, len(s.reorgs))
	copy(out, s.reorgs)
	return out
}

func testRuntimeConfig() *runtimeConfig {
	return &runtimeConfig{
		pollInterval:    time.Hour,
		confirmations:   12,
		blockRange:      50,
		minBlockRange:   1,
		maxBlockRange:   1000,
		growThreshold:   100,
		shrinkThreshold: 5000,
		reorgDepth:      128,
		timestampMode:   TimestampAuto,
		staggerDelay:    0,
		pollJitter:      0,
		requestTimeout:  time.Second,
		retry:           rpc.DefaultRetryConfig(),
		callbackRetry: rpc.RetryConfig{
			MaxAttempts:  3,
			InitialDelay: time.Millisecond,
			MaxDelay:     2 * time.Millisecond,
			Multiplier:   2,
		},
		logger: nopLogger{},
	}
}

func newTestScanner(t *testing.T, f *fakeChain, sink *eventSink, cfg *runtimeConfig) *chainScanner {
	t.Helper()
	if cfg == nil {
		cfg = testRuntimeConfig()
	}
	spec := chainSpec{
		chainID: f.chainID,
		name:    "Test Chain",
		rpcURL:  "http://example.invalid",
		token:   f.token,
		symbol:  "",
		mode:    cfg.timestampMode,
	}
	s := newChainScanner(spec, f, cfg, 0, sink.transfer, sink.reorg)
	if err := s.init(context.Background()); err != nil {
		t.Fatalf("scanner init error = %v", err)
	}
	return s
}

func testAddress(b byte) common.Address {
	return common.BytesToAddress([]byte{b})
}

func testTxHash(n uint64) common.Hash {
	return common.BigToHash(new(big.Int).SetUint64(n))
}

func TestScannerFirstScanDeliversConfirmedTransfer(t *testing.T) {
	token := common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")
	f := newFakeChain(1, 100, token, "USDT", 6)
	from, to := testAddress(1), testAddress(2)
	f.addTransfer(89, testTxHash(1), 3, from, to, big.NewInt(1_234_567))
	sink := newEventSink()
	s := newTestScanner(t, f, sink, nil)

	if s.cursor != 88 {
		t.Fatalf("initial cursor = %d, want 88 (safe head 89 minus one)", s.cursor)
	}
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	events := sink.events()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	e := events[0]
	if e.ChainID != 1 || e.ChainName != "Test Chain" {
		t.Errorf("chain = %d/%q", e.ChainID, e.ChainName)
	}
	if e.TokenAddress != token || e.Symbol != "USDT" || e.Decimals != 6 {
		t.Errorf("token metadata = %s/%s/%d", e.TokenAddress, e.Symbol, e.Decimals)
	}
	if e.From != from || e.To != to {
		t.Errorf("from/to = %s/%s", e.From, e.To)
	}
	if e.Amount != "1.234567" {
		t.Errorf("Amount = %q, want 1.234567", e.Amount)
	}
	if e.RawAmount.Cmp(big.NewInt(1_234_567)) != 0 {
		t.Errorf("RawAmount = %s", e.RawAmount)
	}
	if e.TxHash != testTxHash(1) || e.LogIndex != 3 || e.TxIndex != 89%7 {
		t.Errorf("tx fields = %s idx=%d log=%d", e.TxHash, e.TxIndex, e.LogIndex)
	}
	if e.BlockNumber != 89 || e.BlockHash != f.blocks[89].hash {
		t.Errorf("block fields = %d/%s", e.BlockNumber, e.BlockHash)
	}
	if e.Timestamp != f.blocks[89].timestamp {
		t.Errorf("Timestamp = %s, want %s", e.Timestamp, f.blocks[89].timestamp)
	}
	if e.Confirmations != 12 || e.Status != StatusConfirmed {
		t.Errorf("confirmations/status = %d/%s, want 12/confirmed", e.Confirmations, e.Status)
	}
	if s.cursor != 89 {
		t.Errorf("cursor = %d, want 89", s.cursor)
	}
	calls := f.calls()
	if len(calls) != 1 || calls[0].from != 89 || calls[0].to != 89 {
		t.Fatalf("filter calls = %+v, want one call for 89-89", calls)
	}
	if calls[0].topic != parser.TransferTopic {
		t.Fatalf("topic = %s, want Transfer topic", calls[0].topic)
	}
	if f.headerCallCount(89) != 1 {
		t.Fatalf("header calls for block 89 = %d, want 1 (timestamp fallback; synchronous log delivery)", f.headerCallCount(89))
	}
}

func TestScannerDoesNotBackfillHistory(t *testing.T) {
	f := newFakeChain(137, 1000, common.HexToAddress("0xc2132D05D31c914a87C6611C10748AEb04B58e8F"), "USDT", 6)
	sink := newEventSink()
	s := newTestScanner(t, f, sink, nil)
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	calls := f.calls()
	if len(calls) == 0 {
		t.Fatal("no filter calls")
	}
	if calls[0].from < 989 {
		t.Fatalf("first scanned block = %d, want >= 989 (safe head at startup)", calls[0].from)
	}
}

func TestScannerRetriesCallbackAndAdvancesAfterSuccess(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.addTransfer(89, testTxHash(1), 0, testAddress(1), testAddress(2), big.NewInt(1))
	sink := newEventSink()
	sink.failures[testTxHash(1)] = 2
	s := newTestScanner(t, f, sink, nil)

	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	if got := sink.attempts[testTxHash(1)]; got != 3 {
		t.Fatalf("callback attempts = %d, want 3", got)
	}
	if len(sink.events()) != 1 || s.cursor != 89 {
		t.Fatalf("events/cursor = %d/%d, want 1/89", len(sink.events()), s.cursor)
	}
}

func TestScannerKeepsCursorWhenCallbackAlwaysFails(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.addTransfer(89, testTxHash(1), 0, testAddress(1), testAddress(2), big.NewInt(1))
	sink := newEventSink()
	sink.failures[testTxHash(1)] = 100
	s := newTestScanner(t, f, sink, nil)
	s.cfg.callbackRetry.MaxAttempts = 3

	err := s.poll(context.Background())
	if err == nil {
		t.Fatal("poll() error = nil, want callback error")
	}
	var cbErr *CallbackError
	if !errors.As(err, &cbErr) {
		t.Fatalf("error type = %T, want *CallbackError", err)
	}
	if cbErr.Attempts != 3 {
		t.Errorf("Attempts = %d, want 3", cbErr.Attempts)
	}
	if s.cursor != 88 {
		t.Errorf("cursor = %d, want 88", s.cursor)
	}
	if len(sink.events()) != 0 {
		t.Errorf("events = %d, want 0", len(sink.events()))
	}
}

func TestScannerShrinksRangeOnTooManyResults(t *testing.T) {
	f := newFakeChain(1, 106, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.setTooLargeAbove(5)
	for n := uint64(95); n <= 108; n++ {
		f.addTransfer(n, testTxHash(n), 0, testAddress(1), testAddress(2), big.NewInt(1))
	}
	sink := newEventSink()
	cfg := testRuntimeConfig()
	cfg.blockRange = 50
	cfg.minBlockRange = 1
	cfg.maxBlockRange = 50
	cfg.confirmations = 12
	s := newTestScanner(t, f, sink, cfg)
	f.setLatest(120)

	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	// The cursor stops at the highest block that returned logs. The trailing
	// block 109 had no transfer and is intentionally re-scanned next cycle.
	if s.cursor != 108 {
		t.Fatalf("cursor = %d, want 108", s.cursor)
	}
	if got := len(sink.events()); got != 14 {
		t.Fatalf("events = %d, want 14", got)
	}
	if s.blockRange > 5 {
		t.Fatalf("adaptive range = %d, want <= 5 after shrinking", s.blockRange)
	}
	calls := f.calls()
	if len(calls) < 3 {
		t.Fatalf("filter calls = %d, want at least 3 shrink attempts", len(calls))
	}
}

func TestScannerRateLimitDoesNotShrinkRange(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.rateLimitOnce()
	sink := newEventSink()
	s := newTestScanner(t, f, sink, nil)
	initialRange := s.blockRange

	err := s.poll(context.Background())
	if err == nil {
		t.Fatal("poll() error = nil, want rate limit error")
	}
	if !rpc.IsRateLimited(err) {
		t.Fatalf("error = %v, want rate limited", err)
	}
	if s.blockRange != initialRange {
		t.Fatalf("blockRange = %d, want unchanged %d", s.blockRange, initialRange)
	}
	if s.cursor != 88 {
		t.Fatalf("cursor = %d, want 88", s.cursor)
	}
}

func TestScannerDetectsReorgAndRescans(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	oldTx := testTxHash(100)
	f.addTransfer(89, oldTx, 0, testAddress(1), testAddress(2), big.NewInt(1))
	sink := newEventSink()
	cfg := testRuntimeConfig()
	cfg.reorgDepth = 2
	s := newTestScanner(t, f, sink, cfg)
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("first poll() error = %v", err)
	}
	if len(sink.events()) != 1 {
		t.Fatalf("initial events = %d, want 1", len(sink.events()))
	}

	oldHash := f.blocks[89].hash
	newHash := common.HexToHash("0xabcdef")
	newTx := testTxHash(101)
	f.replaceBlock(89, newHash, nil)
	f.addTransfer(89, newTx, 0, testAddress(3), testAddress(4), big.NewInt(2))

	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("second poll() error = %v", err)
	}
	reorgs := sink.reorgEvents()
	if len(reorgs) != 1 {
		t.Fatalf("reorgs = %d, want 1", len(reorgs))
	}
	if reorgs[0].DetectedBlock != 89 || reorgs[0].OldBlockHash != oldHash || reorgs[0].NewBlockHash != newHash {
		t.Fatalf("unexpected reorg event: %+v", reorgs[0])
	}
	events := sink.events()
	if len(events) != 2 {
		t.Fatalf("events after reorg = %d, want 2", len(events))
	}
	if events[1].TxHash != newTx || events[1].BlockHash != newHash {
		t.Fatalf("canonical event = %+v", events[1])
	}
}

func TestScannerReorgCallbackFailureKeepsCursor(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.addTransfer(89, testTxHash(100), 0, testAddress(1), testAddress(2), big.NewInt(1))
	sink := newEventSink()
	cfg := testRuntimeConfig()
	cfg.reorgDepth = 2
	cfg.callbackRetry.MaxAttempts = 1
	s := newTestScanner(t, f, sink, cfg)
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("first poll() error = %v", err)
	}
	oldCursor := s.cursor

	f.replaceBlock(89, common.HexToHash("0xdeadbeef"), nil)
	sink.onReorg = func(ReorgEvent) error { return errors.New("reorg callback failed") }
	if err := s.poll(context.Background()); err == nil {
		t.Fatal("second poll() error = nil, want reorg callback error")
	}
	if s.cursor != oldCursor {
		t.Fatalf("cursor = %d, want %d", s.cursor, oldCursor)
	}
}

func TestScannerTimestampCacheAvoidsDuplicateHeaderCalls(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.addTransfer(89, testTxHash(1), 0, testAddress(1), testAddress(2), big.NewInt(1))
	f.addTransfer(89, testTxHash(2), 1, testAddress(1), testAddress(2), big.NewInt(2))
	sink := newEventSink()
	s := newTestScanner(t, f, sink, nil)
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	if got := f.headerCallCount(89); got != 1 {
		t.Fatalf("header calls = %d, want 1 (one timestamp lookup cached for both events)", got)
	}
}

func TestScannerSkipsMalformedTransferLog(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.mu.Lock()
	f.ensureBlockLocked(89)
	f.logs[89] = append(f.logs[89], types.Log{
		Address:     f.token,
		Topics:      []common.Hash{parser.TransferTopic},
		Data:        make([]byte, 32),
		BlockNumber: 89,
		BlockHash:   f.blocks[89].hash,
		TxHash:      testTxHash(9),
	})
	f.mu.Unlock()
	sink := newEventSink()
	s := newTestScanner(t, f, sink, nil)
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	if len(sink.events()) != 0 {
		t.Fatalf("events = %d, want 0", len(sink.events()))
	}
	if s.cursor != 89 {
		t.Fatalf("cursor = %d, want 89; malformed logs must not wedge the scanner", s.cursor)
	}
}

func TestScannerRejectsChainIDMismatch(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	sink := newEventSink()
	cfg := testRuntimeConfig()
	spec := chainSpec{chainID: 137, name: "Wrong", rpcURL: "http://example.invalid", token: f.token}
	s := newChainScanner(spec, f, cfg, 0, sink.transfer, sink.reorg)
	err := s.init(context.Background())
	if !errors.Is(err, ErrChainIDMismatch) {
		t.Fatalf("init() error = %v, want ErrChainIDMismatch", err)
	}
}

func TestScannerUsesTokenOverridesWithoutCallingContract(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "ONCHAIN", 18)
	sink := newEventSink()
	cfg := testRuntimeConfig()
	decimals := uint8(6)
	spec := chainSpec{
		chainID:  1,
		name:     "Overridden",
		rpcURL:   "http://example.invalid",
		token:    f.token,
		symbol:   "USDT",
		decimals: &decimals,
	}
	s := newChainScanner(spec, f, cfg, 0, sink.transfer, sink.reorg)
	if err := s.init(context.Background()); err != nil {
		t.Fatalf("init() error = %v", err)
	}
	if s.symbol != "USDT" || s.decimals != 6 {
		t.Fatalf("metadata = %s/%d, want USDT/6", s.symbol, s.decimals)
	}
}

func TestScannerGrowsRangeAfterEmptyChunks(t *testing.T) {
	f := newFakeChain(1, 106, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	cfg := testRuntimeConfig()
	cfg.blockRange = 10
	cfg.maxBlockRange = 100
	s := newTestScanner(t, f, newEventSink(), cfg)
	f.setLatest(116)
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	if s.blockRange != 20 {
		t.Fatalf("blockRange = %d, want 20 after empty chunks", s.blockRange)
	}
	// The quiet tail (94 -> 105) exceeds one chunk, so it is re-anchored with a
	// single header request instead of being re-read as a growing multi-chunk
	// query on every cycle.
	if s.cursor != 105 {
		t.Fatalf("cursor = %d, want 105 after quiet-tail re-anchor", s.cursor)
	}
	if got := f.headerCallCount(105); got != 1 {
		t.Fatalf("target header calls = %d, want 1", got)
	}
}

func TestScannerUsesOnChainDecimals(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 18)
	f.addTransfer(89, testTxHash(1), 0, testAddress(1), testAddress(2), big.NewInt(1))
	sink := newEventSink()
	s := newTestScanner(t, f, sink, nil)
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	events := sink.events()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if events[0].Decimals != 18 || events[0].Amount != "0.000000000000000001" {
		t.Fatalf("decimals/amount = %d/%q, want 18/0.000000000000000001", events[0].Decimals, events[0].Amount)
	}
}

func TestDecodeABIStringBytes32(t *testing.T) {
	raw := make([]byte, 32)
	copy(raw, "USDT")
	got, err := decodeABIString(raw)
	if err != nil {
		t.Fatalf("decodeABIString() error = %v", err)
	}
	if got != "USDT" {
		t.Fatalf("decodeABIString() = %q, want USDT", got)
	}
}

func TestDecodeABIUint8Bounds(t *testing.T) {
	tooBig := make([]byte, 32)
	tooBig[30] = 1
	if _, err := decodeABIUint8(tooBig); err == nil {
		t.Fatal("decodeABIUint8() error = nil for value > 255")
	}
	if _, err := decodeABIUint8(make([]byte, 31)); err == nil {
		t.Fatal("decodeABIUint8() error = nil for short output")
	}
}

func TestScannerUsesLogTimestampWithoutHeader(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.includeTime = true
	f.addTransfer(89, testTxHash(1), 0, testAddress(1), testAddress(2), big.NewInt(1))
	sink := newEventSink()
	s := newTestScanner(t, f, sink, nil)
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	events := sink.events()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if events[0].Timestamp != f.blocks[89].timestamp {
		t.Fatalf("Timestamp = %s, want %s", events[0].Timestamp, f.blocks[89].timestamp)
	}
	if got := f.headerCallCount(89); got != 0 {
		t.Fatalf("header calls for block 89 = %d, want 0 (timestamp came from eth_getLogs; no target header request)", got)
	}
}

func TestScannerTimestampBlockModeStillFetchesHeader(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.includeTime = true
	f.addTransfer(89, testTxHash(1), 0, testAddress(1), testAddress(2), big.NewInt(1))
	cfg := testRuntimeConfig()
	cfg.timestampMode = TimestampBlock
	sink := newEventSink()
	s := newTestScanner(t, f, sink, cfg)
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	events := sink.events()
	if len(events) != 1 || events[0].Timestamp != f.blocks[89].timestamp {
		t.Fatalf("events = %+v, want timestamp from block header", events)
	}
	if got := f.headerCallCount(89); got != 1 {
		t.Fatalf("header calls = %d, want 1 (target header is used)", got)
	}
}

func TestScannerTimestampNoneUsesLogTimestampOrZero(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.addTransfer(89, testTxHash(1), 0, testAddress(1), testAddress(2), big.NewInt(1))
	cfg := testRuntimeConfig()
	cfg.timestampMode = TimestampNone
	sink := newEventSink()
	s := newTestScanner(t, f, sink, cfg)
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	events := sink.events()
	if len(events) != 1 || !events[0].Timestamp.IsZero() {
		t.Fatalf("events = %+v, want one event with zero timestamp", events)
	}
	if got := f.headerCallCount(89); got != 0 {
		t.Fatalf("header calls = %d, want 0 (no target or timestamp header requests)", got)
	}
}

func TestScannerUsesLogTimestampsForMultipleBlocks(t *testing.T) {
	f := newFakeChain(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	f.includeTime = true
	f.addTransfer(89, testTxHash(89), 0, testAddress(1), testAddress(2), big.NewInt(1))
	f.addTransfer(90, testTxHash(90), 0, testAddress(1), testAddress(2), big.NewInt(2))
	sink := newEventSink()
	s := newTestScanner(t, f, sink, nil)
	f.setLatest(101) // safe head moves to 90, so both blocks are in range.
	if err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll() error = %v", err)
	}
	if len(sink.events()) != 2 {
		t.Fatalf("events = %d, want 2", len(sink.events()))
	}
	if got := f.headerCallCount(89); got != 0 {
		t.Fatalf("header calls for block 89 = %d, want 0 (log timestamp used)", got)
	}
	if got := f.headerCallCount(90); got != 0 {
		t.Fatalf("header calls for target block 90 = %d, want 0 (log timestamp used; no target header request)", got)
	}
}
