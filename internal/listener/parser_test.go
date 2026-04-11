package listener

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

// buildSwapLog 构造一个模拟 Uniswap V3 Swap 事件的 types.Log，用于测试。
// amount0、amount1 为有符号整数；sqrtPriceX96、liquidity、tick 按各自类型传入。
func buildSwapLog(
	poolAddr common.Address,
	sender, recipient common.Address,
	amount0, amount1 *big.Int,
	sqrtPriceX96 *big.Int,
	liquidity *big.Int,
	tick int32,
) types.Log {
	// ABI 编码非 indexed 字段：(int256, int256, uint160, uint128, int24)
	// 每个字段占 32 字节，右对齐
	data := make([]byte, 5*32)

	// int256 amount0（负数用补码表示）
	encodeInt256(data[0:32], amount0)
	// int256 amount1
	encodeInt256(data[32:64], amount1)
	// uint160 sqrtPriceX96
	encodeUint(data[64:96], sqrtPriceX96)
	// uint128 liquidity
	encodeUint(data[96:128], liquidity)
	// int24 tick（复用 int256 编码，高位符号扩展）
	tickBig := big.NewInt(int64(tick))
	encodeInt256(data[128:160], tickBig)

	return types.Log{
		Address: poolAddr,
		Topics: []common.Hash{
			swapEventTopic,
			common.BytesToHash(sender.Bytes()),
			common.BytesToHash(recipient.Bytes()),
		},
		Data: data,
	}
}

func encodeInt256(dst []byte, v *big.Int) {
	b := v.Bytes()
	if v.Sign() < 0 {
		// 补码：对绝对值取反后加 1（等价于 2^256 + v）
		twos := new(big.Int).Add(
			new(big.Int).Not(new(big.Int).Neg(v)),
			big.NewInt(1),
		)
		b = twos.Bytes()
		// 高位用 0xFF 填充，实现符号扩展
		for i := 0; i < 32-len(b); i++ {
			dst[i] = 0xFF
		}
		copy(dst[32-len(b):], b)
		return
	}
	encodeUint(dst, v)
}

func encodeUint(dst []byte, v *big.Int) {
	b := v.Bytes()
	copy(dst[32-len(b):], b) // 右对齐，高位补零
}

func TestParseSwapLog(t *testing.T) {
	t.Parallel()

	poolAddr := common.HexToAddress("0x1234000000000000000000000000000000000001")
	sender := common.HexToAddress("0xAAAA000000000000000000000000000000000001")
	recipient := common.HexToAddress("0xBBBB000000000000000000000000000000000002")

	sqrtPriceX96 := new(big.Int).Lsh(big.NewInt(1234567), 96)
	liquidity := new(big.Int).Mul(big.NewInt(9876), new(big.Int).Lsh(big.NewInt(1), 64))

	tests := []struct {
		name         string
		amount0      *big.Int
		amount1      *big.Int
		sqrtPriceX96 *big.Int
		liquidity    *big.Int
		tick         int32
		wantErr      bool
	}{
		{
			name:         "正数 amount",
			amount0:      big.NewInt(1_000_000),
			amount1:      big.NewInt(2_000_000),
			sqrtPriceX96: sqrtPriceX96,
			liquidity:    liquidity,
			tick:         12345,
		},
		{
			name:         "负数 amount0（zeroForOne 方向的兑换）",
			amount0:      big.NewInt(-500_000),
			amount1:      big.NewInt(499_000),
			sqrtPriceX96: sqrtPriceX96,
			liquidity:    liquidity,
			tick:         -100,
		},
		{
			name:         "超大数值",
			amount0:      new(big.Int).Lsh(big.NewInt(1), 100),
			amount1:      new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 100)),
			sqrtPriceX96: new(big.Int).Lsh(big.NewInt(1), 150),
			liquidity:    new(big.Int).Lsh(big.NewInt(1), 120),
			tick:         887272,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			log := buildSwapLog(poolAddr, sender, recipient, tc.amount0, tc.amount1, tc.sqrtPriceX96, tc.liquidity, tc.tick)

			got, err := ParseSwapLog(log)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ParseSwapLog() error = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}

			if got.PoolAddress != poolAddr {
				t.Errorf("PoolAddress: got %s, want %s", got.PoolAddress, poolAddr)
			}
			if got.SqrtPriceX96.Cmp(tc.sqrtPriceX96) != 0 {
				t.Errorf("SqrtPriceX96: got %s, want %s", got.SqrtPriceX96, tc.sqrtPriceX96)
			}
			if got.Liquidity.Cmp(tc.liquidity) != 0 {
				t.Errorf("Liquidity: got %s, want %s", got.Liquidity, tc.liquidity)
			}
		})
	}
}

func TestParseSwapLog_WrongTopic(t *testing.T) {
	t.Parallel()

	log := types.Log{
		Address: common.HexToAddress("0x1234"),
		Topics:  []common.Hash{common.HexToHash("0xdeadbeef")},
		Data:    make([]byte, 5*32),
	}
	_, err := ParseSwapLog(log)
	if err == nil {
		t.Error("expected error for wrong topic, got nil")
	}
}

func TestParseSwapLog_ShortData(t *testing.T) {
	t.Parallel()

	log := types.Log{
		Address: common.HexToAddress("0x1234"),
		Topics:  []common.Hash{swapEventTopic},
		Data:    make([]byte, 10), // 数据长度不足，应返回错误
	}
	_, err := ParseSwapLog(log)
	if err == nil {
		t.Error("expected error for short data, got nil")
	}
}
