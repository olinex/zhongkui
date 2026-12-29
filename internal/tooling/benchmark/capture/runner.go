// 本文件是抓包基准的统一执行入口：把流量档位、抓包口径与回放口径归一为 Case，按平台
// 选择 wire 实现与收发端点，完成预热、回放、排空与指标计算。环境不支持的条件以 SkipError
// 返回，由 CLI 打印告警后继续，由 go test 薄包装转为 b.Skip。

package bench

import (
	// 标准库
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	// 第三方
	"github.com/gopacket/gopacket/pcap"
	"go.uber.org/zap"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

// testPcapData 是内嵌的兜底测试 pcap（testdata/test.pcap），fallback.pcap 缺失时供 smoke
// 档位直接回放，保证最小数据集可用。
//
//go:embed testdata/test.pcap
var testPcapData []byte

// FlowLevel 是流量档位，控制基准测试加载的 pcap 数据量。
type FlowLevel int

// 流量档位取值。
const (
	// LevelSmoke 冒烟档位，加载最小数据集。
	LevelSmoke FlowLevel = iota
	// LevelSmallFlows 小流量档位。
	LevelSmallFlows
	// LevelBigFlows 大流量档位。
	LevelBigFlows
)

// flowLevels 是档位取值空间的唯一声明，顺序即 CLI 展开顺序。
var flowLevels = []FlowLevel{LevelSmoke, LevelSmallFlows, LevelBigFlows}

// String 返回档位名称（smoke / small / big）。
func (l FlowLevel) String() string {
	switch l {
	case LevelSmoke:
		return "smoke"
	case LevelSmallFlows:
		return "small"
	case LevelBigFlows:
		return "big"
	default:
		return fmt.Sprintf("level-%d", int(l))
	}
}

// ParseFlowLevel 把命令行字符串解析为流量档位：smoke / small / big（兼容 smallflows /
// bigflows 别名）。
func ParseFlowLevel(raw string) (FlowLevel, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "smoke":
		return LevelSmoke, nil
	case "small", "smallflows":
		return LevelSmallFlows, nil
	case "big", "bigflows", "large":
		return LevelBigFlows, nil
	default:
		return 0, errors.Newf("bench: unknown flow level %q (valid: smoke, small, big)", raw)
	}
}

// FlowLevels 返回全部流量档位（声明顺序）。
func FlowLevels() []FlowLevel {
	return append([]FlowLevel(nil), flowLevels...)
}

// AvailableWires 返回当前平台可运行的抓包实现列表（平台实现见 runner_linux.go /
// runner_other.go）。
func AvailableWires() []WireKind {
	return availableWires()
}

// WireKind 是抓包实现标识。
type WireKind string

// 抓包实现取值：libpcap 与 platform 全平台可用；afpacket / xdp / xdp-native 仅 Linux。
const (
	// WireLibpcap 直接使用 libpcap 抓包。
	WireLibpcap WireKind = "libpcap"
	// WirePlatform 经 wire.NewWire 按平台自动选路。
	WirePlatform WireKind = "platform"
	// WireAfpacket Linux AF_PACKET 抓包。
	WireAfpacket WireKind = "afpacket"
	// WireXdp 基于 veth 网卡对的 AF_XDP 抓包。
	WireXdp WireKind = "xdp"
	// WireXdpNative 基于两张互联物理网卡的 AF_XDP 抓包。
	WireXdpNative WireKind = "xdp-native"
)

// wireKinds 是全平台 wire 取值空间，供解析使用；实际可运行集合由 AvailableWires 给出。
var wireKinds = []WireKind{WireLibpcap, WirePlatform, WireAfpacket, WireXdp, WireXdpNative}

// ParseWire 解析抓包实现标识；"all" 由调用方展开为 AvailableWires。
func ParseWire(raw string) (WireKind, error) {
	value := WireKind(strings.ToLower(strings.TrimSpace(raw)))
	for _, candidate := range wireKinds {
		if value == candidate {
			return value, nil
		}
	}
	return "", errors.Newf("bench: unknown wire %q (valid: libpcap, platform, afpacket, xdp, xdp-native)", raw)
}

// CaptureMode 是抓取侧口径：copy 保留完整包内容，raw 只计数。
type CaptureMode string

