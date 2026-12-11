package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	monitor "github.com/xyjlk/go-usdt-monitor"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gateway.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadConfigAppliesDefaultsAndMetadata(t *testing.T) {
	path := writeConfig(t, `{
		"chains": [
			{
				"chainId": 1,
				"rpcUrl": "https://mainnet.example/v3/key",
				"tokenAddress": "0xdAC17F958D2ee523a2206206994597C13D831ec7"
			}
		]
	}`)

	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if cfg.Listen != defaultListen {
		t.Fatalf("Listen = %q, want %q", cfg.Listen, defaultListen)
	}
	if len(cfg.Chains) != 1 || cfg.Chains[0].Name != "Ethereum" {
		t.Fatalf("Chains = %#v", cfg.Chains)
	}
	if cfg.Chains[0].TokenAddress != "0xdAC17F958D2ee523a2206206994597C13D831ec7" {
		t.Fatalf("TokenAddress = %q", cfg.Chains[0].TokenAddress)
	}
	if cfg.Monitor.PollInterval != 3*time.Minute {
		t.Fatalf("PollInterval = %s, want 3m", cfg.Monitor.PollInterval)
	}
	if cfg.Monitor.BlockRange != 2000 || cfg.Monitor.MaxBlockRange != 10000 {
		t.Fatalf("BlockRange = %d/%d, want 2000/10000", cfg.Monitor.BlockRange, cfg.Monitor.MaxBlockRange)
	}
	if cfg.Monitor.GrowThreshold != 5000 || cfg.Monitor.ShrinkThreshold != 10000 {
		t.Fatalf("thresholds = %d/%d, want 5000/10000", cfg.Monitor.GrowThreshold, cfg.Monitor.ShrinkThreshold)
	}
	if cfg.Monitor.StaggerDelay != time.Second {
		t.Fatalf("StaggerDelay = %s, want 1s", cfg.Monitor.StaggerDelay)
	}
	if cfg.Monitor.Chains[0].TimestampMode != monitor.TimestampAuto {
		t.Fatalf("Ethereum TimestampMode = %q, want auto", cfg.Monitor.Chains[0].TimestampMode)
	}
}

func TestLoadConfigParsesDurationsAndProviders(t *testing.T) {
	path := writeConfig(t, `{
		"listen": "127.0.0.1:9090",
		"pollInterval": "3m",
		"staggerDelay": 0.5,
		"requestTimeout": "5s",
		"pollJitter": 0.25,
		"providers": {
			"infura": {
				"requestsPerSecond": 10,
				"requestBurst": 1,
				"minRequestInterval": "1s",
				"creditsPerSecond": 500,
				"creditWindow": "1s",
				"creditSafetyFactor": 0.8,
				"defaultCreditCost": 80,
				"creditCosts": {"eth_getLogs": 255}
			}
		},
		"chains": [
			{
				"chainId": 1,
				"rpcUrl": "https://mainnet.example/v3/key",
				"tokenAddress": "0xdAC17F958D2ee523a2206206994597C13D831ec7",
				"provider": "infura",
				"timestampMode": "block"
			}
		]
	}`)

	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if cfg.Listen != "127.0.0.1:9090" {
		t.Fatalf("Listen = %q", cfg.Listen)
	}
	if cfg.Monitor.PollInterval != 3*time.Minute {
		t.Fatalf("PollInterval = %s", cfg.Monitor.PollInterval)
	}
	if cfg.Monitor.StaggerDelay != 500*time.Millisecond {
		t.Fatalf("StaggerDelay = %s", cfg.Monitor.StaggerDelay)
	}
	if cfg.Monitor.RequestTimeout != 5*time.Second {
		t.Fatalf("RequestTimeout = %s", cfg.Monitor.RequestTimeout)
	}
	if cfg.Monitor.PollJitter != 0.25 {
		t.Fatalf("PollJitter = %v", cfg.Monitor.PollJitter)
	}
	if got := cfg.Monitor.Chains[0].TimestampMode; got != monitor.TimestampBlock {
		t.Fatalf("TimestampMode = %q, want block", got)
	}
	provider, ok := cfg.Monitor.Providers["infura"]
	if !ok {
		t.Fatal("infura provider missing")
	}
	if provider.MinRequestInterval != time.Second {
		t.Fatalf("MinRequestInterval = %s", provider.MinRequestInterval)
	}
	if provider.CreditCosts["eth_getLogs"] != 255 {
		t.Fatalf("CreditCosts = %#v", provider.CreditCosts)
	}
}

