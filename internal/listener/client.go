package listener

import (
	"context"
	"fmt"
	"math/big"
	"sync/atomic"
	"time"

	"github.com/aerodoge/drams/internal/logger"
	"github.com/aerodoge/drams/internal/pool"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
)

// Client 管理对 RPC 节点的 WebSocket 订阅，将解析后的事件投递到下游 channel。
//
// 维持两个并发订阅：
//  1. newHeads — 每个新区块头到达时更新 baseFee，供 gas 成本估算使用。
//  2. logs     — 过滤所有已知池子地址的 Swap 事件，驱动套利引擎重新评估。
type Client struct {
	wsURL      string
	registry   *pool.Registry
	events     chan<- *pool.SwapEvent
	gasPrice   *atomic.Pointer[big.Int] // 原子指针，保证跨 goroutine 的无锁读写
	log        *logger.Logger
	maxRetries int
	initBackMS int
	maxBackMS  int
}

// NewClient 创建 Client。gasPrice 由外部原子变量持有，每收到新区块头时更新。
func NewClient(
	wsURL string,
	registry *pool.Registry,
	events chan<- *pool.SwapEvent,
	gasPrice *atomic.Pointer[big.Int],
	log *logger.Logger,
	maxRetries, initBackMS, maxBackMS int,
) *Client {
	return &Client{
		wsURL:      wsURL,
		registry:   registry,
		events:     events,
		gasPrice:   gasPrice,
		log:        log,
		maxRetries: maxRetries,
		initBackMS: initBackMS,
		maxBackMS:  maxBackMS,
	}
}

// Run 建立连接并启动订阅，断线后自动重连，直到 ctx 取消或超过最大重试次数。
//
// 重连策略：指数退避（exponential backoff）。
// 每次重连失败后等待时间翻倍，上限为 maxBackMS，避免在节点故障期间频繁重试。
// 连接成功后重置 retries 和 backoff，确保临时断线不累积重试计数。
func (c *Client) Run(ctx context.Context) error {
	retries := 0
	backoff := time.Duration(c.initBackMS) * time.Millisecond

	for {
		if err := c.connectAndListen(ctx); err != nil {
			if ctx.Err() != nil {
				return nil // ctx 已取消，正常退出
			}
			retries++
			if retries > c.maxRetries {
				return fmt.Errorf("max reconnect retries (%d) exceeded: %w", c.maxRetries, err)
			}
			c.log.Warn("websocket disconnected, reconnecting",
				"retry", retries,
				"backoff_ms", backoff.Milliseconds(),
				"error", err.Error())

			// 等待退避时间，同时监听 ctx 取消
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(backoff):
			}

			backoff = min(backoff*2, time.Duration(c.maxBackMS)*time.Millisecond)
			continue
		}
		// 正常断开（ctx 取消），重置状态
		retries = 0
		backoff = time.Duration(c.initBackMS) * time.Millisecond
	}
}

// connectAndListen 建立一次 WebSocket 连接，启动两个订阅并进入事件循环。
// 任意订阅出错或 ctx 取消时返回，由 Run 决定是否重连。
func (c *Client) connectAndListen(ctx context.Context) error {
	client, err := ethclient.DialContext(ctx, c.wsURL)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer client.Close()

	c.log.Info("websocket connected", "url", c.wsURL)

	// 订阅新区块头，用于实时获取 baseFee
	headCh := make(chan *types.Header, 10)
	headSub, err := client.SubscribeNewHead(ctx, headCh)
	if err != nil {
		return fmt.Errorf("subscribe newHeads: %w", err)
	}
	defer headSub.Unsubscribe()

	// 订阅所有已知池子的 Swap 日志
	logCh := make(chan types.Log, 1000)
	logSub, logQuery, err := c.subscribeSwapLogs(ctx, client, logCh)
	if err != nil {
		return fmt.Errorf("subscribe logs: %w", err)
	}
	defer logSub.Unsubscribe()

	_ = logQuery // 保留供未来断线重订阅时复用 query 条件

	// 单一 select 循环处理所有事件，避免引入额外 goroutine
	for {
		select {
		case <-ctx.Done():
			return nil

		case err := <-headSub.Err():
			return fmt.Errorf("head subscription: %w", err)

		case err := <-logSub.Err():
			return fmt.Errorf("log subscription: %w", err)

		case head := <-headCh:
			c.updateGasPrice(head)

		case log := <-logCh:
			c.handleLog(log)
		}
	}
}

// subscribeSwapLogs 向节点订阅所有已知池子地址的 Swap 事件日志。
// Addresses 过滤 + Topics 过滤双重收窄，减少无关日志的网络传输。
func (c *Client) subscribeSwapLogs(ctx context.Context, client *ethclient.Client, ch chan types.Log) (ethereum.Subscription, ethereum.FilterQuery, error) {
	addrs := c.registry.Addresses()
	query := ethereum.FilterQuery{
		Addresses: addrs,
		Topics:    [][]common.Hash{{swapEventTopic}},
	}
	sub, err := client.SubscribeFilterLogs(ctx, query, ch)
	if err != nil {
		return nil, query, fmt.Errorf("subscribe filter logs: %w", err)
	}
	return sub, query, nil
}

// updateGasPrice 从区块头提取 baseFee 并原子地更新共享变量。
// 跳过 EIP-1559 之前的区块（baseFee 为 nil）。
func (c *Client) updateGasPrice(head *types.Header) {
	if head.BaseFee == nil {
		return
	}
	c.gasPrice.Store(new(big.Int).Set(head.BaseFee))
}

// handleLog 解析日志并投递到事件 channel。
// 使用非阻塞 select：channel 满时直接丢弃，避免阻塞事件循环造成后续日志积压。
func (c *Client) handleLog(log types.Log) {
	ev, err := ParseSwapLog(log)
	if err != nil {
		c.log.Debug("skipping non-swap log", "error", err.Error())
		return
	}

	select {
	case c.events <- ev:
	default:
		// channel 已满，丢弃本次事件，记录警告
		c.log.Warn("swap event channel full, dropping event", "pool", ev.PoolAddress.Hex())
	}
}