// 抓取侧口径取值。
const (
	// CaptureCopy 拷贝包内容（常规基线）。
	CaptureCopy CaptureMode = "copy"
	// CaptureRaw 只计数不拷贝（裸抓包吞吐上限）。
	CaptureRaw CaptureMode = "raw"
)

// ParseCaptureMode 解析抓取侧口径（copy / raw）。
func ParseCaptureMode(raw string) (CaptureMode, error) {
	value := CaptureMode(strings.ToLower(strings.TrimSpace(raw)))
	switch value {
	case CaptureCopy, CaptureRaw:
		return value, nil
	default:
		return "", errors.Newf("bench: unknown capture mode %q (valid: copy, raw)", raw)
	}
}

// ReplayMode 是发包口径：top-speed 全速回放，slow 按固定间隔慢速回放。
type ReplayMode string

// 发包口径取值。
const (
	// ReplayTopSpeed 全速回放。
	ReplayTopSpeed ReplayMode = "top-speed"
	// ReplaySlow 按固定间隔慢速回放。
	ReplaySlow ReplayMode = "slow"
)

// RunStatus 是用例执行状态。
type RunStatus string

// 用例执行状态取值。
const (
	// StatusOK 用例完成并产出指标。
	StatusOK RunStatus = "ok"
	// StatusSkipped 环境不支持或前置条件缺失，未产出指标。
	StatusSkipped RunStatus = "skipped"
)

// Case 是单个抓包基准用例。
type Case struct {
	// Wire 抓包实现
	Wire WireKind
	// Level 流量档位
	Level FlowLevel
	// Mode 抓取侧口径
	Mode CaptureMode
	// Replay 发包口径
	Replay ReplayMode
	// Interval 慢速回放的包间隔（仅 ReplaySlow 生效）
	Interval time.Duration
	// NicCap xdp-native 的抓包网卡（为空时自动探测）
	NicCap string
	// NicSend xdp-native 的发包网卡（为空时自动探测）
	NicSend string
	// DataDir pcap 数据目录
	DataDir string
	// OnReplayStart 在预热与 GC 完成后、正式回放前调用（供测试框架重置计时器），可空
	OnReplayStart func()
	// OnReplayEnd 在回放与排空完成后调用（供测试框架停止计时器），可空
	OnReplayEnd func()
}

// withDefaults 补齐未显式设置的字段。
func (c Case) withDefaults() Case {
	if c.Mode == "" {
		c.Mode = CaptureCopy
	}
	if c.Replay == "" {
		c.Replay = ReplayTopSpeed
	}
	if c.Interval <= 0 {
		c.Interval = time.Millisecond
	}
	if strings.TrimSpace(c.DataDir) == "" {
		c.DataDir = "testdata"
	}
	return c
}

// validate 校验用例组合：raw 口径只计数，不支持慢速回放。
func (c Case) validate() error {
	if c.Mode == CaptureRaw && c.Replay == ReplaySlow {
		return errors.New("bench: raw capture does not support slow replay")
	}
	return nil
}

// Name 返回用例名称：raw-<wire>[-slow]-<档位>。名称同时是黄金基线的用例键，不同运行之间按
// 名称对齐比较。
func (c Case) Name() string {
	parts := make([]string, 0, 3)
	if c.Mode == CaptureRaw {
		parts = append(parts, "raw")
	}
	parts = append(parts, string(c.Wire))
	if c.Replay == ReplaySlow {
		parts = append(parts, "slow")
	}
	return strings.Join(parts, "-") + "-" + c.Level.String()
}

// Outcome 是单个用例的执行结果。
type Outcome struct {
	CaptureMetrics
	// Wire 抓包实现
	Wire string `json:"wire"`
	// Level 流量档位
	Level string `json:"level"`
	// Mode 抓取侧口径
	Mode string `json:"mode"`
	// Replay 发包口径
	Replay string `json:"replay"`
	// Status 执行状态（ok / skipped）
	Status RunStatus `json:"status"`
	// SkipReason 跳过原因（Status 为 skipped 时非空）
	SkipReason string `json:"skipReason,omitempty"`
	// DurationMs 本次抓包持续时间的毫秒值（JSON 报告口径）
	DurationMs int64 `json:"durationMs"`
}