func TestTimestampModeDefaultsAndOverrides(t *testing.T) {
	base := `{
		"chains": [
			{"chainId": 1, "rpcUrl": "https://eth.example", "tokenAddress": "0xdAC17F958D2ee523a2206206994597C13D831ec7"},
			{"chainId": 137, "rpcUrl": "https://polygon.example", "tokenAddress": "0xc2132D05D31c914a87C6611C10748AEb04B58e8F"},
			{"chainId": 42161, "rpcUrl": "https://arbitrum.example", "tokenAddress": "0xFd086bC7CD5C481DCC9C85ebE478A1C0b69FCbb9"},
			{"chainId": 728126428, "rpcUrl": "https://tron.example/jsonrpc", "tokenAddress": "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"}
		]
	}`

	cfg, err := loadConfig(writeConfig(t, base))
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	want := []monitor.TimestampMode{
		monitor.TimestampAuto,
		monitor.TimestampNone,
		monitor.TimestampNone,
		monitor.TimestampAuto,
	}
	for i, mode := range want {
		if got := cfg.Monitor.Chains[i].TimestampMode; got != mode {
			t.Fatalf("chains[%d] TimestampMode = %q, want %q", i, got, mode)
		}
	}

	global := `{
		"timestampMode": "none",
		"chains": [
			{"chainId": 1, "rpcUrl": "https://eth.example", "tokenAddress": "0xdAC17F958D2ee523a2206206994597C13D831ec7", "timestampMode": "auto"},
			{"chainId": 137, "rpcUrl": "https://polygon.example", "tokenAddress": "0xc2132D05D31c914a87C6611C10748AEb04B58e8F"}
		]
	}`
	cfg, err = loadConfig(writeConfig(t, global))
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if cfg.Monitor.Chains[0].TimestampMode != monitor.TimestampAuto {
		t.Fatalf("chain override = %q, want auto", cfg.Monitor.Chains[0].TimestampMode)
	}
	if cfg.Monitor.Chains[1].TimestampMode != monitor.TimestampNone {
		t.Fatalf("global default = %q, want none", cfg.Monitor.Chains[1].TimestampMode)
	}

	invalid := `{
		"chains": [
			{"chainId": 1, "rpcUrl": "https://eth.example", "tokenAddress": "0xdAC17F958D2ee523a2206206994597C13D831ec7", "timestampMode": "sometimes"}
		]
	}`
	if _, err := loadConfig(writeConfig(t, invalid)); err == nil {
		t.Fatal("loadConfig() error = nil, want invalid timestampMode error")
	}
}

func TestChainBlockRangeOverrides(t *testing.T) {
	path := writeConfig(t, `{
		"blockRange": 2000,
		"maxBlockRange": 10000,
		"chains": [
			{"chainId": 1, "rpcUrl": "https://eth.example", "tokenAddress": "0xdAC17F958D2ee523a2206206994597C13D831ec7"},
			{"chainId": 728126428, "rpcUrl": "https://tron.example/jsonrpc", "tokenAddress": "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "blockRange": 100, "maxBlockRange": 100},
			{"chainId": 137, "rpcUrl": "https://polygon.example", "tokenAddress": "0xc2132D05D31c914a87C6611C10748AEb04B58e8F", "maxBlockRange": 500}
		]
	}`)

	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	want := [][2]uint64{{2000, 10000}, {100, 100}, {500, 500}}
	for i, ranges := range want {
		got := [2]uint64{cfg.Monitor.Chains[i].BlockRange, cfg.Monitor.Chains[i].MaxBlockRange}
		if got != ranges {
			t.Fatalf("chains[%d] range = %v, want %v", i, got, ranges)
		}
	}
}

func TestLoadConfigExpandsEnvironment(t *testing.T) {
	t.Setenv("GATEWAY_TEST_RPC_URL", "https://mainnet.example/v3/secret")
	path := writeConfig(t, `{
		"chains": [
			{
				"chainId": 1,
				"rpcUrl": "${GATEWAY_TEST_RPC_URL}",
				"tokenAddress": "0xdAC17F958D2ee523a2206206994597C13D831ec7"
			}
		]
	}`)

	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if got := cfg.Monitor.Chains[0].RPCURL; got != "https://mainnet.example/v3/secret" {
		t.Fatalf("RPCURL = %q", got)
	}
}

