package monitor

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"math/rand"
	"sort"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/xyjlk/go-usdt-monitor/parser"
	"github.com/xyjlk/go-usdt-monitor/rpc"
)

var (
	symbolSelector   = crypto.Keccak256([]byte("symbol()"))[:4]
	decimalsSelector = crypto.Keccak256([]byte("decimals()"))[:4]
)

type chainClient interface {
	ChainID(ctx context.Context) (uint64, error)
	BlockNumber(ctx context.Context) (uint64, error)
	HeaderByNumber(ctx context.Context, number uint64) (rpc.Header, error)
	FilterLogs(ctx context.Context, address common.Address, from, to uint64, topic common.Hash) ([]rpc.Log, error)
	CallContract(ctx context.Context, to common.Address, data []byte) ([]byte, error)
	Close()
}

var _ chainClient = (*rpc.Client)(nil)

type cachedBlock struct {
	hash common.Hash
	time time.Time
}

type chainScanner struct {
	spec    chainSpec
	client  chainClient
	cfg     *runtimeConfig
	index   int
	logger  Logger
	rng     *rand.Rand
	onError func(error)

	onTransfer TransferHandler
	onReorg    ReorgHandler

	symbol   string
	decimals uint8

	blockRange uint64
	minRange   uint64
	maxRange   uint64

	cursor     uint64
	cursorHash common.Hash
	hasCursor  bool

	hashCache      map[uint64]common.Hash
	timestampCache map[uint64]cachedBlock
}

func newChainScanner(spec chainSpec, client chainClient, cfg *runtimeConfig, index int, onTransfer TransferHandler, onReorg ReorgHandler) *chainScanner {
	blockRange := spec.block
	if blockRange == 0 {
		blockRange = cfg.blockRange
	}
	maxRange := spec.maxBlock
	if maxRange == 0 {
		maxRange = cfg.maxBlockRange
	}
	return &chainScanner{
		spec:           spec,
		client:         client,
		cfg:            cfg,
		index:          index,
		logger:         cfg.logger,
		rng:            rand.New(rand.NewSource(time.Now().UnixNano() + int64(index)*7919)),
		onTransfer:     onTransfer,
		onReorg:        onReorg,
		blockRange:     blockRange,
		minRange:       cfg.minBlockRange,
		maxRange:       maxRange,
		hashCache:      make(map[uint64]common.Hash),
		timestampCache: make(map[uint64]cachedBlock),
	}
}

func (s *chainScanner) init(ctx context.Context) error {
	chainID, err := s.client.ChainID(ctx)
	if err != nil {
		return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "initialize", Err: err}
	}
	if chainID != s.spec.chainID {
		return &ChainError{
			ChainID:   s.spec.chainID,
			ChainName: s.spec.name,
			Op:        "initialize",
			Err:       fmt.Errorf("%w: configured %d, RPC returned %d", ErrChainIDMismatch, s.spec.chainID, chainID),
		}
	}

	s.symbol = s.spec.symbol
	if s.symbol == "" {
		symbol, err := s.readSymbol(ctx)
		if err != nil {
			return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "token metadata", Err: fmt.Errorf("%w: %v", ErrTokenMetadata, err)}
		}
		s.symbol = symbol
	}

	if s.spec.decimals != nil {
		s.decimals = *s.spec.decimals
	} else {
		decimals, err := s.readDecimals(ctx)
		if err != nil {
			return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "token metadata", Err: fmt.Errorf("%w: %v", ErrTokenMetadata, err)}
		}
		s.decimals = decimals
	}

	latest, err := s.client.BlockNumber(ctx)
	if err != nil {
		return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "initialize", Err: err}
	}
	if safe := safeHead(latest, s.cfg.confirmations); safe > 0 {
		s.cursor = safe - 1
		s.hasCursor = true
	}
	return nil
}

func (s *chainScanner) readSymbol(ctx context.Context) (string, error) {
	data := make([]byte, len(symbolSelector))
	copy(data, symbolSelector)
	out, err := s.client.CallContract(ctx, s.spec.token, data)
	if err != nil {
		return "", err
	}
	return decodeABIString(out)
}

