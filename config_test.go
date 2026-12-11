package monitor

import (
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/xyjlk/go-usdt-monitor/chain"
)

func validConfig() Config {
	return Config{
		Chains: []ChainConfig{
			{
				ChainID:      1,
				Name:         "Ethereum",
				RPCURL:       "https://mainnet.example/v3/key",
				TokenAddress: "0xdAC17F958D2ee523a2206206994597C13D831ec7",
			},
		},
		PollInterval: 30 * time.Second,
	}
}

func TestNormalizeConfigDefaults(t *testing.T) {
	cfg, err := normalizeConfig(validConfig())
	if err != nil {
		t.Fatalf("normalizeConfig() error = %v", err)
	}
	if cfg.pollInterval != 30*time.Second {
		t.Errorf("PollInterval = %s, want 30s", cfg.pollInterval)
	}
	if cfg.confirmations != 12 {
		t.Errorf("Confirmations = %d, want 12", cfg.confirmations)
	}
	if cfg.blockRange != 1000 {
		t.Errorf("BlockRange = %d, want 1000", cfg.blockRange)
	}
	if cfg.minBlockRange != 1 {
		t.Errorf("MinBlockRange = %d, want 1", cfg.minBlockRange)
	}
	if cfg.maxBlockRange != 1000 {
		t.Errorf("MaxBlockRange = %d, want 1000", cfg.maxBlockRange)
	}
	if cfg.reorgDepth != 128 {
		t.Errorf("ReorgDepth = %d, want 128", cfg.reorgDepth)
	}
	if cfg.timestampMode != TimestampAuto {
		t.Errorf("TimestampMode = %q, want auto", cfg.timestampMode)
	}
	if cfg.staggerDelay != 250*time.Millisecond {
		t.Errorf("StaggerDelay = %s, want 250ms", cfg.staggerDelay)
	}
	if cfg.pollJitter != 0.1 {
		t.Errorf("PollJitter = %v, want 0.1", cfg.pollJitter)
	}
	if cfg.requestTimeout != 30*time.Second {
		t.Errorf("RequestTimeout = %s, want 30s", cfg.requestTimeout)
	}
	if cfg.retry.MaxAttempts != 6 {
		t.Errorf("Retry.MaxAttempts = %d, want 6", cfg.retry.MaxAttempts)
	}
	if cfg.callbackRetry.MaxAttempts != 6 {
		t.Errorf("CallbackRetry.MaxAttempts = %d, want 6", cfg.callbackRetry.MaxAttempts)
	}
}

func TestNormalizeConfigPreservesExplicitValues(t *testing.T) {
	cfg := validConfig()
	cfg.PollInterval = 5 * time.Second
	cfg.Confirmations = 3
	cfg.BlockRange = 20
	cfg.MinBlockRange = 2
	cfg.MaxBlockRange = 40
	cfg.GrowThreshold = 10
	cfg.ShrinkThreshold = 100
	cfg.ReorgDepth = 8
	cfg.StaggerDelay = time.Second
	cfg.PollJitter = 0.2
	cfg.RequestTimeout = 3 * time.Second
	cfg.Retry.MaxAttempts = 2
	cfg.Retry.InitialDelay = time.Millisecond
	cfg.Retry.MaxDelay = time.Millisecond
	cfg.CallbackRetry.MaxAttempts = 1
	cfg.CallbackRetry.InitialDelay = time.Millisecond
	cfg.CallbackRetry.MaxDelay = time.Millisecond
	cfg.Chains[0].BlockRange = 25
	cfg.Chains[0].MaxBlockRange = 30

	got, err := normalizeConfig(cfg)
	if err != nil {
		t.Fatalf("normalizeConfig() error = %v", err)
	}
	if got.chains[0].block != 25 || got.chains[0].maxBlock != 30 {
		t.Fatalf("chain range overrides = %d/%d, want 25/30", got.chains[0].block, got.chains[0].maxBlock)
	}
	if got.pollInterval != cfg.PollInterval || got.confirmations != cfg.Confirmations ||
		got.blockRange != cfg.BlockRange || got.minBlockRange != cfg.MinBlockRange ||
		got.maxBlockRange != cfg.MaxBlockRange || got.growThreshold != cfg.GrowThreshold ||
		got.shrinkThreshold != cfg.ShrinkThreshold || got.reorgDepth != cfg.ReorgDepth ||
		got.staggerDelay != cfg.StaggerDelay || got.pollJitter != cfg.PollJitter ||
		got.requestTimeout != cfg.RequestTimeout {
		t.Fatalf("explicit values were not preserved: %+v", got)
	}
	if got.retry.MaxAttempts != 2 || got.callbackRetry.MaxAttempts != 1 {
		t.Fatalf("retry values not preserved: rpc=%+v callback=%+v", got.retry, got.callbackRetry)
	}
}

