# drams 系统规格说明书 (spec.md)

# Version: 1.0 | Date: 2026-04-10

---

## 0. 定义与边界

| 术语       | 定义                                             |
|----------|------------------------------------------------|
| **套利路径** | 三段代币兑换构成的环路，如WMATIC→USDC→WETH→WMATIC           |
| **Pool** | Uniswap V3上的一个流动性池，由 token0、token1、feeTier唯一确定 |
| **仿真执行** | 纯内存计算，**不发送任何链上交易，不调用任何RPC写操作**                |
| **净利润**  | 最终输出量 − 初始输入量 − Gas成本（均换算为输入代币单位）              |
| **种子代币** | 配置文件指定的代币集合，程序仅在其间枚举套利路径                       |

**系统边界：** 本系统为**只读监控仿真系统**。连接Polygon Mainnet，监听真实事件，执行内存仿真，输出日志。**不执行任何链上交易。
**

---

## 1. 功能模块划分

```
┌─────────────────────────────────────────────────────┐
│                      cmd/drams                      │  ← 程序入口，组装依赖
└──────────────┬──────────────────┬───────────────────┘
               │                  │
    ┌──────────▼──────────┐  ┌───▼──────────────────┐
    │  internal/listener │  │  internal/config     │
    │  WebSocket 连接管理  │  │  配置加载与验证         │
    │  事件解析 & 重连      │  └──────────────────────┘
    └──────────┬──────────┘
               │  chan Event (buffered)
    ┌──────────▼──────────┐
    │  internal/pool      │  ← Pool 注册表，维护内存中的价格/储备状态
    │  Pool Registry      │
    └──────────┬──────────┘
               │  chan PoolUpdate (buffered)
    ┌──────────▼──────────┐
    │  internal/arbitrage       │  ← 三元套利引擎，枚举路径，计算最优输入量
    │  Arbitrage Engine   │
    └──────────┬──────────┘
               │  chan Opportunity
    ┌──────────▼──────────┐
    │  internal/sim       │  ← 执行仿真器，扣除 Gas，判断净利润
    │  Execution Simulator│
    └──────────┬──────────┘
               │
    ┌──────────▼──────────┐
    │  internal/logger    │  ← 结构化日志写入文件
    └─────────────────────┘
```

---

## 2. 技术选型

| 项目        | 选型                                           | 理由                      |
|-----------|----------------------------------------------|-------------------------|
| 语言        | Go 1.26                                      | 已有模块，合规                 |
| Web3库     | `github.com/ethereum/go-ethereum v1.17.2`    | 标准ethclient，成熟稳定        |
| WebSocket | go-ethereum 内置 `ethclient.Dial("wss://...")` | 避免额外依赖                  |
| 日志        | `log/slog`（标准库）                              | Go 1.24+内置结构化日志，无需第三方   |
| 配置        | `config.yaml` + 环境变量覆盖敏感值                    | YAML可读性好，RPC URL通过env注入 |
| 容器化       | `docker-compose.yaml`                        | 任务要求                    |
| 精度计算      | `math/big`（标准库）                              | EVM BigInt运算，无需第三方      |

---

## 3. 配置规格

### 3.1 配置文件：`config.yaml`

```yaml
rpc:
  # WebSocket RPC URL，优先读取环境变量 DRAMS_WS_URL 覆盖此值
  ws_url: "wss://polygon-mainnet.g.alchemy.com/v2/YOUR_KEY"

# 种子代币列表：程序仅在此集合内枚举三元套利路径
tokens:
  - symbol: "WMATIC"
    address: "0x0d500B1d8E8eF31E21C99d1Db9A6444d3ADf1270"
    decimals: 18
  - symbol: "USDC"
    address: "0x2791Bca1f2de4661ED88A30C99A7a9449Aa84174"
    decimals: 6
  - symbol: "WETH"
    address: "0x7ceB23fD6bC0adD59E62ac25578270cFf1b9f619"
    decimals: 18
  - symbol: "USDT"
    address: "0xc2132D05D31c914a87C6611C10748AEb04B58e8F"
    decimals: 6

uniswap_v3:
  factory_address: "0x1F98431c8aD98523631AE4a59f267346ea31F984"
  # 枚举的手续费档位（单位：bps×100，即 500=0.05%, 3000=0.3%, 10000=1%）
  fee_tiers: [ 500, 3000, 10000 ]

arbitrage:
  # 最优输入量搜索范围（以输入代币的最小单位，即 wei 或 μUSDC 表示）
  # 程序使用二分搜索在此范围内寻找利润最大化的输入量
  min_input_amount: "1000000000000000000"    # 1 token (18 decimals)
  max_input_amount: "100000000000000000000"  # 100 tokens

reconnect:
  max_retries: 10          # 超过后程序以非零退出码退出
  initial_backoff_ms: 1000 # 首次重连等待 1s
  max_backoff_ms: 60000    # 退避上限 60s（指数退避）

logging:
  file_path: "logs/drams.log"
  # 单文件最大尺寸，超过后轮转（追加 .1, .2 后缀）
  max_size_mb: 100
```

