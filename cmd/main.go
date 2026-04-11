package main

import (
	"context"
	"fmt"
	"log"
	"math/big"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"

	"github.com/aerodoge/drams/internal/arbitrage"
	"github.com/aerodoge/drams/internal/config"
	"github.com/aerodoge/drams/internal/listener"
	"github.com/aerodoge/drams/internal/logger"
	"github.com/aerodoge/drams/internal/pool"
	"github.com/aerodoge/drams/internal/sim"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("fatal: %v", err)
	}
}

func run() error {
	cfgPath := "config.yaml"
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	lg := logger.New()

	// 预计发现的池子数 = token 两两组合数 × 费率档数
	lg.Info("drams starting",
		"pools_expected", len(cfg.Tokens)*(len(cfg.Tokens)-1)/2*len(cfg.UniswapV3.FeeTiers))

	// 一次遍历同时构建三张映射表和找到 WMATIC 地址，避免多次线性扫描
	symbols := make(map[common.Address]string, len(cfg.Tokens)) // 地址 → 代币符号，用于日志可读性
	decimals := make(map[common.Address]int, len(cfg.Tokens))   // 地址 → 小数位数，供 arbitrage engine 缩放输入范围
	maticAddr := ""                                             // WMATIC 合约地址，供 simulator 做 gas 成本单位换算
	for _, t := range cfg.Tokens {
		addr := common.HexToAddress(t.Address)
		symbols[addr] = t.Symbol
		decimals[addr] = t.Decimals
		if t.Symbol == "WMATIC" {
			maticAddr = t.Address
		}
	}
	if maticAddr == "" {
		return fmt.Errorf("no WMATIC token found in config — required for gas cost conversion")
	}

	// Pool Discovery 阶段：启动时通过 WebSocket 一次性查询 Factory 合约，
	// 获取所有池子的初始状态。后续状态更新完全依赖链上 Swap 事件，不再主动 RPC 查询。
	discoveryClient, err := ethclient.Dial(cfg.RPC.WSURL)
	if err != nil {
		return fmt.Errorf("dial for discovery: %w", err)
	}
	defer discoveryClient.Close() // 无论成功还是出错，都确保连接被释放

	registry := pool.NewRegistry()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	lg.Info("discovering pools via factory…")
	if err := pool.Discover(ctx, discoveryClient, cfg, registry); err != nil {
		return fmt.Errorf("pool discovery: %w", err)
	}

	lg.Info("pool discovery complete", "pools", registry.Len())
	if registry.Len() == 0 {
		return fmt.Errorf("no pools discovered — check config tokens and fee tiers")
	}

	// config.Load 已验证格式合法，这里直接解析，不会失败
	minInput, _ := new(big.Int).SetString(cfg.Arbitrage.MinInputAmount, 10)
	maxInput, _ := new(big.Int).SetString(cfg.Arbitrage.MaxInputAmount, 10)

	// gasPrice 由 listener goroutine 在每个新区块头时原子更新，
	// simulator goroutine 在评估机会时原子读取，无需加锁。
	var gasPrice atomic.Pointer[big.Int]
	gasPrice.Store(new(big.Int)) // 默认零值，首个区块头到达前保守估算

	// 流水线 channel：
	//   swapEvents   — listener → pool updater，缓冲 1000 防止 Swap 高峰期丢事件
	//   poolUpdates  — pool updater → arbitrage engine，传递变动的池子地址
	//   opportunities — arbitrage engine → simulator，传递发现的套利机会
	swapEvents := make(chan *pool.SwapEvent, 1000)
	poolUpdates := make(chan common.Address, 100)
	opportunities := make(chan *arbitrage.Opportunity, 100)

	simulator := sim.NewSimulator(
		registry,
		func() *big.Int { return gasPrice.Load() },
		lg,
		maticAddr,
		symbols,
	)

	engine := arbitrage.NewEngine(registry, minInput, maxInput, decimals, opportunities, symbols, lg)
	lg.Info("arbitrage engine ready", "paths_enumerated", engine.Len())

	// goroutine 1：Pool Updater
	// 将 SwapEvent 应用到 registry，更新池子状态后将池子地址转发给 arbitrage engine。
	// 串行处理保证同一池子的事件不会并发写入。
	go func() {
		for ev := range swapEvents {
			addr := registry.ApplyEvent(ev)
			if addr == (common.Address{}) {
				continue
			}
			select {
			case poolUpdates <- addr:
			default:
				lg.Warn("pool update channel full, dropping", "pool", addr.Hex())
			}
		}
	}()

	// goroutine 2：Arbitrage Engine
	// 监听 poolUpdates，对涉及变动池子的路径重新计算套利机会。
	go engine.Run(poolUpdates)

	// goroutine 3：Simulator
	// 接收套利机会，叠加 gas 成本后判断净利润，盈利则打印日志。
	go func() {
		for opp := range opportunities {
			simulator.Process(opp)
		}
	}()

	// goroutine 4：WebSocket Listener（主阻塞 goroutine）
	// 订阅链上事件，内置指数退避重连，直到 ctx 取消或超出重试上限。
	wsClient := listener.NewClient(
		cfg.RPC.WSURL,
		registry,
		swapEvents,
		&gasPrice,
		lg,
		cfg.Reconnect.MaxRetries,
		cfg.Reconnect.InitialBackoffMS,
		cfg.Reconnect.MaxBackoffMS,
	)

	ingestErr := make(chan error, 1)
	go func() {
		ingestErr <- wsClient.Run(ctx)
	}()

	// 等待 SIGINT/SIGTERM 或 listener 致命错误
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-quit:
		lg.Info("shutting down", "signal", sig.String())
		cancel()
		return nil
	case err := <-ingestErr:
		if err != nil {
			lg.Error("listener failed", "error", err.Error())
			return err
		}
		return nil
	}
}
