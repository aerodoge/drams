package logger

import (
	"log/slog"
	"os"
)

// Logger 封装 slog，以 JSON 格式写入 stdout。
type Logger struct {
	inner *slog.Logger
}

// New 创建一个将 JSON 日志写入 stdout 的 Logger。
func New() *Logger {
	return &Logger{
		inner: slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}
}

func (l *Logger) Info(msg string, args ...any)  { l.inner.Info(msg, args...) }
func (l *Logger) Warn(msg string, args ...any)  { l.inner.Warn(msg, args...) }
func (l *Logger) Error(msg string, args ...any) { l.inner.Error(msg, args...) }
func (l *Logger) Debug(msg string, args ...any) { l.inner.Debug(msg, args...) }

// SimulatedTrade 记录一条扣除 gas 后仍盈利的套利机会。
func (l *Logger) SimulatedTrade(
	pathLabel string,
	inputAmount, outputAmount, grossPnL, gasCostMATICWei, netPnLInputToken string,
) {
	l.inner.Info("simulated trade executed",
		"path", pathLabel,
		"input_amount", inputAmount,
		"output_amount", outputAmount,
		"gross_pnl", grossPnL,
		"gas_cost_matic_wei", gasCostMATICWei,
		"net_pnl_input_token", netPnLInputToken,
	)
}
