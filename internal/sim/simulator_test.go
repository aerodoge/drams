package sim

import (
	"math/big"
	"testing"
)

func TestCalcGasCost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		baseFee     *big.Int // 单位：wei
		wantGasCost *big.Int // 预期总 gas 成本，单位：wei
	}{
		{
			name:    "baseFee 为零",
			baseFee: big.NewInt(0),
			// gasCost = 450_000 * (0 + 1_500_000_000) = 675_000_000_000_000
			wantGasCost: big.NewInt(675_000_000_000_000),
		},
		{
			name:    "baseFee 30 gwei",
			baseFee: big.NewInt(30_000_000_000),
			// gasCost = 450_000 * (30e9 + 1.5e9) = 450_000 * 31.5e9 = 14_175_000_000_000_000
			wantGasCost: big.NewInt(14_175_000_000_000_000),
		},
		{
			name:    "baseFee 100 gwei",
			baseFee: big.NewInt(100_000_000_000),
			// gasCost = 450_000 * (100e9 + 1.5e9) = 450_000 * 101.5e9 = 45_675_000_000_000_000
			wantGasCost: big.NewInt(45_675_000_000_000_000),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := CalcGasCost(tc.baseFee)
			if got.Cmp(tc.wantGasCost) != 0 {
				t.Errorf("CalcGasCost(%s) = %s, want %s", tc.baseFee, got, tc.wantGasCost)
			}
		})
	}
}

func TestIsProfitable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		grossPnL   *big.Int
		gasCostWei *big.Int
		wantProfit bool
		wantNetPnL *big.Int
	}{
		{
			name:       "盈利：毛利润 > gas 成本",
			grossPnL:   big.NewInt(1_000_000_000_000_000), // 0.001 MATIC
			gasCostWei: big.NewInt(675_000_000_000_000),   // 0.000675 MATIC
			wantProfit: true,
			wantNetPnL: big.NewInt(325_000_000_000_000),
		},
		{
			name:       "盈亏平衡：毛利润 == gas 成本 → 不盈利",
			grossPnL:   big.NewInt(675_000_000_000_000),
			gasCostWei: big.NewInt(675_000_000_000_000),
			wantProfit: false,
			wantNetPnL: big.NewInt(0),
		},
		{
			name:       "亏损：毛利润 < gas 成本",
			grossPnL:   big.NewInt(100_000_000_000_000),
			gasCostWei: big.NewInt(675_000_000_000_000),
			wantProfit: false,
			wantNetPnL: big.NewInt(-575_000_000_000_000),
		},
		{
			name:       "毛利润为负",
			grossPnL:   big.NewInt(-500_000),
			gasCostWei: big.NewInt(675_000_000_000_000),
			wantProfit: false,
			wantNetPnL: big.NewInt(-675_000_000_500_000), // -500_000 - 675_000_000_000_000
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			netPnL, profitable := IsProfitable(tc.grossPnL, tc.gasCostWei)
			if profitable != tc.wantProfit {
				t.Errorf("IsProfitable() profitable = %v, want %v", profitable, tc.wantProfit)
			}
			if netPnL.Cmp(tc.wantNetPnL) != 0 {
				t.Errorf("IsProfitable() netPnL = %s, want %s", netPnL, tc.wantNetPnL)
			}
		})
	}
}

func TestConvertGasCostToToken(t *testing.T) {
	t.Parallel()

	// 构造价格：1 MATIC = 2 USDC（忽略小数位差异，仅验证数学逻辑）
	// token1/token0 = 2，sqrtPriceX96 = sqrt(2) * 2^96
	two192 := new(big.Int).Lsh(big.NewInt(1), 192)
	priceQ192 := new(big.Int).Mul(big.NewInt(2), two192)
	sqrtPriceX96 := new(big.Int).Sqrt(priceQ192)
	liquidity := new(big.Int).Lsh(big.NewInt(1), 90)

	tests := []struct {
		name           string
		gasCostInMATIC *big.Int
		maticIsToken0  bool
		// 预期结果约为输入量的 wantApproxMultiplier/wantApproxDenom 倍
		wantApproxMultiplier int64
		wantApproxDenom      int64
	}{
		{
			name:                 "MATIC 是 token0，1 MATIC = 2 token1",
			gasCostInMATIC:       big.NewInt(1_000_000_000),
			maticIsToken0:        true,
			wantApproxMultiplier: 2,
			wantApproxDenom:      1,
		},
		{
			name:                 "MATIC 是 token1，2 token1 = 1 token0",
			gasCostInMATIC:       big.NewInt(1_000_000_000),
			maticIsToken0:        false,
			wantApproxMultiplier: 1,
			wantApproxDenom:      2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ConvertGasCostToToken(tc.gasCostInMATIC, sqrtPriceX96, liquidity, tc.maticIsToken0)

			expected := new(big.Int).Mul(tc.gasCostInMATIC, big.NewInt(tc.wantApproxMultiplier))
			expected.Div(expected, big.NewInt(tc.wantApproxDenom))

			// 允许 1% 的误差，容忍整数除法的精度损失
			tolerance := new(big.Int).Div(expected, big.NewInt(100))
			diff := new(big.Int).Sub(got, expected)
			diff.Abs(diff)
			if diff.Cmp(tolerance) > 0 {
				t.Errorf("ConvertGasCostToToken() = %s, want ~%s (±1%%)", got, expected)
			}
		})
	}
}