### 3.2 环境变量

| 变量名            | 作用                            | 优先级    |
|----------------|-------------------------------|--------|
| `DRAMS_WS_URL` | 覆盖`config.yaml`中的`rpc.ws_url` | 高于配置文件 |

---

## 4. 数据结构规格

```go
// internal/config/config.go
type Config struct {
RPC        RPCConfig        `yaml:"rpc"`
Tokens     []TokenConfig    `yaml:"tokens"`
UniswapV3  UniswapV3Config  `yaml:"uniswap_v3"`
Arbitrage  ArbitrageConfig  `yaml:"arbitrage"`
Reconnect  ReconnectConfig  `yaml:"reconnect"`
Logging    LoggingConfig    `yaml:"logging"`
}

// internal/pool/pool.go
type Pool struct {
Address     common.Address
Token0      common.Address
Token1      common.Address
Fee         *big.Int        // fee in bps*100 (e.g., 3000)
SqrtPriceX96 *big.Int       // 最新价格，来自 Swap 事件
Liquidity   *big.Int // 最新流动性，来自 Swap 事件
LastUpdated time.Time
}

// internal/arbitrage/arb.go
type Path struct {
Pools   [3]*pool.Pool // 严格三段
Tokens  [4]common.Address // tokenIn[0] == tokenIn[3]，构成环路
}

type Opportunity struct {
Path        Path
InputAmount *big.Int // 最优输入量（wei）
OutputAmount *big.Int // 预期输出量（wei）
GrossPnL    *big.Int    // OutputAmount - InputAmount（wei）
GasCostWei  *big.Int    // Gas 成本（以 MATIC 的 wei 计）
NetPnL      *big.Int // GrossPnL - GasCostWei（换算后）
DiscoveredAt time.Time
}
```

---

## 5. 模块行为规格

### 5.1 listener：WebSocket 连接管理

**启动行为：**

1. 使用`ethclient.DialContext`建立 WebSocket 连接。
2. 订阅两个数据流（并发两个 goroutine）：
    - `eth_subscribe("logs", {topics: [Swap事件签名], address: [所有已知Pool地址]})`：接收Swap事件，更新池子状态。
    - `eth_subscribe("newHeads")`：接收新区块头，更新全局Gas Price。
3. 将解析后的事件发送到 `chan Event`（容量1000，有界，防止积压）。

**Swap事件签名：**

```
Swap(address,address,int256,int256,uint160,uint128,int24)
Topic0: 0xc42079f94a6350d7e6235f29174924f928cc2ac818eb64fed8004e115fbcca67
```

**断线重连策略：**

- 检测到连接错误（subscription channel 关闭）后，等待`initial_backoff_ms * 2^retryCount`（上限`max_backoff_ms`）后重试。
- 重连期间：**保留内存中现有的Pool数据**（标记为 stale，日志中警告），不清空，避免重连成功后重新发现所有Pool。
- 超过`max_retries`次后，`os.Exit(1)`。

**Pool地址订阅的动态更新：**

- Pool注册表新增Pool后，重建订阅过滤器（unsubscribe → re-subscribe with new address list）。

### 5.2 pool：Pool 注册表

**启动时 Pool 发现（一次性）：**

