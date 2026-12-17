package tcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"net/http"
	"testing"
	"time"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/pcap"
	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// TestPcapTeardownTailNotLost 基于真实抓包校验流收尾不会丢尾部事务。
//
// 抓包 testdata/http_range_reqlist.pcap 为一条长连接上的 300 个 HTTP Range 事务。
// 用例先把全部报文重放进真实重组器（此阶段解析器尚未启动，信号通道会像生产环境一样
// 被打满并丢弃尾部信号），再启动解析并立即关闭信号通道：此时尾部事务的数据已在缓冲区，
// 但没有任何信号驱动，收尾阶段必须主动排空缓冲区，否则这些事务会随流结束丢失。
func TestPcapTeardownTailNotLost(t *testing.T) {
	InitMetrics()

	const (
		pcapPath    = "testdata/http_range_reqlist.pcap"
		fixturesDir = "testdata/http_range_reqlist"
	)
	fixtures, err := loadTsharkFixtures(fixturesDir)
	if err != nil {
		t.Fatalf("加载夹具失败: %v", err)
	}
	if len(fixtures) == 0 {
		t.Fatalf("夹具目录 %s 为空", fixturesDir)
	}
	lastFixture := fixtures[len(fixtures)-1]
	lastRequestBytes, err := hex.DecodeString(lastFixture.ExpectedRequestHex)
	if err != nil {
		t.Fatalf("解码最后一条夹具请求失败: %v", err)
	}
	lastRequest, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(lastRequestBytes)))
	if err != nil || lastRequest.URL == nil {
		t.Fatalf("解析最后一条夹具请求失败: %v", err)
	}
	lastURL := lastRequest.URL.String()

	packets, err := loadPcapPackets(pcapPath)
	if err != nil {
		t.Fatalf("读取抓包失败: %v", err)
	}
	if len(packets) == 0 {
		t.Fatalf("抓包 %s 中没有 TCP 报文", pcapPath)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatalf("创建日志器失败: %v", err)
	}

	// 目标通道只承载帧记录与应用层对象；先启动消费者持续排空，避免重放阶段阻塞
	dstChan := make(chan any, 1024)
	var transports []*n.HttpTransport
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		for item := range dstChan {
			if transport, isHTTP := item.(*n.HttpTransport); isHTTP {
				transports = append(transports, transport)
			}
		}
	}()
	rsm, err := newReassembler(ctx, logger, packets[0], 100, time.Second, dstChan)
	if err != nil {
		t.Fatalf("创建重组器失败: %v", err)
	}
	defer rsm.Close()

	signalChan := make(chan any, 100)
	for _, packet := range packets[1:] {
		if err := rsm.addPacket(ctx, packet); err != nil {
			t.Fatalf("重放报文失败 (seq=%d): %v", packet.SeqNum(), err)
		}
		// 与生产侧一致：信号通道打满时丢弃信号，制造「数据已到、信号丢失」的尾部场景
		select {
		case signalChan <- nil:
		default:
		}
	}

	meta := &n.BaseMeta{
		Tenant:    "test",
		Capture:   "pcap-teardown",
		Version:   "1.0",
		SessionID: [16]byte{0x01},
	}

	done := make(chan error, 1)
	go func() {
		done <- rsm.parse(ctx, meta, signalChan, dstChan)
	}()
	// 解析启动后立即关闭信号通道：解析器只处理已缓冲的少量信号，其余消息只能靠收尾排空
	close(signalChan)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("解析未在收尾后退出")
	}

	// 解析结束即关闭目标通道，等待消费者把缓冲中的产出全部收齐
	close(dstChan)
	<-drainDone

	if len(transports) != len(fixtures) {
		t.Fatalf("流收尾丢失尾部事务: got=%d want=%d（夹具数）", len(transports), len(fixtures))
	}
	foundLast := false
	for _, transport := range transports {
		if transport.URL == lastURL {
			foundLast = true
			break
		}
	}
	if !foundLast {
		t.Fatalf("尾部事务丢失: 最后一条 URL %q 未出现在产出中", lastURL)
	}
}

// loadPcapPackets 把抓包中的 TCP 报文按顺序构建为 PacketIPv4TCP 模型。
func loadPcapPackets(path string) ([]*n.PacketIPv4TCP, error) {
	handle, err := pcap.OpenOffline(path)
	if err != nil {
		return nil, err
	}
	defer handle.Close()

	sessionID := serializer.NewHexUUIDv4()
	var packets []*n.PacketIPv4TCP
	packetSource := gopacket.NewPacketSource(handle, handle.LinkType())
	for packet := range packetSource.Packets() {
		builder := n.NewPacketModelBuilderWithLinkType(packet, sessionID, source, handle.LinkType())
		if model, ok := builder.BuildAsPacketModel().(*n.PacketIPv4TCP); ok {
			packets = append(packets, model)
		}
	}
	return packets, nil
}
