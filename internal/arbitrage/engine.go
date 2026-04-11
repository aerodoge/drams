package arbitrage

import (
	"math/big"
	"strings"
	"sync/atomic"

	"github.com/aerodoge/drams/internal/logger"
	"github.com/aerodoge/drams/internal/pool"
	"github.com/ethereum/go-ethereum/common"
)

// ref18 是 10^18，作为配置输入量的参考精度基准（WMATIC 18位小数）。
// 缩放公式：adjustedAmount = configAmount × 10^tokenDecimals / 10^18
var ref18 = new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)

// inputBounds 保存某个起始代币对应的已缩放输入量范围。
type inputBounds struct {
	min *big.Int
	max *big.Int
}

// Path 表示一条三跳套利环路：A → B → C → A。
// 环路起点和终点是同一种代币，输出量大于输入量即为盈利。
type Path struct {
	Pools      [3]*pool.Pool
	Tokens     [4]common.Address // Tokens[0] == Tokens[3]，构成环路
	ZeroForOne [3]bool           // 每跳的兑换方向（true = token0 换 token1）
}

// Opportunity 是一个已发现的套利机会，等待 Simulator 进一步评估 gas 成本。
type Opportunity struct {
	Path         Path
	InputAmount  *big.Int
	OutputAmount *big.Int
	GrossPnL     *big.Int // OutputAmount - InputAmount，尚未扣 gas
	GasCostWei   *big.Int // 由 Simulator 填入
	NetPnL       *big.Int // 由 Simulator 填入（GrossPnL - GasCostWei）
}

// PathLabel 生成可读的路径标签用于日志，例如 "WMATIC→USDC→WETH→WMATIC"。
func (p *Path) PathLabel(symbols map[common.Address]string) string {
	parts := make([]string, 4)
	for i, addr := range p.Tokens {
		if sym, ok := symbols[addr]; ok {
			parts[i] = sym
		} else {
			parts[i] = addr.Hex()[:8] // 地址未知时截取前 8 位
		}
	}
	return strings.Join(parts, "→")
}

// Engine 负责枚举三元套利路径，并在池子价格变动时触发重新计算。
//
// 设计思路：路径在启动时一次性枚举完毕（enumeratePaths），
// 运行时只需在 Run 循环中判断"变动的池子是否在某条路径上"，
// 有则重新 evaluate 该路径，无需全量扫描。
type Engine struct {
	registry *pool.Registry
	paths    []Path
	// boundsPerToken 按起始代币地址缓存缩放后的输入量范围，构造时一次性计算。
	// 避免 evaluate 热路径中重复做 big.Int 乘除法。
	boundsPerToken map[common.Address]inputBounds
	// fallbackBounds 用于 decimals 映射中未覆盖的代币（保守退化到原始范围）。
	fallbackBounds inputBounds
	out            chan<- *Opportunity
	symbols        map[common.Address]string
	log            *logger.Logger

	// 诊断计数器：统计评估次数和正毛利次数，每 10000 次触发一次日志快照。
	evalCount     atomic.Int64
	positiveCount atomic.Int64
}

// NewEngine 创建 Engine，并立即枚举所有可行的三元路径。
//
// decimals 是 token 地址 → 小数位数的映射，用于将 minInput/maxInput
// （以 18 位精度的 WMATIC wei 表示）缩放到各起始代币的实际单位。
func NewEngine(
	registry *pool.Registry,
	minInput, maxInput *big.Int,
	decimals map[common.Address]int,
	out chan<- *Opportunity,
	symbols map[common.Address]string,
	log *logger.Logger,
) *Engine {
	e := &Engine{
		registry:       registry,
		out:            out,
		symbols:        symbols,
		log:            log,
		fallbackBounds: inputBounds{min: minInput, max: maxInput},
	}

	// 为每个已知代币预计算缩放后的输入范围，构造时一次性完成。
	e.boundsPerToken = make(map[common.Address]inputBounds, len(decimals))
	for addr, dec := range decimals {
		e.boundsPerToken[addr] = inputBounds{
			min: scaleByDecimals(minInput, dec),
			max: scaleByDecimals(maxInput, dec),
		}
	}

	e.paths = e.enumeratePaths()
	return e
}

// scaleByDecimals 将以 18 位精度表示的金额转换为目标代币的 raw 单位。
//
//	result = amount × 10^decimals / 10^18
//
// 对 18 位代币（WMATIC、WETH）结果不变；对 6 位代币（USDC、USDT）缩小 10^12 倍。
func scaleByDecimals(amount *big.Int, decimals int) *big.Int {
	if decimals == 18 {
		return new(big.Int).Set(amount)
	}
	pow := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)
	result := new(big.Int).Mul(amount, pow)
	return result.Div(result, ref18)
}