func (s *chainScanner) readDecimals(ctx context.Context) (uint8, error) {
	data := make([]byte, len(decimalsSelector))
	copy(data, decimalsSelector)
	out, err := s.client.CallContract(ctx, s.spec.token, data)
	if err != nil {
		return 0, err
	}
	return decodeABIUint8(out)
}

func decodeABIString(out []byte) (string, error) {
	if len(out) >= 64 {
		offset := new(big.Int).SetBytes(out[:32])
		if offset.Sign() >= 0 && offset.BitLen() <= 63 {
			start := offset.Uint64()
			if start+32 <= uint64(len(out)) {
				length := new(big.Int).SetBytes(out[start : start+32])
				if length.Sign() >= 0 && length.BitLen() <= 63 {
					end := start + 32 + length.Uint64()
					if end <= uint64(len(out)) {
						value := string(out[start+32 : end])
						if value != "" {
							return value, nil
						}
					}
				}
			}
		}
	}
	// Older tokens (and some non-standard contracts) return bytes32.
	if len(out) >= 32 {
		raw := bytes.TrimRight(out[:32], "\x00")
		if len(raw) > 0 {
			value := string(raw)
			if strings.TrimSpace(value) != "" {
				return value, nil
			}
		}
	}
	return "", fmt.Errorf("symbol() returned an unsupported value")
}

func decodeABIUint8(out []byte) (uint8, error) {
	if len(out) < 32 {
		return 0, fmt.Errorf("decimals() returned %d bytes, want 32", len(out))
	}
	value := new(big.Int).SetBytes(out[:32])
	if value.Sign() < 0 || value.BitLen() > 8 {
		return 0, fmt.Errorf("decimals() value %s does not fit uint8", value)
	}
	return uint8(value.Uint64()), nil
}

func safeHead(latest, confirmations uint64) uint64 {
	if confirmations == 0 {
		return latest
	}
	if latest < confirmations-1 {
		return 0
	}
	return latest - confirmations + 1
}

func (s *chainScanner) run(ctx context.Context) {
	if s.cfg.staggerDelay > 0 && s.index > 0 {
		if err := sleepContext(ctx, time.Duration(s.index)*s.cfg.staggerDelay); err != nil {
			return
		}
	}

	for {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		if err := s.poll(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.logger.Error("scan cycle failed",
				"chain_id", s.spec.chainID,
				"chain", s.spec.name,
				"error", err,
			)
			s.report(err)
		}

		wait := s.cfg.pollInterval
		if s.cfg.pollJitter > 0 {
			wait += time.Duration(s.rng.Float64() * s.cfg.pollJitter * float64(wait))
		}
		if elapsed := time.Since(started); elapsed < wait {
			wait -= elapsed
		} else {
			wait = 0
		}
		if err := sleepContext(ctx, wait); err != nil {
			return
		}
	}
}