func TestNormalizeConfigErrors(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*Config)
		want   string
	}{
		{name: "no chains", modify: func(c *Config) { c.Chains = nil }, want: "at least one chain"},
		{name: "zero chain ID", modify: func(c *Config) { c.Chains[0].ChainID = 0 }, want: "ChainID"},
		{name: "missing RPC URL", modify: func(c *Config) { c.Chains[0].RPCURL = "" }, want: "RPCURL"},
		{name: "bad RPC scheme", modify: func(c *Config) { c.Chains[0].RPCURL = "ftp://example.com" }, want: "http"},
		{name: "missing token", modify: func(c *Config) { c.Chains[0].TokenAddress = "" }, want: "TokenAddress"},
		{name: "invalid token", modify: func(c *Config) { c.Chains[0].TokenAddress = "not-an-address" }, want: "TokenAddress"},
		{name: "zero token", modify: func(c *Config) { c.Chains[0].TokenAddress = "0x0000000000000000000000000000000000000000" }, want: "zero"},
		{name: "duplicate chain", modify: func(c *Config) {
			c.Chains = append(c.Chains, c.Chains[0])
		}, want: "duplicate"},
		{name: "negative poll", modify: func(c *Config) { c.PollInterval = -time.Second }, want: "PollInterval"},
		{name: "negative stagger", modify: func(c *Config) { c.StaggerDelay = -time.Second }, want: "StaggerDelay"},
		{name: "bad jitter", modify: func(c *Config) { c.PollJitter = 1.1 }, want: "PollJitter"},
		{name: "bad timestamp mode", modify: func(c *Config) { c.TimestampMode = "headers" }, want: "TimestampMode"},
		{name: "bad range", modify: func(c *Config) {
			c.BlockRange, c.MinBlockRange, c.MaxBlockRange = 100, 10, 50
		}, want: "BlockRange"},
		{name: "chain range above chain max", modify: func(c *Config) {
			c.MinBlockRange = 1
			c.MaxBlockRange = 1000
			c.BlockRange = 100
			c.Chains[0].MaxBlockRange = 50
		}, want: "Chains[0].BlockRange"},
		{name: "chain max below min", modify: func(c *Config) {
			c.MinBlockRange = 10
			c.Chains[0].MaxBlockRange = 5
		}, want: "Chains[0].MaxBlockRange"},
		{name: "bad thresholds", modify: func(c *Config) {
			c.GrowThreshold, c.ShrinkThreshold = 100, 50
		}, want: "threshold"},
		{name: "missing provider", modify: func(c *Config) {
			c.Providers = map[string]ProviderConfig{
				"infura":  {},
				"alchemy": {},
			}
			c.Chains[0].Provider = "does-not-exist"
		}, want: "provider"},
		{name: "ambiguous provider", modify: func(c *Config) {
			c.Providers = map[string]ProviderConfig{
				"infura":  {},
				"alchemy": {},
			}
		}, want: "Provider"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.modify(&cfg)
			_, err := normalizeConfig(cfg)
			if err == nil {
				t.Fatal("normalizeConfig() error = nil, want error")
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tt.want)) {
				t.Fatalf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestNormalizeConfigSingleProviderIsShared(t *testing.T) {
	cfg := validConfig()
	cfg.Providers = map[string]ProviderConfig{"infura": {}}
	cfg.Chains = append(cfg.Chains, ChainConfig{
		ChainID:      137,
		Name:         "Polygon",
		RPCURL:       "https://polygon.example/v3/key",
		TokenAddress: "0xc2132D05D31c914a87C6611C10748AEb04B58e8F",
	})
	got, err := normalizeConfig(cfg)
	if err != nil {
		t.Fatalf("normalizeConfig() error = %v", err)
	}
	if got.chains[0].provider != "infura" || got.chains[1].provider != "infura" {
		t.Fatalf("provider selection = %q, %q, want both infura", got.chains[0].provider, got.chains[1].provider)
	}
}

func TestNormalizeConfigPresetName(t *testing.T) {
	cfg := validConfig()
	cfg.Chains[0].Name = ""
	got, err := normalizeConfig(cfg)
	if err != nil {
		t.Fatalf("normalizeConfig() error = %v", err)
	}
	if got.chains[0].name != "Ethereum" {
		t.Fatalf("Name = %q, want Ethereum", got.chains[0].name)
	}
}

func TestNormalizeConfigTokenOverrides(t *testing.T) {
	cfg := validConfig()
	decimals := uint8(18)
	cfg.Chains[0].TokenSymbol = "USDC"
	cfg.Chains[0].TokenDecimals = &decimals
	got, err := normalizeConfig(cfg)
	if err != nil {
		t.Fatalf("normalizeConfig() error = %v", err)
	}
	if got.chains[0].symbol != "USDC" {
		t.Errorf("Symbol = %q, want USDC", got.chains[0].symbol)
	}
	if got.chains[0].decimals == nil || *got.chains[0].decimals != 18 {
		t.Errorf("Decimals = %v, want 18", got.chains[0].decimals)
	}
}

func TestNormalizeConfigRejectsInvalidProviderLimiter(t *testing.T) {
	cfg := validConfig()
	cfg.Providers = map[string]ProviderConfig{
		"infura": {
			CreditsPerSecond:  500,
			CreditBurst:       100,
			DefaultCreditCost: 255,
		},
	}
	cfg.Chains[0].Provider = "infura"
	if _, err := normalizeConfig(cfg); err == nil {
		t.Fatal("normalizeConfig() error = nil, want provider validation error")
	}
}

func TestNormalizeConfigAcceptsTronBase58Token(t *testing.T) {
	cfg := validConfig()
	cfg.Chains[0] = ChainConfig{
		ChainID:      chain.TronChainID,
		Name:         "Tron",
		RPCURL:       "https://tron.example/jsonrpc",
		TokenAddress: "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
	}
	got, err := normalizeConfig(cfg)
	if err != nil {
		t.Fatalf("normalizeConfig() error = %v", err)
	}
	want := common.HexToAddress("0xa614f803b6fd780986a42c78ec9c7f77e6ded13c")
	if got.chains[0].token != want {
		t.Fatalf("token = %s, want %s", got.chains[0].token, want)
	}
}

func TestNormalizeConfigPerChainTimestampMode(t *testing.T) {
	cfg := validConfig()
	cfg.TimestampMode = TimestampBlock
	cfg.Chains[0].TimestampMode = TimestampNone
	got, err := normalizeConfig(cfg)
	if err != nil {
		t.Fatalf("normalizeConfig() error = %v", err)
	}
	if got.chains[0].mode != TimestampNone {
		t.Fatalf("chain timestamp mode = %q, want none", got.chains[0].mode)
	}
	if got.timestampMode != TimestampBlock {
		t.Fatalf("global timestamp mode = %q, want block", got.timestampMode)
	}
}