// SkipError 表示环境不支持或前置条件缺失，调用方应跳过该用例而非失败。
type SkipError struct {
	// Reason 跳过原因
	Reason string
}

// Error 实现 error。
func (e *SkipError) Error() string {
	return e.Reason
}

// skipf 构造带格式化原因的 SkipError。
func skipf(format string, args ...any) error {
	return &SkipError{Reason: fmt.Sprintf(format, args...)}
}

// IsSkip 判定错误是否为 SkipError，并返回跳过原因。
func IsSkip(err error) (string, bool) {
	var skip *SkipError
	if errors.As(err, &skip) {
		return skip.Reason, true
	}
	return "", false
}

// LoadFlowPackets 按档位加载 pcap 数据包：smoke 优先 fallback.pcap、缺失时回退内嵌
// test.pcap；small / big 缺失返回 SkipError，提示先准备数据。
func LoadFlowPackets(level FlowLevel, dataDir string) ([]PcapPacket, error) {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = "testdata"
	}
	switch level {
	case LevelSmoke:
		path := filepath.Join(dir, "fallback.pcap")
		if _, err := os.Stat(path); err != nil {
			if !os.IsNotExist(err) {
				return nil, errors.WithStack(err)
			}
			packets, loadErr := LoadPcapFromBytes(testPcapData)
			if loadErr != nil {
				return nil, errors.Wrapf(loadErr, "bench: load embedded test.pcap")
			}
			return packets, nil
		}
		return loadPcapOrSkip(path, level, dir)
	case LevelSmallFlows:
		return loadPcapOrSkip(filepath.Join(dir, "smallFlows.pcap"), level, dir)
	case LevelBigFlows:
		return loadPcapOrSkip(filepath.Join(dir, "bigFlows.pcap"), level, dir)
	default:
		return nil, errors.Newf("bench: unknown flow level %d", int(level))
	}
}

// loadPcapOrSkip 加载指定 pcap；文件缺失时返回带准备提示的 SkipError。
func loadPcapOrSkip(path string, level FlowLevel, dataDir string) ([]PcapPacket, error) {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil, skipf("%s not found in %s, run zki benchmark capture --prepare", filepath.Base(path), dataDir)
		}
		return nil, errors.WithStack(err)
	}
	packets, err := LoadPcap(path)
	if err != nil {
		return nil, errors.Wrapf(err, "bench: load %s for level %s", path, level)
	}
	return packets, nil
}

// wireFactory 是 wire 构造函数：上下文由调用方传入，使建连日志、取消信号与超时归属本次用例，
// 而不是在构造函数内部另起一个游离的 context。
type wireFactory func(context.Context, *reporter_v1.Config) (wire.Wire, error)

// endpoint 是一次用例的收发端点：抓包侧网卡名、发包 handle 与清理函数。
type endpoint struct {
	// captureDev 抓包侧网卡名
	captureDev string
	// sendHandle 发包侧 pcap handle
	sendHandle *pcap.Handle
	// close 清理发包 handle 与虚拟网卡等资源
	close func()
}

// newBenchLogger 返回静默日志器，供 platform wire 构造使用。
func newBenchLogger() *logging.Logger {
	return &logging.Logger{SugaredLogger: zap.NewNop().Sugar()}
}

// Run 执行单个抓包基准用例：环境不支持时返回 StatusSkipped 与 nil error，真实故障返回 error。
func Run(ctx context.Context, c Case) (Outcome, error) {
	c = c.withDefaults()
	out := Outcome{
		Wire:   string(c.Wire),
		Level:  c.Level.String(),
		Mode:   string(c.Mode),
		Replay: string(c.Replay),
	}
	if err := c.validate(); err != nil {
		return out, err
	}
	factory, ok := wireFactoryFor(c.Wire)
	if !ok {
		return skippedOutcome(out, fmt.Sprintf("wire %q is not supported on %s", c.Wire, runtime.GOOS)), nil
	}
	packets, err := LoadFlowPackets(c.Level, c.DataDir)
	if err != nil {
		if reason, isSkip := IsSkip(err); isSkip {
			return skippedOutcome(out, reason), nil
		}
		return out, err
	}
	if err := ctx.Err(); err != nil {
		return out, errors.WithStack(err)
	}
	ep, err := openEndpoint(c)
	if err != nil {
		if reason, isSkip := IsSkip(err); isSkip {
			return skippedOutcome(out, reason), nil
		}
		return out, err
	}
	defer ep.close()

	cfg := &reporter_v1.Config{
		Device:  ep.captureDev,
		SnapLen: 65536,
		Promisc: true,
		Timeout: 1,
	}
	w, err := factory(ctx, cfg)
	if err != nil {
		return skippedOutcome(out, fmt.Sprintf("failed to create %s wire: %v (try running with sudo)", c.Wire, err)), nil
	}

	metrics, err := captureOnce(w, ep, packets, c)
	if err != nil {
		return out, err
	}
	w.Close()
	out.CaptureMetrics = *metrics
	out.DurationMs = metrics.Duration.Milliseconds()
	out.Status = StatusOK
	return out, nil
}

