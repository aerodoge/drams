package arbitrage

import "math/big"

// 以下包级变量仅作只读常量使用，任何代码都不得将其作为 big.Int 方法的接收者（receiver）。
// 违反此规则会静默修改全局状态，产生极难排查的 bug。
var (
	q96      = new(big.Int).Lsh(big.NewInt(1), 96) // 2^96，Uniswap V3 价格精度基数
	feeDenom = big.NewInt(1_000_000)               // 费率分母，费率单位为百万分之一
	deltaDiv = big.NewInt(1_000)                   // 二分搜索步长分母（mid 的 0.1%）
)

// hopParams 描述一跳兑换所需的最小参数集。
// 故意只包含数学计算所需的字段，不携带池子元数据，保持计算层的纯粹性。
type hopParams struct {
	sqrtPriceX96 *big.Int
	liquidity    *big.Int
	zeroForOne   bool
	fee          uint32 // 百万分之一，例如 3000 = 0.3%
}

// CalcAmountOut 计算单跳 Uniswap V3 兑换的输出量（简化单 tick 模型）。
//
// 核心原理：虚拟储备（Virtual Reserve）公式。
// Uniswap V3 在当前 tick 区间内可以等价为一个集中流动性的 AMM，
// 其虚拟储备可由 sqrtPriceX96 和 liquidity 还原：
//
//	x (token0 储备) = liquidity × 2^96 / sqrtPriceX96
//	y (token1 储备) = liquidity × sqrtPriceX96 / 2^96
//
// 再套用恒积公式（x * y = k）推导输出量：
//
//	amountInAfterFee = amountIn × (1_000_000 - fee) / 1_000_000
//	amountOut = reserveOut × amountInAfterFee / (reserveIn + amountInAfterFee)
//
// 简化假设：忽略跨 tick 的价格滑动，适用于中等规模的套利量级。
// 调用方不得修改传入的 big.Int 参数。
func CalcAmountOut(amountIn, sqrtPriceX96, liquidity *big.Int, zeroForOne bool, fee uint32) *big.Int {
	if amountIn.Sign() <= 0 {
		return new(big.Int)
	}

	// 还原虚拟储备
	x := new(big.Int).Mul(liquidity, q96)
	x.Div(x, sqrtPriceX96) // token0 储备

	y := new(big.Int).Mul(liquidity, sqrtPriceX96)
	y.Div(y, q96) // token1 储备

	// 扣除手续费
	feeNumer := new(big.Int).SetInt64(int64(1_000_000 - fee))
	amountInAfterFee := new(big.Int).Mul(amountIn, feeNumer)
	amountInAfterFee.Div(amountInAfterFee, feeDenom)

	// 根据兑换方向确定输入/输出储备
	var reserveIn, reserveOut *big.Int
	if zeroForOne {
		reserveIn, reserveOut = x, y // 用 token0 换 token1
	} else {
		reserveIn, reserveOut = y, x // 用 token1 换 token0
	}

	// 恒积公式推导输出量
	numer := new(big.Int).Mul(reserveOut, amountInAfterFee)
	denom := new(big.Int).Add(reserveIn, amountInAfterFee)
	return numer.Div(numer, denom)
}

// calcPathAmountOut 将多跳兑换串联：上一跳的输出作为下一跳的输入。
func calcPathAmountOut(amountIn *big.Int, hops []hopParams) *big.Int {
	amount := new(big.Int).Set(amountIn)
	for _, h := range hops {
		amount = CalcAmountOut(amount, h.sqrtPriceX96, h.liquidity, h.zeroForOne, h.fee)
		// 中间某跳输出为零说明流动性不足，整条路径无利可图，提前返回
		if amount.Sign() == 0 {
			return new(big.Int)
		}
	}
	return amount
}

// CalcOptimalInput 用二分搜索在 [minInput, maxInput] 区间内找到使净利润最大的投入量。
//
// 利润函数 P(x) = output(x) - x 对于 Uniswap V3 是凹函数（concave）：
//   - 投入量过小 → 绝对利润微薄，不够覆盖 gas
//   - 投入量过大 → 自己把价格打滑，边际收益递减
//
// 最优点满足 dOutput/dInput = 1（边际产出 = 边际成本）。
// 通过比较 mid 和 mid+delta 的输出差值与 delta 本身来判断是否过了最优点：
//   - marginalGain > delta：产出增速仍大于投入增速，最优点在右侧 → lo = mid
//   - marginalGain ≤ delta：已过最优点 → hi = mid
//
// 32 次迭代将区间收窄至 (maxInput-minInput)/2^32，精度对套利场景完全足够。
func CalcOptimalInput(hops []hopParams, minInput, maxInput *big.Int) (*big.Int, *big.Int) {
	lo := new(big.Int).Set(minInput)
	hi := new(big.Int).Set(maxInput)

	const iterations = 32
	for i := 0; i < iterations; i++ {
		mid := new(big.Int).Add(lo, hi)
		mid.Rsh(mid, 1) // mid = (lo + hi) / 2，位移比除法高效

		// delta ≈ 0.1% of mid，作为边际步长；最小为 1 防止除零
		delta := new(big.Int).Div(mid, deltaDiv)
		if delta.Sign() == 0 {
			delta = big.NewInt(1)
		}
		midPlusDelta := new(big.Int).Add(mid, delta)

		out1 := calcPathAmountOut(mid, hops)
		out2 := calcPathAmountOut(midPlusDelta, hops)

		// 边际收益 = out2 - out1；与边际成本 delta 比较
		marginalGain := new(big.Int).Sub(out2, out1)
		if marginalGain.Cmp(delta) > 0 {
			lo = mid // 仍有增益，向右搜索
		} else {
			hi = mid // 已过最优点，向左搜索
		}
	}

	optInput := new(big.Int).Add(lo, hi)
	optInput.Rsh(optInput, 1) // 取区间中点作为最终结果
	optOutput := calcPathAmountOut(optInput, hops)
	return optInput, optOutput
}
