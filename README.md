# drams — DEX 实时三元套利监控与仿真系统

基于Go语言实现的只读套利监控系统，通过WebSocket实时监听Polygon Mainnet上Uniswap V3流动性池的价格变动，在内存中计算三元套利机会，并仿真
Gas 成本后输出净盈利日志。**不执行任何链上交易。**

---

## 运行指令

### 前置条件

| 依赖                             | 版本               |
|--------------------------------|------------------|
| Go                             | >= 1.24          |
| Docker + Docker Compose plugin | 可选，用于容器部署        |
| Polygon WebSocket RPC          | Alchemy / Infura |

获取 RPC URL：[alchemy.com](https://alchemy.com) → 创建 App → Polygon → Mainnet → 复制 WebSocket URL

### 本地运行

```bash
mkdir -p logs

# 替换为你的真实 KEY
DRAMS_WS_URL="wss://polygon-mainnet.g.alchemy.com/v2/YOUR_KEY" make run

# 另开终端实时查看日志
tail -f logs/drams.log
```

### Docker 运行

```bash
# 配置 RPC URL
cp .env.example .env
# 编辑 .env，填入：DRAMS_WS_URL=wss://polygon-mainnet.g.alchemy.com/v2/YOUR_KEY

make up     # 构建镜像并启动
make logs   # 实时查看日志
make down   # 停止
```

### 常用命令

```
make build    编译二进制到 build/drams
make test     运行所有测试（含 -race）
make fmt      格式化代码
make vet      静态检查
make tidy     整理 go.mod
make clean    删除 build/
make help     查看所有目标
```

---

## 架构简述

```
                   Polygon Mainnet (WebSocket RPC)
                            │
              ┌─────────────┴──────────────┐
              │ listener.Client            │
              │  ├─ Swap 事件订阅           │
              │  └─ newHeads（Gas Price）   │
              └─────────────┬──────────────┘
                            │ chan SwapEvent
              ┌─────────────▼──────────────┐
              │ pool.Registry              │  ← 启动时通过 Factory.getPool()
              │  内存中维护所有 Pool 状态     │     发现全部池子，之后纯事件驱动
              └─────────────┬──────────────┘
                            │ chan PoolAddress（哪个池被更新了）
              ┌─────────────▼──────────────┐
              │ arbitrage.Engine                 │  ← 枚举所有 A→B→C→A 三元路径
              │  二分搜索最优输入量           │     虚拟储备公式（单 tick 简化模型）
              └─────────────┬──────────────┘
                            │ chan Opportunity
              ┌─────────────▼──────────────┐
              │ sim.Simulator              │  ← Gas = 450,000 × (baseFee + 1.5gwei)
              │  净利润 = 毛利润 − Gas成本    │     NetPnL > 0 才写日志
              └─────────────┬──────────────┘
                            │
              ┌─────────────▼──────────────┐
              │ logger（JSON → 文件）       │
              └────────────────────────────┘
```

**并发模型：** 生产者-消费者链，每个阶段一个goroutine，通过有界channel连接。channel满时丢弃事件（记WARN日志），保护
WebSocket读取不被下游计算积压阻塞。

**断线重连：** 指数退避（1s → 2s → … → 60s上限），最多重试10次，超过后`os.Exit(1)`由Docker `restart: unless-stopped`
接管。

---

## 核心设计点

### 1. 虚拟储备 × 单tick简化模型

Uniswap V3的精确数学需要遍历tick bitmap，复杂度极高。本系统假设每笔套利量在当前tick范围内，退化为恒积公式（虚拟储备）：

```
x = liquidity × 2^96 / sqrtPriceX96
y = liquidity × sqrtPriceX96 / 2^96
amountOut = reserveOut × amountInAfterFee / (reserveIn + amountInAfterFee)
```

套利量相对池子深度通常很小，误差可接受，且单次计算耗时 < 1μs。

### 2. 全程`math/big`保证精度

EVM金额均为uint256整数，`float64`会产生截断误差。系统内所有价格、数量、Gas计算均使用标准库`math/big.Int`，无精度损失。

### 3. 路径枚举 + Pool索引

Pool注册表维护`pairIndex`（token对 → 最低fee Pool），三元路径枚举结果启动时缓存。每次Pool更新只重新计算**包含该Pool
的路径子集**，不全量扫描。

### 4. Gas成本动态更新

订阅`newHeads`，每个新区块以`baseFeePerGas + 1.5 gwei`更新`atomic.Pointer[big.Int]`，Simulator无锁读取。固定估算
450,000 gas（3次V3 Swap）。

### 5. 有界Channel防止背压传导

所有channel均设容量上限（SwapEvent: 1000，PoolUpdate: 100，Opportunity: 100）。满时丢弃并记WARN，保证WebSocket goroutine
始终能消费链上事件。