// skippedOutcome 返回跳过结果。
func skippedOutcome(out Outcome, reason string) Outcome {
	out.Status = StatusSkipped
	out.SkipReason = reason
	return out
}

// captureOnce 执行一次预热 + 回放 + 排空，返回本次指标。
func captureOnce(w wire.Wire, ep endpoint, packets []PcapPacket, c Case) (*CaptureMetrics, error) {
	if len(packets) == 0 {
		return nil, errors.New("bench: pcap contains no packet")
	}
	var replay func() (*ReplayResult, error)
	if c.Replay == ReplaySlow {
		replay = func() (*ReplayResult, error) {
			return SlowReplayToLoopback(ep.sendHandle, packets, c.Interval)
		}
	} else {
		replay = func() (*ReplayResult, error) {
			return ReplayToLoopback(ep.sendHandle, packets, true)
		}
	}

	if c.Mode == CaptureRaw {
		return captureRaw(ep, w, packets, replay, c.Name(), c.OnReplayStart, c.OnReplayEnd)
	}
	return captureCopy(ep, w, packets, replay, c.Name(), c.OnReplayStart, c.OnReplayEnd)
}

// captureCopy 以拷贝口径抓取：channel 接收完整包内容，用于计算捕获字节数。
func captureCopy(ep endpoint, w wire.Wire, packets []PcapPacket, replay func() (*ReplayResult, error),
	name string, onReplayStart, onReplayEnd func()) (*CaptureMetrics, error) {
	stopCh := make(chan struct{})
	captureCh := make(chan wire.RawPacket, len(packets)*2)
	go func() {
		defer close(captureCh)
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			pkt := w.ZeroCopyReadPacketData()
			if !pkt.HasNext() {
				return
			}
			if pkt.Err != nil {
				continue
			}
			cp := wire.RawPacket{
				Data:        make([]byte, len(pkt.Data)),
				CaptureInfo: pkt.CaptureInfo,
			}
			copy(cp.Data, pkt.Data)
			// 拷贝口径只需一份独立副本：复制完成后立即归还帧，避免 AF_XDP 可用帧耗尽。
			pkt.Release()
			captureCh <- cp
		}
	}()

	if err := warmupCopy(ep.sendHandle, packets[0].Data, captureCh); err != nil {
		stopAndDrain(stopCh, captureCh)
		return nil, err
	}
	drainDiscard(captureCh, 200*time.Millisecond)

	runtime.GC()
	if onReplayStart != nil {
		onReplayStart()
	}
	result, err := replay()
	if err != nil {
		stopAndDrain(stopCh, captureCh)
		if reason, isSkip := IsSkip(err); isSkip {
			return nil, &SkipError{Reason: reason}
		}
		return nil, errors.Wrapf(err, "bench: replay packets")
	}
	replayDuration := result.EndTime.Sub(result.StartTime)

	var captured []wire.RawPacket
	drainDeadline := time.After(replayDuration*2 + 500*time.Millisecond)