1. 读取配置中的N个种子代币，枚举所有 C(N,2) 个代币对。
2. 对每个代币对 × 每个fee_tier，调用Factory合约的 `getPool(token0, token1, fee)` **（HTTP RPC，启动时一次性调用）**。
3. 返回非零地址的Pool加入注册表。
4. **初始状态**：调用每个Pool合约的`slot0()`获取初始`sqrtPriceX96`和`liquidity`。
5. 启动完成后，切换为纯WebSocket事件驱动更新。

**运行时更新：**

- 收到Swap事件后，解析`sqrtPriceX96`、`liquidity`，原子更新对应Pool结构体（使用`sync.RWMutex`）。

### 5.3 arbitrage：三元套利引擎

**路径枚举（启动时，一次性）：**

- 从 Pool 注册表中枚举所有满足以下条件的三元路径：
    - 路径 `A → B → C → A`，其中 A、B、C 互不相同。
    - 每段路径在注册表中存在对应 Pool。
- 将枚举结果缓存为 `[]Path`。

**触发计算：**

- 每次 Pool 状态更新后，触发**所有包含该 Pool 的路径**重新计算。

**利润计算（纯内存，目标 < 10ms）：**

对每条路径，使用以下简化模型（假设交易量在当前 tick 范围内，不跨 tick）：

```
给定输入量 amountIn（Token A），单段兑换输出量：

amountOut = amountIn * sqrtPriceX96^2 / 2^192  （方向取决于 token0/token1 顺序）
扣除手续费：amountOut_net = amountOut * (1_000_000 - fee) / 1_000_000
```

**最优输入量搜索：**

- 使用**二分搜索**在 `[min_input_amount, max_input_amount]` 范围内最大化 `outputAmount - inputAmount`。
- 迭代次数上限：32 次（精度足够且耗时可控）。

**输出：** 若路径存在 `GrossPnL > 0`，发送 `Opportunity` 到下游 channel。

### 5.4 sim：执行仿真器

**Gas 成本计算：**

- 固定 Gas 估算：**450,000 gas**（3 次 V3 Swap，每次约 150,000 gas）。
- Gas Price：来自最新区块头的 `baseFeePerGas + 1.5 gwei`（小费估算）。
- `GasCostMATIC = 450000 * gasPrice`（单位：wei MATIC）。

**净利润判断：**

- 将 `GasCostMATIC` 换算为输入代币单位（若输入代币非 MATIC，使用 MATIC/输入代币的 Pool 汇率）。
- `NetPnL = GrossPnL - GasCostInInputToken`。
- **仅当 `NetPnL > 0` 时**，输出"模拟成交"日志。

### 5.5 logger：结构化日志

**日志格式：** JSON（使用 `log/slog` + `slog.NewJSONHandler`）

**关键日志事件：**

```jsonc
// 系统启动
{"time":"...","level":"INFO","msg":"system started","pools_discovered":12,"paths_enumerated":8}

// Pool 状态更新（DEBUG 级别，可配置开关）
{"time":"...","level":"DEBUG","msg":"pool updated","pool":"0x...","token0":"WETH","token1":"USDC","sqrtPriceX96":"..."}

// 发现套利机会（净利润 > 0）
{
  "time": "...",
  "level": "INFO",
  "msg": "simulated trade executed",
  "path": "WMATIC→USDC→WETH→WMATIC",
  "input_amount": "10000000000000000000",
  "output_amount": "10012345678901234567",
  "gross_pnl_wei": "12345678901234567",
  "gas_cost_wei": "9000000000000000",
  "net_pnl_wei": "3345678901234567",
  "net_pnl_usd_est": "0.0033"
}

// 重连事件
{"time":"...","level":"WARN","msg":"websocket disconnected, reconnecting","retry":3,"backoff_ms":4000}

// 致命错误
{"time":"...","level":"ERROR","msg":"max reconnect retries exceeded, exiting"}
```

**日志轮转：** 文件超过 `max_size_mb` 后，将当前文件重命名为 `drams.log.1`，新建 `drams.log`，最多保留 3 个历史文件。

---

## 6. 并发模型

```
goroutine: WebSocket (Swap events)
    │  chan RawEvent (buffer=1000)
    ▼
goroutine: Pool Updater
    │  chan PoolID (buffer=100, 只传 ID，避免复制大结构)
    ▼
goroutine: Arbitrage Engine
    │  chan Opportunity (buffer=100)
    ▼
goroutine: Sim + Logger

goroutine: WebSocket (newHeads)  ← 独立，原子写 gasPrice
```

