# DEX实时套利监控与仿真系统

## 任务背景

在去中心化金融（DeFi）生态中，不同代币交易对之间的价格失衡产生了套利空间。本任务要求你设计并实现一个高性能的后端系统，用于实时监控EVM兼容链上的三元套利（Triangle
Arbitrage）机会，并完成模拟交易执行闭环。

## 核心需求

请在24小时内 独立完成一个基于Rust或Go语言的自动化监控系统，实现以下逻辑路径：
路径示例： `WMATIC -> USDC -> WETH -> WMATIC`

### 实时数据抓取 (Data Ingestion)

* 目标： 通过WebSocket连接指定的EVM RPC节点，实时监听头部DEX（如Uniswap V2/V3或其分叉协议）的流动性池变动。
* 要求： 能够高效处理Sync或Swap事件，并实时更新内存中的价格/储备量模型。
* 关键点： 具备连接心跳管理与断线自动重连机制。

### 套利引擎计算 (Arbitrage Engine)

* 目标： 当监测到价格变动时，立即计算三段路径循环后的预期收益。
* 要求：
    * 必须扣除每段路径的手续费（如0.3%）。
    * 必须处理不同代币的精度（Decimals，如USDC的6位与WETH的18位）。
    * 能够根据池子深度简单估算最优输入量（Optimal Input Amount）。
* 关键点： 计算过程需保持低延迟（Memory Processing < 10ms）。

### 仿真执行与风控 (Execution Simulator)

* 目标： 发现获利机会后，模拟触发交易指令。
* 要求：
    * 调用合约只读接口（如getAmountsOut 或 Quote）验证实际可获得数量。
    * Gas成本核算， 获取实时Gas Price，计算该笔套利在覆盖预估Gas消耗后的净利润。
    * 仅在净利润 > 0时输出“模拟成交”日志。

## 技术约束与环境

* 编程语言： 必须使用Rust或Go。
* 外部库： 允许使用ethers-rs/ethclient等标准Web3库，允许使用AI辅助编程（Cursor/Copilot）。
* 交付物：
    * 完整的源代码仓库（GitHub/GitLab 链接或压缩包）。
    * 简单的README.md（包含运行指令、架构简述、以及你认为系统最核心的设计点）。
    * 一份简单的docker-compose.yaml或部署说明，确保系统可一键环境初始化。~

## 考核维度 (Evaluation Criteria)

* 工程架构，模块解耦是否清晰（抓取、计算、执行是否分离）
* EVM深度，对BigInt运算、ABI编码、十六进制处理是否严谨
* 鲁棒性，对网络延迟、RPC报错、链上滑点的异常处理是否完备
* 量化思维，是否考虑到Gas成本、流动性深度对策略真实盈亏的影响

## 参考参数 (用于测试)

* 网络： Polygon (Mainnet) 或Arbitrum (One)
* 初始RPC建议： 可使用Alchemy/Infura或公共节点。
* 推荐监控对：
    * Pool A: WETH/USDC
    * Pool B: WETH/WMATIC
    * Pool C: WMATIC/USDC

## 说明

本题目旨在考察在有限时间内解决复杂工程问题的综合能力。我们更看重你对系统边界条件的处理（如并发竞争、数据精度、异常捕获），而非算法本身的复杂程度。

我们不在乎你是否使用了AI辅助，但在考题Review时，我们会针对代码中的每一处底层实现（特别是高并发处理和EVM交互细节）进行深度追问，请确保你对每一行交付的代码有完整的掌控力。
