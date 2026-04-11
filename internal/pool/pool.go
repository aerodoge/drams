package pool

import (
	"math/big"
	"sync"

	"github.com/ethereum/go-ethereum/common"
)

// Pool 保存单个 Uniswap V3 池子的内存状态。
// 不可变字段（地址、代币、费率）在构造后不再修改，无需加锁，导出供外部直接读取。
// 可变字段（价格、流动性）设为私有，只能通过 Snapshot() / Update() 访问，强制走锁路径。
type Pool struct {
	Address common.Address
	Token0  common.Address
	Token1  common.Address
	Fee     uint32 // 单位：百万分之一，例如 3000 = 0.3%

	mu           sync.RWMutex
	sqrtPriceX96 *big.Int
	liquidity    *big.Int
}

// NewPool 构造一个 Pool，对初始价格和流动性做深拷贝。
func NewPool(address, token0, token1 common.Address, fee uint32, sqrtPriceX96, liquidity *big.Int) *Pool {
	return &Pool{
		Address:      address,
		Token0:       token0,
		Token1:       token1,
		Fee:          fee,
		sqrtPriceX96: new(big.Int).Set(sqrtPriceX96),
		liquidity:    new(big.Int).Set(liquidity),
	}
}

// State 是池子可变字段的时间点快照。
// 使用快照而非直接暴露字段，避免调用方在不持有锁的情况下读到撕裂数据（torn read）。
type State struct {
	SqrtPriceX96 *big.Int
	Liquidity    *big.Int
}

// Snapshot 返回池子当前可变状态的深拷贝。
// 深拷贝 big.Int 是必要的，否则调用方拿到的是指针，后续 Update 会悄悄改掉它的值。
func (p *Pool) Snapshot() State {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return State{
		SqrtPriceX96: new(big.Int).Set(p.sqrtPriceX96),
		Liquidity:    new(big.Int).Set(p.liquidity),
	}
}

// Update 原子地更新池子的价格和流动性。
// 同样深拷贝入参，防止调用方后续修改传入的 big.Int 影响池子状态。
func (p *Pool) Update(sqrtPriceX96, liquidity *big.Int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sqrtPriceX96 = new(big.Int).Set(sqrtPriceX96)
	p.liquidity = new(big.Int).Set(liquidity)
}

// SwapEvent 是从链上 Swap 日志解析出的最小数据集。
// 只保留套利计算需要的字段，忽略 amount0/amount1/tick 等。
type SwapEvent struct {
	PoolAddress  common.Address
	SqrtPriceX96 *big.Int
	Liquidity    *big.Int
}