func (s *chainScanner) poll(ctx context.Context) error {
	latest, err := s.client.BlockNumber(ctx)
	if err != nil {
		return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "block number", Err: err}
	}

	safe := safeHead(latest, s.cfg.confirmations)
	if safe == 0 {
		return nil
	}
	if !s.hasCursor {
		s.cursor = safe - 1
		s.hasCursor = true
	}

	if s.cursorHash != (common.Hash{}) {
		if err := s.checkReorg(ctx); err != nil {
			return err
		}
	}

	target := safe
	if target <= s.cursor {
		return nil
	}

	// When this cycle spans at least one full chunk, fetch the target header
	// before scanning so it can anchor a possibly log-free tail. Fetching before
	// the scan means a reorg that happens during the scan is detected next
	// cycle; without this anchor a quiet range would be re-read as an
	// ever-growing multi-chunk query.
	var targetAnchor uint64
	var targetHash common.Hash
	if target-s.cursor >= s.blockRange {
		header, err := s.client.HeaderByNumber(ctx, target)
		if err != nil {
			return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "target header", Err: err}
		}
		if header.Hash == (common.Hash{}) {
			return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "target header", Err: fmt.Errorf("provider returned an empty block hash")}
		}
		targetAnchor = target
		targetHash = header.Hash
		if s.spec.mode != TimestampNone {
			s.timestampCache[target] = cachedBlock{hash: header.Hash, time: header.Time}
		}
	}

	maxLogs := 0
	rangeConstrained := false
	for from := s.cursor + 1; from <= target; {
		end := from + s.blockRange - 1
		if end < from || end > target {
			end = target
		}
		logs, err := s.client.FilterLogs(ctx, s.spec.token, from, end, parser.TransferTopic)
		if err != nil {
			if rpc.IsRangeTooLarge(err) && s.blockRange > s.minRange {
				next := s.blockRange / 2
				if next < s.minRange {
					next = s.minRange
				}
				s.logger.Warn("eth_getLogs range too large; shrinking",
					"chain_id", s.spec.chainID,
					"from_block", from,
					"to_block", end,
					"old_range", s.blockRange,
					"new_range", next,
				)
				s.blockRange = next
				rangeConstrained = true
				continue
			}
			return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "eth_getLogs", Err: err}
		}
		if len(logs) > maxLogs {
			maxLogs = len(logs)
		}
		if err := s.handleLogs(ctx, logs, from, end, latest); err != nil {
			return err
		}
		from = end + 1
	}

	// The cursor advances to the highest block that returned logs (see
	// handleLogs), because that hash is free and is enough to detect a reorg.
	// Blocks after it are scanned again next cycle. When a chunk-spanning cycle
	// fetched the target header, it anchors the tail instead.
	if targetAnchor > s.cursor {
		s.cursor = targetAnchor
		s.cursorHash = targetHash
		s.hasCursor = true
		s.hashCache[targetAnchor] = targetHash
	}
	s.trimCaches()

	if rangeConstrained {
		return nil
	}
	if maxLogs > s.cfg.shrinkThreshold && s.blockRange > s.minRange {
		next := s.blockRange / 2
		if next < s.minRange {
			next = s.minRange
		}
		s.blockRange = next
	} else if maxLogs < s.cfg.growThreshold && s.blockRange < s.maxRange {
		next := s.blockRange * 2
		if next > s.maxRange || next < s.blockRange {
			next = s.maxRange
		}
		s.blockRange = next
	}
	return nil
}

