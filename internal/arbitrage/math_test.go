package arbitrage

import (
	"math/big"
	"testing"
)

// sqrtPriceFromRatio 构造一个表示价格 token1/token0 = numer/denom 的 sqrtPriceX96 值。
// 计算方式：sqrtPriceX96 = sqrt(numer/denom) * 2^96
// 整数近似：sqrtPriceX96 = isqrt(numer * 2^192 / denom)
func sqrtPriceFromRatio(numer, denom int64) *big.Int {
	// price_q192 = numer * 2^192 / denom，先放大再开方，保留精度
	two192 := new(big.Int).Lsh(big.NewInt(1), 192)
	priceQ192 := new(big.Int).Mul(big.NewInt(numer), two192)
	priceQ192.Div(priceQ192, big.NewInt(denom))
	// sqrtPriceX96 = isqrt(price_q192)
	return new(big.Int).Sqrt(priceQ192)
}

func TestCalcAmountOut(t *testing.T) {
	t.Parallel()

	// 使用超大流动性，使滑点可忽略，专注于验证手续费扣除逻辑的精确性
	bigLiquidity := new(big.Int).Mul(big.NewInt(1e9), new(big.Int).Lsh(big.NewInt(1), 60)) // ~1e27

	tests := []struct {
		name         string
		amountIn     *big.Int
		sqrtPriceX96 *big.Int
		liquidity    *big.Int
		zeroForOne   bool
		fee          uint32
		// wantGT: 输出量必须大于此值
		wantGT *big.Int
		// wantLT: 输出量必须小于此值（扣费后必然小于输入量）
		wantLT *big.Int
	}{
		{
			name:         "1:1 价格, 0.3% 手续费, zeroForOne",
			amountIn:     big.NewInt(1e12),
			sqrtPriceX96: sqrtPriceFromRatio(1, 1),
			liquidity:    bigLiquidity,
			zeroForOne:   true,
			fee:          3000,
			// 扣 0.3% 手续费、忽略滑点，输出量 ≈ 0.997 * amountIn
			wantGT: big.NewInt(996e9), // > 996 * 1e9
			wantLT: big.NewInt(998e9), // < 998 * 1e9
		},
		{
			name:         "1:1 价格, 0.3% 手续费, oneForZero",
			amountIn:     big.NewInt(1e12),
			sqrtPriceX96: sqrtPriceFromRatio(1, 1),
			liquidity:    bigLiquidity,
			zeroForOne:   false,
			fee:          3000,
			wantGT:       big.NewInt(996e9),
			wantLT:       big.NewInt(998e9),
		},
		{
			name:         "1:1 价格, 0.05% 手续费, zeroForOne",
			amountIn:     big.NewInt(1e12),
			sqrtPriceX96: sqrtPriceFromRatio(1, 1),
			liquidity:    bigLiquidity,
			zeroForOne:   true,
			fee:          500,
			// 扣 0.05% 手续费：输出量 ≈ 0.9995 * amountIn
			wantGT: big.NewInt(9994e8), // > 999.4 * 1e9
			wantLT: big.NewInt(9996e8), // < 999.6 * 1e9
		},
		{
			name: "2:1 价格（每 token0 换 2 token1）, zeroForOne",
			// token1/token0 = 2 → sqrtPrice = sqrt(2) * Q96
			amountIn:     big.NewInt(1e12),
			sqrtPriceX96: sqrtPriceFromRatio(2, 1),
			liquidity:    bigLiquidity,
			zeroForOne:   true,
			fee:          3000,
			// 输出 token1 ≈ 2 * amountIn * 0.997 = 1.994 * 1e12
			wantGT: big.NewInt(1993e9),
			wantLT: big.NewInt(1995e9),
		},
		{
			name: "2:1 价格, oneForZero：输入 token1，输出 token0",
			// 同一池子：1 token0 = 2 token1，反向则 1 token1 = 0.5 token0
			amountIn:     big.NewInt(1e12),
			sqrtPriceX96: sqrtPriceFromRatio(2, 1),
			liquidity:    bigLiquidity,
			zeroForOne:   false,
			fee:          3000,
			// 输出 token0 ≈ 0.5 * amountIn * 0.997 = 0.4985 * 1e12
			wantGT: big.NewInt(498e9),
			wantLT: big.NewInt(499e9),
		},
		{
			name:         "输入为零，输出也应为零",
			amountIn:     big.NewInt(0),
			sqrtPriceX96: sqrtPriceFromRatio(1, 1),
			liquidity:    bigLiquidity,
			zeroForOne:   true,
			fee:          3000,
			wantGT:       big.NewInt(-1), // > -1，即 >= 0
			wantLT:       big.NewInt(1),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := CalcAmountOut(tc.amountIn, tc.sqrtPriceX96, tc.liquidity, tc.zeroForOne, tc.fee)
			if got == nil {
				t.Fatal("CalcAmountOut returned nil")
			}
			if got.Sign() < 0 {
				t.Errorf("CalcAmountOut returned negative: %s", got)
			}
			if got.Cmp(tc.wantGT) <= 0 {
				t.Errorf("output %s not > %s", got, tc.wantGT)
			}
			if got.Cmp(tc.wantLT) >= 0 {
				t.Errorf("output %s not < %s", got, tc.wantLT)
			}
		})
	}
}

