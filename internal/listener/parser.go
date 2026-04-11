package listener

import (
	"fmt"
	"math/big"

	"github.com/aerodoge/drams/internal/pool"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

// swapEventTopic 是 Uniswap V3 Swap 事件的 topic0（事件签名的 keccak256 哈希）。
// keccak256("Swap(address,address,int256,int256,uint160,uint128,int24)")
// 订阅日志时以此作为过滤条件，只接收 Swap 事件，排除其他事件类型。
var swapEventTopic = common.HexToHash("0xc42079f94a6350d7e6235f29174924f928cc2ac818eb64fed8004e115fbcca67")

// ParseSwapLog 将以太坊原始日志解码为 SwapEvent。
//
// Uniswap V3 Swap 事件的 ABI 布局：
//
//	Topics[0] — 事件 selector（swapEventTopic）
//	Topics[1] — indexed: sender address
//	Topics[2] — indexed: recipient address
//
//	Data（非 indexed 字段，每个 32 字节对齐）：
//	  [0:32]   int256  amount0       — token0 的变化量（正=流入池子）
//	  [32:64]  int256  amount1       — token1 的变化量
//	  [64:96]  uint160 sqrtPriceX96  — 兑换后的新价格（我们需要这个）
//	  [96:128] uint128 liquidity     — 当前 tick 的活跃流动性（我们需要这个）
//	  [128:160] int24  tick          — 当前 tick 索引
//
// 套利计算只需要 sqrtPriceX96 和 liquidity，其余字段忽略。
func ParseSwapLog(log types.Log) (*pool.SwapEvent, error) {
	if len(log.Topics) < 1 || log.Topics[0] != swapEventTopic {
		return nil, fmt.Errorf("not a Swap event: topic0 = %s", log.Topics[0])
	}

	const minDataLen = 5 * 32 // 至少 5 个 32 字节字段
	if len(log.Data) < minDataLen {
		return nil, fmt.Errorf("swap event data too short: %d bytes", len(log.Data))
	}

	sqrtPriceX96 := new(big.Int).SetBytes(log.Data[64:96])
	liquidity := new(big.Int).SetBytes(log.Data[96:128])

	return &pool.SwapEvent{
		PoolAddress:  log.Address, // 日志的合约地址即池子地址
		SqrtPriceX96: sqrtPriceX96,
		Liquidity:    liquidity,
	}, nil
}
