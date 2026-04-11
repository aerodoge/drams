package pool

import (
	"bytes"
	"context"
	"fmt"
	"math/big"

	"github.com/aerodoge/drams/internal/config"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

// methodSelector 从函数签名字符串计算 4 字节 ABI selector。
// 通过运行时计算而非手写字节字面量，避免人工计算出错。
func methodSelector(sig string) [4]byte {
	h := crypto.Keccak256([]byte(sig))
	return [4]byte{h[0], h[1], h[2], h[3]}
}

// 三个合约方法的 ABI selector，均由规范签名动态计算得出。
var (
	factoryGetPoolSelector = methodSelector("getPool(address,address,uint24)")
	slot0Selector          = methodSelector("slot0()")
	liquiditySelector      = methodSelector("liquidity()")
)

// Discover 向 Uniswap V3 Factory 查询所有 seed token 两两组合的池子，
// 读取每个池子的初始 sqrtPriceX96 和流动性，并写入 reg。
//
// 只在启动时调用一次（使用 HTTP/WS 客户端），后续状态通过 Swap 事件增量更新。
func Discover(ctx context.Context, client *ethclient.Client, cfg *config.Config, reg *Registry) error {
	factory := common.HexToAddress(cfg.UniswapV3.FactoryAddress)
	tokens := cfg.Tokens

	// 枚举所有 token 对（不重复）× 所有费率档
	for i := 0; i < len(tokens); i++ {
		for j := i + 1; j < len(tokens); j++ {
			for _, feeTier := range cfg.UniswapV3.FeeTiers {
				addrA := common.HexToAddress(tokens[i].Address)
				addrB := common.HexToAddress(tokens[j].Address)

				poolAddr, err := getPool(ctx, client, factory, addrA, addrB, feeTier)
				if err != nil {
					return fmt.Errorf("getPool(%s,%s,%d): %w", tokens[i].Symbol, tokens[j].Symbol, feeTier, err)
				}
				// Factory 对不存在的池子返回零地址，跳过即可
				if isZeroAddress(poolAddr) {
					continue
				}

				token0, token1 := sortAddresses(addrA, addrB)

				sqrtPrice, liquidity, err := getInitialState(ctx, client, poolAddr)
				if err != nil {
					// 池子存在但无法读取状态（例如刚创建尚无流动性），跳过
					continue
				}
				if liquidity.Sign() == 0 {
					// 空池子，无法参与套利
					continue
				}

				p := NewPool(poolAddr, token0, token1, feeTier, sqrtPrice, liquidity)
				reg.Add(p)
			}
		}
	}
	return nil
}

// getPool 调用 Factory.getPool(tokenA, tokenB, fee) 返回池子地址。
//
// ABI 编码规则（每个参数右对齐到 32 字节）：
//
//	字节 [0:4]    — 4 字节函数 selector
//	字节 [4:36]   — tokenA address（右对齐，前 12 字节补零）
//	字节 [36:68]  — tokenB address（右对齐，前 12 字节补零）
//	字节 [68:100] — fee uint24（右对齐，前 29 字节补零）
func getPool(ctx context.Context, client *ethclient.Client, factory, tokenA, tokenB common.Address, fee uint32) (common.Address, error) {
	data := make([]byte, 4+32+32+32) // 共 100 字节
	copy(data[0:4], factoryGetPoolSelector[:])
	copy(data[16:36], tokenA.Bytes()) // address 20 字节，右对齐到 [4:36]
	copy(data[48:68], tokenB.Bytes()) // address 20 字节，右对齐到 [36:68]
	feeBig := big.NewInt(int64(fee))
	// fee 右对齐到 [68:100]，终点是 100 而非 96
	copy(data[100-len(feeBig.Bytes()):100], feeBig.Bytes())

	result, err := client.CallContract(ctx, ethereum.CallMsg{
		To:   &factory,
		Data: data,
	}, nil)
	if err != nil {
		return common.Address{}, fmt.Errorf("call contract: %w", err)
	}
	if len(result) < 32 {
		return common.Address{}, fmt.Errorf("short response: %d bytes", len(result))
	}
	// 返回值是 32 字节右对齐的 address，取后 20 字节
	return common.BytesToAddress(result[12:32]), nil
}

// getInitialState 从池子合约读取 sqrtPriceX96（来自 slot0()）和 liquidity()。
func getInitialState(ctx context.Context, client *ethclient.Client, poolAddr common.Address) (*big.Int, *big.Int, error) {
	// slot0() 返回多个字段，第一个 32 字节即 sqrtPriceX96 (uint160)
	slot0Data, err := client.CallContract(ctx, ethereum.CallMsg{
		To:   &poolAddr,
		Data: slot0Selector[:],
	}, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("slot0: %w", err)
	}
	if len(slot0Data) < 32 {
		return nil, nil, fmt.Errorf("slot0 short response")
	}
	sqrtPriceX96 := new(big.Int).SetBytes(slot0Data[0:32])

	// liquidity() 返回单个 uint128
	liqData, err := client.CallContract(ctx, ethereum.CallMsg{
		To:   &poolAddr,
		Data: liquiditySelector[:],
	}, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("liquidity: %w", err)
	}
	if len(liqData) < 32 {
		return nil, nil, fmt.Errorf("liquidity short response")
	}
	liquidity := new(big.Int).SetBytes(liqData[0:32])

	return sqrtPriceX96, liquidity, nil
}

func isZeroAddress(addr common.Address) bool {
	return addr == (common.Address{})
}

// sortAddresses 返回 (token0, token1)，保证 token0 字节序严格小于 token1。
// 使用 bytes.Compare 直接比较原始字节，与 pairKey 的排序规则完全一致，
// 零分配，且语义与 Uniswap V3 合约的 uint160 比较等价（地址为大端存储）。
func sortAddresses(a, b common.Address) (common.Address, common.Address) {
	if bytes.Compare(a[:], b[:]) < 0 {
		return a, b
	}
	return b, a
}