func (s *chainScanner) handleLogs(ctx context.Context, logs []rpc.Log, from, to, latest uint64) error {
	if len(logs) == 0 {
		return nil
	}

	type blockMeta struct {
		hash      common.Hash
		timestamp time.Time
		hasTime   bool
	}
	blocks := make(map[uint64]blockMeta)
	for _, log := range logs {
		if log.BlockNumber < from || log.BlockNumber > to {
			return &ChainError{
				ChainID:   s.spec.chainID,
				ChainName: s.spec.name,
				Op:        "eth_getLogs",
				Err:       fmt.Errorf("provider returned block %d outside requested range %d-%d", log.BlockNumber, from, to),
			}
		}
		meta := blocks[log.BlockNumber]
		if meta.hash != (common.Hash{}) && meta.hash != log.BlockHash {
			return &ChainError{
				ChainID:   s.spec.chainID,
				ChainName: s.spec.name,
				Op:        "eth_getLogs",
				Err:       fmt.Errorf("provider returned inconsistent hashes for block %d", log.BlockNumber),
			}
		}
		meta.hash = log.BlockHash
		if log.BlockTimestamp > 0 {
			timestamp := time.Unix(int64(log.BlockTimestamp), 0).UTC()
			if meta.hasTime && !meta.timestamp.Equal(timestamp) {
				return &ChainError{
					ChainID:   s.spec.chainID,
					ChainName: s.spec.name,
					Op:        "eth_getLogs",
					Err:       fmt.Errorf("provider returned inconsistent timestamps for block %d", log.BlockNumber),
				}
			}
			meta.timestamp = timestamp
			meta.hasTime = true
		}
		blocks[log.BlockNumber] = meta
	}

	for number, meta := range blocks {
		cached, ok := s.timestampCache[number]
		if ok && cached.hash == meta.hash {
			continue
		}

		useHeader := s.spec.mode == TimestampBlock ||
			(s.spec.mode == TimestampAuto && !meta.hasTime)
		if s.spec.mode == TimestampNone && !meta.hasTime {
			meta.timestamp = time.Time{}
			meta.hasTime = true
		}
		if useHeader {
			header, err := s.client.HeaderByNumber(ctx, number)
			if err != nil {
				return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "block timestamp", Err: err}
			}
			if header.Hash != meta.hash {
				return &ChainError{
					ChainID:   s.spec.chainID,
					ChainName: s.spec.name,
					Op:        "block timestamp",
					Err:       fmt.Errorf("block %d hash changed during scan (log %s, canonical %s)", number, meta.hash, header.Hash),
				}
			}
			meta.timestamp = header.Time
			meta.hasTime = true
		}
		if !meta.hasTime {
			return &ChainError{
				ChainID:   s.spec.chainID,
				ChainName: s.spec.name,
				Op:        "block timestamp",
				Err:       fmt.Errorf("no block timestamp available for block %d", number),
			}
		}
		s.timestampCache[number] = cachedBlock{hash: meta.hash, time: meta.timestamp}
	}

	for _, log := range logs {
		if log.Address != s.spec.token {
			s.logger.Warn("ignoring log from unexpected contract",
				"chain_id", s.spec.chainID,
				"address", log.Address,
				"expected", s.spec.token,
			)
			continue
		}
		if log.Removed {
			continue
		}
		transfer, err := parser.ParseLog(log.Log)
		if err != nil {
			s.logger.Warn("ignoring malformed Transfer log",
				"chain_id", s.spec.chainID,
				"tx_hash", log.TxHash,
				"log_index", log.Index,
				"error", err,
			)
			s.report(fmt.Errorf("chain %d: %w", s.spec.chainID, err))
			continue
		}

		confirmations := uint64(0)
		if latest >= log.BlockNumber {
			confirmations = latest - log.BlockNumber + 1
		}
		status := StatusPending
		if confirmations >= s.cfg.confirmations {
			status = StatusConfirmed
		}

		event := TransferEvent{
			ChainID:       s.spec.chainID,
			ChainName:     s.spec.name,
			TokenAddress:  s.spec.token,
			Symbol:        s.symbol,
			Decimals:      s.decimals,
			From:          transfer.From,
			To:            transfer.To,
			Amount:        parser.FormatAmount(transfer.RawAmount, s.decimals),
			RawAmount:     transfer.RawAmount,
			TxHash:        log.TxHash,
			BlockNumber:   log.BlockNumber,
			BlockHash:     log.BlockHash,
			TxIndex:       log.TxIndex,
			LogIndex:      log.Index,
			Timestamp:     s.timestampCache[log.BlockNumber].time,
			Confirmations: confirmations,
			Status:        status,
		}
		if err := s.deliverTransfer(ctx, event); err != nil {
			return err
		}
	}

	// Every log carries the canonical block hash, so this chunk provides free
	// reorg anchors. Advancing to the highest one keeps the processed interval
	// contiguous; the tail after it is re-scanned next cycle.
	var highest uint64
	var highestHash common.Hash
	found := false
	for _, log := range logs {
		if log.Removed || log.BlockHash == (common.Hash{}) {
			continue
		}
		s.hashCache[log.BlockNumber] = log.BlockHash
		if !found || log.BlockNumber >= highest {
			highest = log.BlockNumber
			highestHash = log.BlockHash
			found = true
		}
	}
	if found && highest > s.cursor {
		s.cursor = highest
		s.cursorHash = highestHash
		s.hasCursor = true
	}
	return nil
}