// Len 返回已枚举的套利路径数量。
func (e *Engine) Len() int {
	return len(e.paths)
}

// Run 监听池子更新事件，对涉及该池子的每条路径重新评估套利机会。
// 阻塞运行直到 updates channel 关闭。
func (e *Engine) Run(updates <-chan common.Address) {
	for addr := range updates {
		for i := range e.paths {
			p := &e.paths[i]
			if poolInPath(p, addr) {
				e.evaluate(p)
			}
		}
	}
}

// enumeratePaths 枚举所有满足条件的三元环路 A→B→C→A。
//
// 枚举方式：对 n 个 token 做全排列（不重复选 3 个，顺序有意义），
// 检查每条腿（A→B、B→C、C→A）是否存在已知池子，全部存在才构成有效路径。
// 复杂度 O(n^3)，n=4 时共 24 条候选路径，可行路径视实际池子存在情况而定。
func (e *Engine) enumeratePaths() []Path {
	tokens := e.registry.Tokens()
	n := len(tokens)
	var paths []Path

	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if j == i {
				continue
			}
			for k := 0; k < n; k++ {
				if k == i || k == j {
					continue
				}
				pAB, dirAB := e.registry.BestPool(tokens[i], tokens[j])
				if pAB == nil {
					continue
				}
				pBC, dirBC := e.registry.BestPool(tokens[j], tokens[k])
				if pBC == nil {
					continue
				}
				pCA, dirCA := e.registry.BestPool(tokens[k], tokens[i])
				if pCA == nil {
					continue
				}
				paths = append(paths, Path{
					Pools:      [3]*pool.Pool{pAB, pBC, pCA},
					Tokens:     [4]common.Address{tokens[i], tokens[j], tokens[k], tokens[i]},
					ZeroForOne: [3]bool{dirAB, dirBC, dirCA},
				})
			}
		}
	}
	return paths
}

// evaluate 用二分搜索找到该路径的最优投入量，若毛利润为正则发送到下游。
//
// 输入量范围按起始代币的精度缩放，确保 USDC/USDT 起始路径使用合理的金额单位。
// 发送使用 select+default（非阻塞）：若下游 channel 满，直接丢弃本次机会，
// 避免阻塞 update 循环导致后续事件积压。
func (e *Engine) evaluate(p *Path) {
	// 取起始代币对应的输入范围，未登记的代币退化到原始范围
	bounds, ok := e.boundsPerToken[p.Tokens[0]]
	if !ok {
		bounds = e.fallbackBounds
	}

	hops := pathToHops(p)
	optInput, optOutput := CalcOptimalInput(hops, bounds.min, bounds.max)

	grossPnL := new(big.Int).Sub(optOutput, optInput)

	total := e.evalCount.Add(1)
	if grossPnL.Sign() > 0 {
		e.positiveCount.Add(1)
	}
	// 每 1000 次评估打印一次诊断快照，方便确认流水线是否正常工作
	if total%1000 == 0 {
		positive := e.positiveCount.Load()
		e.log.Info("arbitrage engine stats",
			"evaluations", total,
			"positive_gross_pnl", positive,
			"ratio_pct", positive*100/total,
		)
	}

	if grossPnL.Sign() <= 0 {
		return // 无套利空间，忽略
	}

	opp := &Opportunity{
		Path:         *p,
		InputAmount:  optInput,
		OutputAmount: optOutput,
		GrossPnL:     grossPnL,
	}

	select {
	case e.out <- opp:
	default:
		// channel 已满，丢弃本次机会，不阻塞
	}
}

// poolInPath 判断给定地址是否属于路径中的某个池子。
func poolInPath(p *Path, addr common.Address) bool {
	for _, pp := range p.Pools {
		if pp.Address == addr {
			return true
		}
	}
	return false
}

// pathToHops 将 Path 转换为数学层所需的 hopParams 切片。
// 通过 Snapshot() 获取各池子状态的一致快照，避免在计算中途状态被并发更新。
func pathToHops(p *Path) []hopParams {
	hops := make([]hopParams, 3)
	for i, pp := range p.Pools {
		state := pp.Snapshot()
		hops[i] = hopParams{
			sqrtPriceX96: state.SqrtPriceX96,
			liquidity:    state.Liquidity,
			zeroForOne:   p.ZeroForOne[i],
			fee:          pp.Fee,
		}
	}
	return hops
}