drainLoop:
	for {
		select {
		case pkt, ok := <-captureCh:
			if !ok {
				break drainLoop
			}
			captured = append(captured, pkt)
		case <-drainDeadline:
			break drainLoop
		}
	}
	stopAndDrain(stopCh, captureCh)
	if onReplayEnd != nil {
		onReplayEnd()
	}

	var totalBytes int64
	for _, pkt := range captured {
		totalBytes += int64(len(pkt.Data))
	}
	metrics := &CaptureMetrics{
		Name:          name,
		SentCount:     result.SentCount,
		CapturedCount: len(captured),
		TotalBytes:    totalBytes,
		Duration:      replayDuration,
	}
	metrics.Compute()
	return metrics, nil
}

// captureRaw 以纯计数口径抓取：不拷贝包内容，只累加包数与字节数。
func captureRaw(ep endpoint, w wire.Wire, packets []PcapPacket, replay func() (*ReplayResult, error),
	name string, onReplayStart, onReplayEnd func()) (*CaptureMetrics, error) {
	var captured atomic.Int64
	var capturedBytes atomic.Int64
	stopCh := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			pkt := w.ZeroCopyReadPacketData()
			if !pkt.HasNext() {
				return
			}
			if pkt.Err != nil {
				continue
			}
			captured.Add(1)
			capturedBytes.Add(int64(len(pkt.Data)))
			// 计数口径不保留数据：统计完立即归还帧，避免 AF_XDP 可用帧耗尽。
			pkt.Release()
		}
	}()

	if err := warmupRaw(ep.sendHandle, packets[0].Data, &captured); err != nil {
		close(stopCh)
		return nil, err
	}
	captured.Store(0)
	capturedBytes.Store(0)

	runtime.GC()
	if onReplayStart != nil {
		onReplayStart()
	}
	result, err := replay()
	if err != nil {
		close(stopCh)
		if reason, isSkip := IsSkip(err); isSkip {
			return nil, &SkipError{Reason: reason}
		}
		return nil, errors.Wrapf(err, "bench: replay packets")
	}
	replayDuration := result.EndTime.Sub(result.StartTime)
	time.Sleep(replayDuration + 100*time.Millisecond)
	close(stopCh)
	if onReplayEnd != nil {
		onReplayEnd()
	}

	metrics := &CaptureMetrics{
		Name:          name,
		SentCount:     result.SentCount,
		CapturedCount: int(captured.Load()),
		TotalBytes:    capturedBytes.Load(),
		Duration:      replayDuration,
	}
	metrics.Compute()
	return metrics, nil
}

// warmupCopy 发送 5 个热身包并等待抓取到 3 个；超时或通道提前关闭时返回错误。
func warmupCopy(handle *pcap.Handle, first []byte, captureCh <-chan wire.RawPacket) error {
	for i := 0; i < 5; i++ {
		if err := handle.WritePacketData(first); err != nil {
			return skipf("warmup send failed: %v (try running with sudo)", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	deadline := time.After(3 * time.Second)
	count := 0
	for count < 3 {
		select {
		case _, ok := <-captureCh:
			if !ok {
				return errors.New("bench: capture channel closed before receiving warmup packets")
			}
			count++
		case <-deadline:
			return skipf("capture did not receive warmup packets within timeout (%d/3); the wire may not work on this interface (try running with sudo)", count)
		}
	}
	return nil
}

// warmupRaw 发送 5 个热身包并等待计数达到 3；超时返回错误。
func warmupRaw(handle *pcap.Handle, first []byte, captured *atomic.Int64) error {
	for i := 0; i < 5; i++ {
		if err := handle.WritePacketData(first); err != nil {
			return skipf("warmup send failed: %v (try running with sudo)", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	deadline := time.After(3 * time.Second)
	for captured.Load() < 3 {
		select {
		case <-deadline:
			return skipf("capture did not receive warmup packets within timeout (%d/3); the wire may not work on this interface (try running with sudo)", captured.Load())
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

// drainDiscard 在超时时间内丢弃通道中的残留数据包。
func drainDiscard(captureCh <-chan wire.RawPacket, timeout time.Duration) {
	deadline := time.After(timeout)
	for {
		select {
		case _, ok := <-captureCh:
			if !ok {
				return
			}
		case <-deadline:
			return
		}
	}
}

// stopAndDrain 通知抓取 goroutine 停止并排空通道，避免 gopacket Close 的 munmap 竞态。
func stopAndDrain(stopCh chan struct{}, captureCh <-chan wire.RawPacket) {
	close(stopCh)
	for range captureCh {
	}
}
