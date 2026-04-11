package sim

import (
	"math/big"

	"github.com/aerodoge/drams/internal/arbitrage"
	"github.com/aerodoge/drams/internal/logger"
	"github.com/aerodoge/drams/internal/pool"
	"github.com/ethereum/go-ethereum/common"
)

const (
	// estimatedGasUnits 是三跳闪电贷套利交易的预估 gas 用量。
	// 实际交易包含：3 次 swap + 闪电贷回调 + 少量管理开销，约 450,000 gas。
	estimatedGasUnits = 450_000

	// tipGwei 是 EIP-1559 小费（priority fee），1.5 gwei，用于激励矿工优先打包。
	tipGwei = 1_500_000_000 // 1.5 gwei，单位 wei
)

// 以下包级变量仅作只读常量使用，任何代码都不得将其作为 big.Int 方法的接收者。
var (
	// simQ96 是 2^96，Uniswap V3 价格精度基数。
	simQ96 = new(big.Int).Lsh(big.NewInt(1), 96)
	// simTipWei 是 EIP-1559 小费（priority fee），1.5 gwei。
	simTipWei = big.NewInt(tipGwei)
	// simGasUnits 是三跳套利交易的预估 gas 用量。
	simGasUnits = big.NewInt(estimatedGasUnits)
)

// CalcGasCost 根据当前区块 baseFee 估算 gas 总成本（单位：MATIC wei）。
//
//	gasCost = estimatedGasUnits × (baseFeePerGas + tipGwei)
func CalcGasCost(baseFeePerGas *big.Int) *big.Int {
	gasPrice := new(big.Int).Add(baseFeePerGas, simTipWei)
	return gasPrice.Mul(gasPrice, simGasUnits)
}

// IsProfitable 计算扣除 gas 后的净利润，返回是否为正。
func IsProfitable(grossPnL, gasCostWei *big.Int) (netPnL *big.Int, profitable bool) {
	netPnL = new(big.Int).Sub(grossPnL, gasCostWei)
	return netPnL, netPnL.Sign() > 0
}

// ConvertGasCostToToken 将 MATIC 计价的 gas 成本换算成目标代币的等值金额。
//
// 套利路径的起始代币不一定是 MATIC，需要先把 gas 成本换算成同一单位才能
// 与毛利润比较。换算方式：用虚拟储备公式查询 MATIC/目标代币池的当前价格。
// 注意：这里不扣手续费，因为只是价格查询，不是真实 swap。
func ConvertGasCostToToken(gasCostInMATIC, sqrtPriceX96, liquidity *big.Int, maticIsToken0 bool) *big.Int {
	// 还原虚拟储备
	x := new(big.Int).Mul(liquidity, simQ96)
	x.Div(x, sqrtPriceX96)
	y := new(big.Int).Mul(liquidity, sqrtPriceX96)
	y.Div(y, simQ96)

	var reserveIn, reserveOut *big.Int
	if maticIsToken0 {
		reserveIn, reserveOut = x, y // MATIC 是 token0，输入 token0 换出 token1
	} else {
		reserveIn, reserveOut = y, x // MATIC 是 token1，输入 token1 换出 token0
	}

	// 恒积公式（不扣费）：amountOut = reserveOut × amountIn / (reserveIn + amountIn)
	numer := new(big.Int).Mul(reserveOut, gasCostInMATIC)
	denom := new(big.Int).Add(reserveIn, gasCostInMATIC)
	return numer.Div(numer, denom)
}

// Simulator 接收套利机会，叠加 gas 成本后判断是否真正盈利，盈利则打印日志。
type Simulator struct {
	registry  *pool.Registry
	gasPrice  func() *big.Int // 返回最新 baseFeePerGas 的函数，由外部原子变量提供
	log       *logger.Logger
	maticAddr common.Address            // WMATIC 合约地址，用于 gas 成本换算
	symbols   map[common.Address]string // 地址 → 代币符号，用于可读日志
}

// NewSimulator 创建 Simulator。
// gasPrice 是一个函数而非直接传值，确保每次 Process 调用时读取最新的 gas 价格。
// maticAddr 以十六进制字符串传入，内部转换为 common.Address 避免运行时重复转换。
func NewSimulator(
	registry *pool.Registry,
	gasPrice func() *big.Int,
	log *logger.Logger,
	maticAddr string,
	symbols map[common.Address]string,
) *Simulator {
	return &Simulator{
		registry:  registry,
		gasPrice:  gasPrice,
		log:       log,
		maticAddr: common.HexToAddress(maticAddr),
		symbols:   symbols,
	}
}

// Process 评估一个套利机会：计算 gas 成本，扣除后净利润为正才记录日志。
func (s *Simulator) Process(opp *arbitrage.Opportunity) {
	// gasPrice 在 main.go 中以 new(big.Int) 初始化，updateGasPrice 也只在非 nil 时 Store，
	// 因此 Load() 永远不会返回 nil，可直接使用。
	gasCostMATIC := CalcGasCost(s.gasPrice())

	// 将 gas 成本换算成路径起始代币的计价单位，才能与毛利润直接比较
	gasCostInInputToken := s.convertGasCost(gasCostMATIC, opp)

	netPnL, profitable := IsProfitable(opp.GrossPnL, gasCostInInputToken)
	if !profitable {
		return // 扣 gas 后亏损，丢弃
	}

	// 记录 gas 成本和净利润（保留 MATIC 计价，便于横向比较）
	opp.GasCostWei = gasCostMATIC
	opp.NetPnL = netPnL

	label := opp.Path.PathLabel(s.symbols)
	s.log.SimulatedTrade(
		label,
		opp.InputAmount.String(),
		opp.OutputAmount.String(),
		opp.GrossPnL.String(),
		opp.GasCostWei.String(),
		opp.NetPnL.String(),
	)
}

// convertGasCost 将 MATIC 计价的 gas 成本转换为套利路径起始代币的等值金额。
// 若起始代币本身就是 WMATIC，直接返回；若找不到换算池，保守地使用 MATIC 原始值。
func (s *Simulator) convertGasCost(gasCostMATIC *big.Int, opp *arbitrage.Opportunity) *big.Int {
	startToken := opp.Path.Tokens[0]
	if startToken == s.maticAddr {
		return gasCostMATIC // 起始代币即 MATIC，无需换算
	}

	p := s.registry.FindPool(s.maticAddr, startToken)
	if p == nil {
		// 找不到 MATIC/startToken 池，用 MATIC 原始成本作为保守上估
		s.log.Warn("no MATIC/inputToken pool found, using raw MATIC gas cost",
			"inputToken", startToken.Hex())
		return gasCostMATIC
	}

	state := p.Snapshot()
	maticIsToken0 := p.Token0 == s.maticAddr
	return ConvertGasCostToToken(gasCostMATIC, state.SqrtPriceX96, state.Liquidity, maticIsToken0)
}