func TestLoadConfigReportsMissingEnvironment(t *testing.T) {
	const name = "GATEWAY_TEST_MISSING_VARIABLE"
	os.Unsetenv(name)
	path := writeConfig(t, `{
		"chains": [
			{
				"chainId": 1,
				"rpcUrl": "${`+name+`}",
				"tokenAddress": "0xdAC17F958D2ee523a2206206994597C13D831ec7"
			}
		]
	}`)

	_, err := loadConfig(path)
	if err == nil || !strings.Contains(err.Error(), name) {
		t.Fatalf("loadConfig() error = %v, want missing environment variable", err)
	}
}

func TestLoadConfigRejectsUnknownFields(t *testing.T) {
	path := writeConfig(t, `{"chainz": [], "chains": []}`)
	if _, err := loadConfig(path); err == nil {
		t.Fatal("loadConfig() error = nil, want unknown field error")
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	t.Setenv("INFURA_API_KEY", "test-key")
	cfg, err := loadConfig("gateway.example.json")
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}
	if cfg.Listen != defaultListen {
		t.Fatalf("Listen = %q", cfg.Listen)
	}
	if len(cfg.Monitor.Chains) != 3 {
		t.Fatalf("chains = %d, want 3", len(cfg.Monitor.Chains))
	}
	if cfg.Monitor.Chains[0].RPCURL != "https://mainnet.infura.io/v3/test-key" {
		t.Fatalf("RPCURL = %q", cfg.Monitor.Chains[0].RPCURL)
	}
	if cfg.Monitor.Providers["infura"].MinRequestInterval != time.Second {
		t.Fatalf("MinRequestInterval = %s", cfg.Monitor.Providers["infura"].MinRequestInterval)
	}
	wantModes := []monitor.TimestampMode{monitor.TimestampAuto, monitor.TimestampNone, monitor.TimestampNone}
	for i, mode := range wantModes {
		if got := cfg.Monitor.Chains[i].TimestampMode; got != mode {
			t.Fatalf("chains[%d] TimestampMode = %q, want %q", i, got, mode)
		}
	}
	if cfg.Monitor.Chains[0].BlockRange != 2000 || cfg.Monitor.Chains[0].MaxBlockRange != 10000 {
		t.Fatalf("chain range = %d/%d", cfg.Monitor.Chains[0].BlockRange, cfg.Monitor.Chains[0].MaxBlockRange)
	}
}

func TestBuildConfigValidation(t *testing.T) {
	tests := []struct {
		name    string
		config  fileConfig
		wantErr string
	}{
		{
			name:    "no chains",
			config:  fileConfig{},
			wantErr: "at least one entry",
		},
		{
			name: "invalid listen",
			config: fileConfig{Listen: "not-a-host:port", Chains: []fileChain{{
				ChainID:      1,
				RPCURL:       "https://example.test",
				TokenAddress: "0xdAC17F958D2ee523a2206206994597C13D831ec7",
			}}},
			wantErr: "invalid listen",
		},
		{
			name: "missing rpc url",
			config: fileConfig{Chains: []fileChain{{
				ChainID:      1,
				TokenAddress: "0xdAC17F958D2ee523a2206206994597C13D831ec7",
			}}},
			wantErr: "rpcUrl is required",
		},
		{
			name: "missing token address",
			config: fileConfig{Chains: []fileChain{{
				ChainID: 1,
				RPCURL:  "https://example.test",
			}}},
			wantErr: "tokenAddress is required",
		},
		{
			name: "invalid timestamp mode",
			config: fileConfig{
				TimestampMode: "sometimes",
				Chains: []fileChain{{
					ChainID:      1,
					RPCURL:       "https://example.test",
					TokenAddress: "0xdAC17F958D2ee523a2206206994597C13D831ec7",
				}},
			},
			wantErr: "timestampMode",
		},
		{
			name: "empty provider name",
			config: fileConfig{
				Providers: map[string]fileProvider{" ": {}},
				Chains: []fileChain{{
					ChainID:      1,
					RPCURL:       "https://example.test",
					TokenAddress: "0xdAC17F958D2ee523a2206206994597C13D831ec7",
				}},
			},
			wantErr: "provider names",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := test.config.build()
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("build() error = %v, want substring %q", err, test.wantErr)
			}
		})
	}
}