func TestCalcAmountOut_FeeMonotonicity(t *testing.T) {
	t.Parallel()
	// 费率越高，输出量越少（单调性验证）
	liquidity := new(big.Int).Lsh(big.NewInt(1), 90)
	sqrtPrice := sqrtPriceFromRatio(1, 1)
	amountIn := big.NewInt(1e12)

	out500 := CalcAmountOut(amountIn, sqrtPrice, liquidity, true, 500)
	out3000 := CalcAmountOut(amountIn, sqrtPrice, liquidity, true, 3000)
	out10000 := CalcAmountOut(amountIn, sqrtPrice, liquidity, true, 10000)

	if out500.Cmp(out3000) <= 0 {
		t.Errorf("expected out500(%s) > out3000(%s)", out500, out3000)
	}
	if out3000.Cmp(out10000) <= 0 {
		t.Errorf("expected out3000(%s) > out10000(%s)", out3000, out10000)
	}
}

func TestCalcAmountOut_OutputLessThanInput(t *testing.T) {
	t.Parallel()
	// 1:1 价格下任何费率都必须使输出小于输入
	liquidity := new(big.Int).Lsh(big.NewInt(1), 90)
	sqrtPrice := sqrtPriceFromRatio(1, 1)
	amountIn := big.NewInt(1e15)

	out := CalcAmountOut(amountIn, sqrtPrice, liquidity, true, 500)
	if out.Cmp(amountIn) >= 0 {
		t.Errorf("output %s should be less than input %s", out, amountIn)
	}
}

func TestCalcOptimalInput(t *testing.T) {
	t.Parallel()

	// 构造一条亏损路径：三跳各收 0.3% 手续费，总损耗约 0.9%，任何投入量都不盈利。
	// 验证：二分搜索在无利可图时仍能正常返回，不崩溃，且结果在合法区间内。
	liquidity := new(big.Int).Lsh(big.NewInt(1), 90)
	sqrtPrice := sqrtPriceFromRatio(1, 1)

	hops := []hopParams{
		{sqrtPriceX96: sqrtPrice, liquidity: liquidity, zeroForOne: true, fee: 3000},
		{sqrtPriceX96: sqrtPrice, liquidity: liquidity, zeroForOne: true, fee: 3000},
		{sqrtPriceX96: sqrtPrice, liquidity: liquidity, zeroForOne: true, fee: 3000},
	}

	minInput := big.NewInt(1e12)
	maxInput := new(big.Int).Mul(big.NewInt(100), big.NewInt(1e18))

	optInput, optOutput := CalcOptimalInput(hops, minInput, maxInput)

	if optInput == nil || optOutput == nil {
		t.Fatal("CalcOptimalInput returned nil")
	}
	if optInput.Cmp(minInput) < 0 || optInput.Cmp(maxInput) > 0 {
		t.Errorf("optInput %s out of [%s, %s]", optInput, minInput, maxInput)
	}
	// 三跳各 0.3% 手续费，输出必然小于输入
	if optOutput.Cmp(optInput) >= 0 {
		t.Errorf("expected optOutput(%s) < optInput(%s) for loss-making path", optOutput, optInput)
	}
}

func TestScaleByDecimals(t *testing.T) {
	t.Parallel()

	// 基准：1e18（1 WMATIC），对应各精度代币的 1 个单位
	one18 := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)

	tests := []struct {
		name     string
		amount   *big.Int
		decimals int
		want     *big.Int
	}{
		{
			name:     "18位小数（WMATIC/WETH），结果不变",
			amount:   one18,
			decimals: 18,
			want:     one18,
		},
		{
			name:     "6位小数（USDC/USDT），1e18 → 1e6",
			amount:   one18,
			decimals: 6,
			want:     big.NewInt(1_000_000),
		},
		{
			name:     "6位小数，100e18 → 100e6",
			amount:   new(big.Int).Mul(big.NewInt(100), one18),
			decimals: 6,
			want:     big.NewInt(100_000_000),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := scaleByDecimals(tc.amount, tc.decimals)
			if got.Cmp(tc.want) != 0 {
				t.Errorf("scaleByDecimals(%s, %d) = %s, want %s",
					tc.amount, tc.decimals, got, tc.want)
			}
		})
	}
}