func (s *chainScanner) checkReorg(ctx context.Context) error {
	oldCursor := s.cursor
	oldHash := s.cursorHash

	header, err := s.client.HeaderByNumber(ctx, oldCursor)
	if err != nil {
		return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "reorg check", Err: err}
	}
	if header.Hash == oldHash {
		return nil
	}

	lower := uint64(1)
	if oldCursor > s.cfg.reorgDepth {
		lower = oldCursor - s.cfg.reorgDepth + 1
	}
	fork := lower
	matchedCursor := lower - 1
	matchedHash := common.Hash{}

	// Cached hashes come from eth_getLogs and cost nothing. A cached block is
	// canonical for every height below the fork and non-canonical at or above
	// it, so the predicate is monotonic and a binary search finds the highest
	// canonical ancestor with O(log n) header requests instead of walking back
	// one block at a time.
	heights := make([]uint64, 0, len(s.hashCache))
	for n := range s.hashCache {
		if n >= lower && n < oldCursor {
			heights = append(heights, n)
		}
	}
	sort.Slice(heights, func(i, j int) bool { return heights[i] < heights[j] })
	for lo, hi := 0, len(heights)-1; lo <= hi; {
		mid := lo + (hi-lo)/2
		n := heights[mid]
		canonical, err := s.client.HeaderByNumber(ctx, n)
		if err != nil {
			return &ChainError{ChainID: s.spec.chainID, ChainName: s.spec.name, Op: "reorg check", Err: err}
		}
		if canonical.Hash == s.hashCache[n] {
			fork = n + 1
			matchedCursor = n
			matchedHash = canonical.Hash
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}

	if fork > oldCursor+1 {
		fork = oldCursor + 1
	}
	event := ReorgEvent{
		ChainID:       s.spec.chainID,
		ChainName:     s.spec.name,
		TokenAddress:  s.spec.token,
		ForkBlock:     fork,
		DetectedBlock: oldCursor,
		OldBlockHash:  oldHash,
		NewBlockHash:  header.Hash,
		DetectedAt:    time.Now().UTC(),
	}
	if oldCursor >= fork {
		event.Depth = oldCursor - fork + 1
	}
	s.logger.Warn("blockchain reorganization detected",
		"chain_id", s.spec.chainID,
		"fork_block", fork,
		"detected_block", oldCursor,
		"depth", event.Depth,
		"old_hash", oldHash,
		"new_hash", header.Hash,
	)

	if err := s.deliverReorg(ctx, event); err != nil {
		return err
	}

	for n := range s.hashCache {
		if n >= fork {
			delete(s.hashCache, n)
		}
	}
	for n := range s.timestampCache {
		if n >= fork {
			delete(s.timestampCache, n)
		}
	}

	s.cursor = matchedCursor
	s.cursorHash = matchedHash
	s.hasCursor = true
	return nil
}

func (s *chainScanner) deliverTransfer(ctx context.Context, event TransferEvent) error {
	if s.onTransfer == nil {
		return ErrNoTransferHandler
	}
	attempts := 0
	for {
		attempts++
		err := s.onTransfer(ctx, event)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempts >= s.cfg.callbackRetry.MaxAttempts {
			return &CallbackError{
				ChainID:   s.spec.chainID,
				ChainName: s.spec.name,
				TxHash:    event.TxHash,
				LogIndex:  event.LogIndex,
				Attempts:  attempts,
				Err:       err,
			}
		}
		delay := rpc.Backoff(s.cfg.callbackRetry, attempts)
		s.logger.Warn("transfer callback failed; retrying",
			"chain_id", s.spec.chainID,
			"tx_hash", event.TxHash,
			"log_index", event.LogIndex,
			"attempt", attempts,
			"delay", delay,
			"error", err,
		)
		if err := sleepContext(ctx, delay); err != nil {
			return err
		}
	}
}

func (s *chainScanner) deliverReorg(ctx context.Context, event ReorgEvent) error {
	if s.onReorg == nil {
		return nil
	}
	attempts := 0
	for {
		attempts++
		err := s.onReorg(ctx, event)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempts >= s.cfg.callbackRetry.MaxAttempts {
			return &ChainError{
				ChainID:   s.spec.chainID,
				ChainName: s.spec.name,
				Op:        "reorg callback",
				Err:       fmt.Errorf("failed after %d attempts: %w", attempts, err),
			}
		}
		delay := rpc.Backoff(s.cfg.callbackRetry, attempts)
		s.logger.Warn("reorg callback failed; retrying",
			"chain_id", s.spec.chainID,
			"fork_block", event.ForkBlock,
			"attempt", attempts,
			"delay", delay,
			"error", err,
		)
		if err := sleepContext(ctx, delay); err != nil {
			return err
		}
	}
}

func (s *chainScanner) trimCaches() {
	if s.cursor > s.cfg.reorgDepth {
		floor := s.cursor - s.cfg.reorgDepth
		for n := range s.hashCache {
			if n < floor {
				delete(s.hashCache, n)
			}
		}
	}
	const timestampLimit = 4096
	if len(s.timestampCache) > timestampLimit {
		for n := range s.timestampCache {
			if n < s.cursor {
				delete(s.timestampCache, n)
			}
			if len(s.timestampCache) <= timestampLimit {
				break
			}
		}
	}
}

func (s *chainScanner) report(err error) {
	if err == nil || s.onError == nil {
		return
	}
	s.onError(err)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d < 0 {
		d = 0
	}
	if d == 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
