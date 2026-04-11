package pool

import (
	"bytes"
	"sync"

	"github.com/ethereum/go-ethereum/common"
)

// Registry 持有所有已知池子，提供线程安全的读写访问。
//
// 设计要点：
//   - pools 以池子地址为 key，用于 Swap 事件到达时的 O(1) 查找。
//   - pairIndex 以规范化的 token 对为 key，只保留同一对 token 中费率最低的池子，
//     用于套利路径枚举时快速找到最优池。
type Registry struct {
	mu    sync.RWMutex
	pools map[common.Address]*Pool // key: 池子地址

	// pairIndex: [40]byte（两个 20 字节地址按字节序拼接，小地址在前）→ 费率最低的池子。
	// 使用固定长度数组作为 map key，避免字符串拼接和 hex 转换的内存分配。
	pairIndex map[[40]byte]*Pool

	// tokens 是所有已知代币地址的有序列表，供套利引擎枚举三元路径使用。
	tokens []common.Address
}

// NewRegistry 创建一个空的 Registry。
func NewRegistry() *Registry {
	return &Registry{
		pools:     make(map[common.Address]*Pool),
		pairIndex: make(map[[40]byte]*Pool),
	}
}

// Add 向 Registry 插入一个池子。
// 若同一 token 对已有池子，只有当新池子费率更低时才替换 pairIndex 中的记录。
func (r *Registry) Add(p *Pool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.pools[p.Address] = p

	key := pairKey(p.Token0, p.Token1)
	if existing, ok := r.pairIndex[key]; !ok || p.Fee < existing.Fee {
		r.pairIndex[key] = p
	}

	r.ensureToken(p.Token0)
	r.ensureToken(p.Token1)
}

// Get 按地址返回池子，不存在时返回 nil。
func (r *Registry) Get(addr common.Address) *Pool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.pools[addr]
}

// Addresses 返回所有已知池子的地址列表。
func (r *Registry) Addresses() []common.Address {
	r.mu.RLock()
	defer r.mu.RUnlock()
	addrs := make([]common.Address, 0, len(r.pools))
	for a := range r.pools {
		addrs = append(addrs, a)
	}
	return addrs
}

// Tokens 返回所有已知代币地址的副本。
func (r *Registry) Tokens() []common.Address {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cp := make([]common.Address, len(r.tokens))
	copy(cp, r.tokens)
	return cp
}

// BestPool 返回 tokenIn→tokenOut 方向上费率最低的池子，以及兑换方向 zeroForOne。
//
// zeroForOne 由 token 地址字节序决定：Uniswap V3 规定 token0 < token1（按 uint160 大小，
// 即 [20]byte 字节序），若 tokenIn 字节值更小，则 zeroForOne=true（用 token0 换 token1）。
// 返回 (nil, false) 表示不存在对应池子。
func (r *Registry) BestPool(tokenIn, tokenOut common.Address) (*Pool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	key := pairKey(tokenIn, tokenOut)
	p, ok := r.pairIndex[key]
	if !ok {
		return nil, false
	}
	// bytes.Compare 替代 hex 字符串比较，避免分配，结果等价（地址为大端 uint160）
	zeroForOne := bytes.Compare(tokenIn[:], tokenOut[:]) < 0
	return p, zeroForOne
}

// FindPool 按两个代币地址（顺序无关）查找最优池，供 gas 成本换算使用。
func (r *Registry) FindPool(a, b common.Address) *Pool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.pairIndex[pairKey(a, b)]
}

// ApplyEvent 将 Swap 事件应用到对应池子，更新其价格和流动性。
// 返回被更新的池子地址；若池子不在 Registry 中则返回零地址。
//
// 这里先用 RLock 查池子，再调用 Pool.Update（内部有自己的锁），
// 避免在 Registry 锁下长时间持锁。
func (r *Registry) ApplyEvent(ev *SwapEvent) common.Address {
	r.mu.RLock()
	p, ok := r.pools[ev.PoolAddress]
	r.mu.RUnlock()
	if !ok {
		return common.Address{}
	}
	p.Update(ev.SqrtPriceX96, ev.Liquidity)
	return ev.PoolAddress
}

// Len 返回已跟踪的池子数量。
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.pools)
}

// ensureToken 若 addr 尚未记录则追加到 tokens 列表。
// 调用方须持有 r.mu.Lock()。
func (r *Registry) ensureToken(addr common.Address) {
	for _, t := range r.tokens {
		if t == addr {
			return
		}
	}
	r.tokens = append(r.tokens, addr)
}

// pairKey 生成 token 对的规范 [40]byte key，与传入顺序无关。
// 字节值更小的地址放前 20 字节，保证 (A,B) 和 (B,A) 得到同一个 key。
// 使用固定数组而非 string，消除 map 查找时的内存分配。
func pairKey(a, b common.Address) [40]byte {
	var key [40]byte
	if bytes.Compare(a[:], b[:]) < 0 {
		copy(key[:20], a[:])
		copy(key[20:], b[:])
	} else {
		copy(key[:20], b[:])
		copy(key[20:], a[:])
	}
	return key
}