- Pool 注册表通过 `sync.RWMutex` 保护，Pool Updater 写，Arbitrage Engine 读。
- `gasPrice` 使用 `atomic.Pointer[big.Int]` 保证无锁读写。
- 所有 channel 均有界，防止内存无限增长；若 channel 满，**丢弃事件并记录 WARN 日志**（不阻塞 WebSocket 读取）。

---

## 7. 目录结构

```
drams/
├── cmd/
│   └── drams/
│       └── main.go             # 依赖组装，信号处理，优雅退出
├── internal/
│   ├── config/
│   │   └── config.go           # 配置加载，env 覆盖
│   ├── ingestion/
│   │   ├── client.go           # WebSocket 连接，重连逻辑
│   │   └── parser.go           # Swap 事件 ABI 解码
│   ├── pool/
│   │   ├── registry.go         # Pool 注册表，读写锁
│   │   └── discovery.go        # 启动时 Factory 查询
│   ├── arbitrage/
│   │   ├── engine.go           # 路径枚举，触发计算
│   │   └── math.go             # V3 价格数学，二分搜索
│   ├── sim/
│   │   └── simulator.go        # Gas 成本，净利润判断
│   └── logger/
│       └── logger.go           # slog 封装，文件轮转
├── config.yaml
├── docker-compose.yaml
├── Makefile
├── go.mod
└── docs/
    ├── task.md
    └── spec.md                 # 本文件
```

---

## 8. 部署规格

### 8.1 `docker-compose.yaml`

```yaml
services:
  drams:
    build: .
    restart: unless-stopped
    environment:
      - DRAMS_WS_URL=${DRAMS_WS_URL}   # 在宿主机 .env 文件中设置
    volumes:
      - ./config.yaml:/app/config.yaml:ro
      - ./logs:/app/logs
```

### 8.2 `.env`（宿主机，不提交到 Git）

```
DRAMS_WS_URL=wss://polygon-mainnet.g.alchemy.com/v2/YOUR_KEY
```

### 8.3 `Makefile` 目标

| 目标            | 命令                               | 说明            |
|---------------|----------------------------------|---------------|
| `make build`  | `go build -o build/drams ./cmd/` | 编译二进制         |
| `make run`    | `go run ./cmd/ config.yaml`      | 本地直接运行        |
| `make test`   | `go test -race ./...`            | 运行所有测试（含竞争检测） |
| `make test-v` | `go test -race -v ./...`         | 详细测试输出        |
| `make fmt`    | `go fmt ./...`                   | 格式化代码         |
| `make vet`    | `go vet ./...`                   | 静态检查          |
| `make tidy`   | `go mod tidy`                    | 整理依赖          |
| `make clean`  | `rm -rf build/`                  | 清理构建产物        |
| `make up`     | `docker compose up -d --build`   | 构建镜像并启动容器     |
| `make logs`   | `docker compose logs -f`         | 查看容器日志        |
| `make down`   | `docker compose down`            | 停止容器          |
| `make help`   | —                                | 打印所有目标说明      |

---

## 9. 测试规格

遵循宪法第二条：**测试先行，表格驱动**。

| 模块                   | 测试重点                         | 类型                 |
|----------------------|------------------------------|--------------------|
| `arbitrage/math.go`  | V3 价格计算正确性，BigInt 边界，最优输入量搜索 | 单元测试（表格驱动）         |
| `sim/simulator.go`   | Gas 成本计算，净利润正负判断             | 单元测试（表格驱动）         |
| `listener/parser.go` | Swap 事件 ABI 解码正确性            | 单元测试（固定 hex 输入）    |
| `pool/registry.go`   | 并发读写安全性                      | 并发测试（`-race` flag） |
| `config/config.go`   | 配置加载，env 变量覆盖                | 单元测试               |

---

## 10. 未在 Scope 内的功能（明确排除）

- 不支持 Uniswap V2 协议
- 不支持超过三段的套利路径
- 不执行任何链上交易
- 不提供 HTTP API 或 Web Dashboard
- 不持久化套利机会到数据库
- 不支持多网络并发监控
