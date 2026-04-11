# Uniswap V4：相比V3的核心变化

---

## 一、最大的变化：从多合约到单合约（Singleton）

### V3的架构

V3里每个池子是一个**独立的智能合约**。WMATIC/USDC 0.05% 是一个合约地址，WMATIC/USDC 0.3% 是另一个合约地址。

- 本项目启动时调用`Factory.getPool()`查询每个池子的合约地址，正是因为V3每个池子都有独立地址。
- 多跳交易（A→B→C）需要跨多个合约调用，每次都要转账，gas很高。

### V4的架构

V4把**所有池子都放进一个合约**，叫 `PoolManager`。

```
V3：Factory → Pool合约A，Pool合约B，Pool合约C，…
V4：PoolManager（所有池子的状态都在这一个合约里）
```

好处：

- 创建新池子不再部署新合约，省去大量gas
- 多跳交易在同一个合约内完成，中间不用实际转账（见下文闪电记账）

**对本项目的影响**：V4里没有独立的池子合约地址，`getPool()`的查询方式完全不同，启动时的pool discovery逻辑需要重写。

---

## 二、Hooks：可编程的池子行为

这是V4最重要的新特性。

### 什么是Hook

Hook是一个自定义合约，在池子的关键操作前后被自动调用：

```
beforeSwap  → [实际 Swap] → afterSwap
beforeAddLiquidity  → [实际添加流动性] → afterAddLiquidity
beforeRemoveLiquidity → [实际移除流动性] → afterRemoveLiquidity
```

### Hook 能做什么

| 场景        | 实现方式                     |
|-----------|--------------------------|
| 动态手续费     | `beforeSwap`里根据波动率调整fee  |
| 限价单       | `afterSwap`里检查价格，触发挂单成交  |
| 自定义AMM曲线  | 完全替换恒积公式，实现Curve风格的稳定币曲线 |
| 时间加权价格预言机 | `afterSwap`里累积TWAP数据     |
| 白名单交易者    | `beforeSwap`里验证身份        |

### 对套利的影响

Hook可以改变池子的定价行为，意味着V4池子**不一定遵循恒积公式**。本项目的`CalcAmountOut`基于虚拟储备模型，对带有自定义曲线
Hook的池子会失效，需要针对不同Hook类型单独适配。

---

## 三、闪电记账（Flash Accounting）

### V3的转账方式

每一跳都实际转账：

```
用户 → 转tokenA给Pool1 → Pool1转tokenB给Pool2 → Pool2转tokenC给用户
```

每次转账都是ERC-20`transfer`调用，gas昂贵。

### V4的闪电记账

V4用一个"欠条本"（delta账本）记录每个地址的净欠款，**整笔交易结束时才统一结算**：

```
Swap A→B→C：
  记账：用户欠 PoolManager tokenA，PoolManager 欠用户 tokenC
  …中间的 B 只是数字变动，不实际转账…
  结算：用户转入 tokenA，PoolManager 转出 tokenC
```

好处：三跳交易从6次`transfer`变成2次，省大约40% gas。

---

## 四、原生 ETH 支持

V3必须用WETH（把ETH包装成ERC-20），V4可以直接用原生ETH。

对套利路径的影响：ETH/USDC路径在V4里不需要先wrap，少一步操作，套利更高效。

---

## 五、手续费变化

|     | V3                      | V4             |
|-----|-------------------------|----------------|
| 费率  | 固定档位（0.05% / 0.3% / 1%） | 任意费率，Hook可动态调整 |
| 协议费 | 固定比例                    | 通过Hook灵活分配     |

V4 的费率由创建池子时的参数决定，不再局限于几个固定档位。

---

## 六、Tick机制：基本不变

V4的tick、sqrtPriceX96、liquidity 机制与V3相同。如果只是与普通的V4池子交互（无自定义Hook），本项目的数学计算层（
`CalcAmountOut`、`CalcOptimalInput`）无需修改。

---

## 七、总结对比

|       | V2       | V3          | V4           |
|-------|----------|-------------|--------------|
| 架构    | 每个池子独立合约 | 每个池子独立合约    | 所有池子在单一合约    |
| 流动性   | 全区间均匀    | 集中在指定tick区间 | 同V3，Hook可扩展  |
| 可编程性  | 无        | 无           | Hook系统，高度可定制 |
| 多跳gas | 高        | 高           | 低（闪电记账）      |
| 原生ETH | 不支持      | 不支持         | 支持           |
| 费率    | 固定0.3%   | 固定几档        | 任意，可动态       |
| AMM曲线 | 恒积       | 恒积          | 恒积 + Hook自定义 |

---

## 八、本项目若要支持V4需要改什么

1. **Pool Discovery**：不再查Factory合约，改为读取`PoolManager`的事件日志或链上状态。
2. **事件解析**：`PoolManager`发出的Swap事件格式与V3不同，`parser.go`需要重写。
3. **数学层**：对无Hook的标准池子无需改动；对有自定义曲线 Hook的池子需要单独适配。
4. **Gas估算**：V4多跳更省gas，450,000的固定估算值需要重新测量。
