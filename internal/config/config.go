package config

import (
	"fmt"
	"math/big"
	"os"

	"gopkg.in/yaml.v3"
)

type Config struct {
	RPC       RPCConfig       `yaml:"rpc"`
	Tokens    []TokenConfig   `yaml:"tokens"`
	UniswapV3 UniswapV3Config `yaml:"uniswap_v3"`
	Arbitrage ArbitrageConfig `yaml:"arbitrage"`
	Reconnect ReconnectConfig `yaml:"reconnect"`
}

type RPCConfig struct {
	WSURL string `yaml:"ws_url"`
}

type TokenConfig struct {
	Symbol   string `yaml:"symbol"`
	Address  string `yaml:"address"`
	Decimals int    `yaml:"decimals"`
}

type UniswapV3Config struct {
	FactoryAddress string   `yaml:"factory_address"`
	FeeTiers       []uint32 `yaml:"fee_tiers"` // Uniswap V3 费率为 uint24，不允许负值
}

type ArbitrageConfig struct {
	MinInputAmount string `yaml:"min_input_amount"`
	MaxInputAmount string `yaml:"max_input_amount"`
}

type ReconnectConfig struct {
	MaxRetries       int `yaml:"max_retries"`
	InitialBackoffMS int `yaml:"initial_backoff_ms"`
	MaxBackoffMS     int `yaml:"max_backoff_ms"`
}

// Load 从 path 读取 YAML 配置文件，支持通过环境变量 DRAMS_WS_URL 覆盖 ws_url。
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	if wsURL := os.Getenv("DRAMS_WS_URL"); wsURL != "" {
		cfg.RPC.WSURL = wsURL
	}

	if err := validate(&cfg); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	return &cfg, nil
}

// validate 对已解析的配置做语义校验，在 Load 内部调用。
func validate(cfg *Config) error {
	if cfg.RPC.WSURL == "" {
		return fmt.Errorf("rpc.ws_url is required (or set DRAMS_WS_URL env var)")
	}
	if len(cfg.Tokens) < 3 {
		return fmt.Errorf("at least 3 seed tokens required for triangle arbitrage, got %d", len(cfg.Tokens))
	}
	if cfg.UniswapV3.FactoryAddress == "" {
		return fmt.Errorf("uniswap_v3.factory_address is required")
	}
	if len(cfg.UniswapV3.FeeTiers) == 0 {
		return fmt.Errorf("uniswap_v3.fee_tiers must not be empty")
	}

	// 校验套利输入量范围：必须可解析为十进制大整数，且 min < max
	minInput, ok1 := new(big.Int).SetString(cfg.Arbitrage.MinInputAmount, 10)
	maxInput, ok2 := new(big.Int).SetString(cfg.Arbitrage.MaxInputAmount, 10)
	if !ok1 {
		return fmt.Errorf("arbitrage.min_input_amount %q is not a valid integer", cfg.Arbitrage.MinInputAmount)
	}
	if !ok2 {
		return fmt.Errorf("arbitrage.max_input_amount %q is not a valid integer", cfg.Arbitrage.MaxInputAmount)
	}
	if minInput.Sign() <= 0 {
		return fmt.Errorf("arbitrage.min_input_amount must be positive")
	}
	if minInput.Cmp(maxInput) >= 0 {
		return fmt.Errorf("arbitrage.min_input_amount must be less than max_input_amount")
	}

	return nil
}
