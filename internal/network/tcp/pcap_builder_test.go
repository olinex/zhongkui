// 本文件提供合成 TCP 会话 pcap 的构造器，供 TCP 重组与协议检测用例复用：
// 按会话步骤（握手、双向数据、FIN/RST）自动维护序号与确认号，
// 支持以太网 + IPv4/IPv6 以及可选的 802.1Q VLAN 标签，并写出标准 pcap 文件。
package tcp

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"github.com/gopacket/gopacket/pcapgo"
)

// 合成抓包的默认端点与序号参数。
const (
	pcapDefaultClientIPv4 = "192.168.1.10"
	pcapDefaultServerIPv4 = "93.184.216.34"
	pcapDefaultClientIPv6 = "2001:db8::10"
	pcapDefaultServerIPv6 = "2001:db8::20"
	pcapDefaultClientPort = layers.TCPPort(51234)
	pcapDefaultServerPort = layers.TCPPort(80)
	pcapDefaultClientISN  = uint32(1000)
	pcapDefaultServerISN  = uint32(5000)
	// pcapMaxSnapLen 是写 pcap 文件头时声明的最大抓取长度。
	pcapMaxSnapLen = 65535
)

// pcapBaseTime 是合成抓包的时间戳基准，每追加一个包递增 1ms。
var pcapBaseTime = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

// 合成抓包使用的固定 MAC 地址。
var (
	pcapClientMAC = net.HardwareAddr{0x00, 0x11, 0x22, 0x33, 0x44, 0x55}
	pcapServerMAC = net.HardwareAddr{0x66, 0x77, 0x88, 0x99, 0xAA, 0xBB}
)

// pcapLinkSpec 描述合成抓包的链路层与网络层封装。
type pcapLinkSpec struct {
	IPv6       bool           // true 生成 Ethernet+IPv6+TCP；false 生成 Ethernet+IPv4+TCP
	VLAN       uint16         // 非 0 时在以太网头后插入 802.1Q 标签
	ClientIP   string         // 为空用默认 "192.168.1.10"（IPv6 用 "2001:db8::10"）
	ServerIP   string         // 为空用默认 "93.184.216.34"（IPv6 用 "2001:db8::20"）
	ClientPort layers.TCPPort // 为 0 用默认 51234
	ServerPort layers.TCPPort // 为 0 用默认 80
}

// pcapSessionBuilder 按 TCP 会话步骤累积数据包并写出 pcap 文件。
type pcapSessionBuilder struct {
	link       pcapLinkSpec   // 链路层与网络层封装描述
	clientIP   net.IP         // 解析后的客户端地址
	serverIP   net.IP         // 解析后的服务端地址
	clientPort layers.TCPPort // 客户端端口
	serverPort layers.TCPPort // 服务端端口
	clientISNv uint32         // 客户端初始序号
	serverISNv uint32         // 服务端初始序号
	clientNext uint32         // 客户端方向下一个期望序号
	serverNext uint32         // 服务端方向下一个期望序号
	packets    [][]byte       // 已序列化的以太网帧
	err        error          // 构造过程中的首个错误，写文件时报出
}

// newPcapSession 按 link 描述的封装创建会话构造器，未显式指定的字段使用默认值。
func newPcapSession(link pcapLinkSpec) *pcapSessionBuilder {
	b := &pcapSessionBuilder{
		link:       link,
		clientPort: link.ClientPort,
		serverPort: link.ServerPort,
		clientISNv: pcapDefaultClientISN,
		serverISNv: pcapDefaultServerISN,
	}
	if b.clientPort == 0 {
		b.clientPort = pcapDefaultClientPort
	}
	if b.serverPort == 0 {
		b.serverPort = pcapDefaultServerPort
	}

	clientIP, serverIP := link.ClientIP, link.ServerIP
	if link.IPv6 {
		if clientIP == "" {
			clientIP = pcapDefaultClientIPv6
		}
		if serverIP == "" {
			serverIP = pcapDefaultServerIPv6
		}
	} else {
		if clientIP == "" {
			clientIP = pcapDefaultClientIPv4
		}
		if serverIP == "" {
			serverIP = pcapDefaultServerIPv4
		}
	}
	b.clientIP = net.ParseIP(clientIP)
	b.serverIP = net.ParseIP(serverIP)
	if b.clientIP == nil {
		b.err = fmt.Errorf("invalid client ip %q", clientIP)
	}
	if b.serverIP == nil && b.err == nil {
		b.err = fmt.Errorf("invalid server ip %q", serverIP)
	}
	if link.IPv6 && b.err == nil && (b.clientIP.To4() != nil || b.serverIP.To4() != nil) {
		b.err = fmt.Errorf("ipv6 session with non-ipv6 address: %q / %q", clientIP, serverIP)
	}

	b.clientNext = b.clientISN() + 1
	b.serverNext = b.serverISN() + 1
	return b
}

// clientISN 返回客户端初始序号（默认 1000）。
func (b *pcapSessionBuilder) clientISN() uint32 { return b.clientISNv }

// serverISN 返回服务端初始序号（默认 5000）。
func (b *pcapSessionBuilder) serverISN() uint32 { return b.serverISNv }

// handshake 追加三次握手的三个数据包：SYN(c2s) / SYN-ACK(s2c) / ACK(c2s)。
func (b *pcapSessionBuilder) handshake() *pcapSessionBuilder {
	b.clientNext = b.clientISN() + 1
	b.serverNext = b.serverISN() + 1

	b.appendPacket(true, b.clientISN(), 0, nil, func(tcp *layers.TCP) {
		tcp.SYN = true
	})
	b.appendPacket(false, b.serverISN(), b.clientISN()+1, nil, func(tcp *layers.TCP) {
		tcp.SYN = true
		tcp.ACK = true
	})
	b.appendPacket(true, b.clientNext, b.serverNext, nil, func(tcp *layers.TCP) {
		tcp.ACK = true
	})
	return b
}

// send 按该方向期望序号发送数据，并携带对端期望序号作为确认号。
func (b *pcapSessionBuilder) send(c2s bool, payload []byte) *pcapSessionBuilder {
	b.appendPacket(c2s, b.nextSeq(c2s), b.nextSeq(!c2s), payload, func(tcp *layers.TCP) {
		tcp.PSH = true
		tcp.ACK = true
	})
	b.advance(c2s, uint32(len(payload)))
	return b
}

// sendAt 使用显式序号发送数据（用于乱序/重传构造），仅推进本方向期望序号。
func (b *pcapSessionBuilder) sendAt(c2s bool, seq uint32, payload []byte) *pcapSessionBuilder {
	b.appendPacket(c2s, seq, b.nextSeq(!c2s), payload, func(tcp *layers.TCP) {
		tcp.PSH = true
		tcp.ACK = true
	})
	if next := seq + uint32(len(payload)); next > b.nextSeq(c2s) {
		b.setNextSeq(c2s, next)
	}
	return b
}

// fin 在该方向追加一个 FIN 报文，并消耗 1 个序号。
func (b *pcapSessionBuilder) fin(c2s bool) *pcapSessionBuilder {
	b.appendPacket(c2s, b.nextSeq(c2s), b.nextSeq(!c2s), nil, func(tcp *layers.TCP) {
		tcp.FIN = true
		tcp.ACK = true
	})
	b.advance(c2s, 1)
	return b
}

// rst 在该方向追加一个 RST 报文，并消耗 1 个序号。
func (b *pcapSessionBuilder) rst(c2s bool) *pcapSessionBuilder {
	b.appendPacket(c2s, b.nextSeq(c2s), b.nextSeq(!c2s), nil, func(tcp *layers.TCP) {
		tcp.RST = true
		tcp.ACK = true
	})
	b.advance(c2s, 1)
	return b
}

// write 把累积的数据包写入 path 处的 pcap 文件。调用方需保证目录已存在。
func (b *pcapSessionBuilder) write(t *testing.T, path string) {
	t.Helper()
	if b.err != nil {
		t.Fatalf("构建合成抓包失败 (%s): %v", path, b.err)
	}
	dir := filepath.Dir(path)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("合成抓包输出目录不存在: %s", dir)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("创建抓包文件失败 %s: %v", path, err)
	}
	writer := pcapgo.NewWriter(f)
	if err := writer.WriteFileHeader(pcapMaxSnapLen, layers.LinkTypeEthernet); err != nil {
		f.Close()
		t.Fatalf("写入抓包文件头失败 %s: %v", path, err)
	}
	for i, data := range b.packets {
		info := gopacket.CaptureInfo{
			Timestamp:     pcapBaseTime.Add(time.Duration(i) * time.Millisecond),
			CaptureLength: len(data),
			Length:        len(data),
		}
		if err := writer.WritePacket(info, data); err != nil {
			f.Close()
			t.Fatalf("写入第 %d 个数据包失败 %s: %v", i, path, err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatalf("关闭抓包文件失败 %s: %v", path, err)
	}
}

// nextSeq 返回该方向下一个期望序号。
func (b *pcapSessionBuilder) nextSeq(c2s bool) uint32 {
	if c2s {
		return b.clientNext
	}
	return b.serverNext
}

// setNextSeq 设置该方向下一个期望序号。
func (b *pcapSessionBuilder) setNextSeq(c2s bool, seq uint32) {
	if c2s {
		b.clientNext = seq
		return
	}
	b.serverNext = seq
}

// advance 推进该方向期望序号。
func (b *pcapSessionBuilder) advance(c2s bool, n uint32) {
	b.setNextSeq(c2s, b.nextSeq(c2s)+n)
}

// appendPacket 追加一个数据包：端口、序号与确认号由此处补齐，
// 标志位与 TCP 选项由 mutate 设置；先发生错误后不再追加。
func (b *pcapSessionBuilder) appendPacket(c2s bool, seq, ack uint32, payload []byte, mutate func(*layers.TCP)) {
	if b.err != nil {
		return
	}
	tcp := layers.TCP{
		Seq:    seq,
		Ack:    ack,
		Window: 65535,
	}
	if c2s {
		tcp.SrcPort, tcp.DstPort = b.clientPort, b.serverPort
	} else {
		tcp.SrcPort, tcp.DstPort = b.serverPort, b.clientPort
	}
	if mutate != nil {
		mutate(&tcp)
	}
	data, err := b.serialize(c2s, &tcp, payload)
	if err != nil {
		b.err = err
		return
	}
	b.packets = append(b.packets, data)
}

// serialize 把单个 TCP 段序列化为以太网帧（含可选 802.1Q 标签）。
func (b *pcapSessionBuilder) serialize(c2s bool, tcp *layers.TCP, payload []byte) ([]byte, error) {
	srcIP, dstIP := b.clientIP, b.serverIP
	srcMAC, dstMAC := pcapClientMAC, pcapServerMAC
	if !c2s {
		srcIP, dstIP = b.serverIP, b.clientIP
		srcMAC, dstMAC = pcapServerMAC, pcapClientMAC
	}

	ethType := layers.EthernetTypeIPv4
	if b.link.IPv6 {
		ethType = layers.EthernetTypeIPv6
	}
	ethWireType := ethType
	if b.link.VLAN != 0 {
		// 802.1Q 标签插在以太网头与网络层之间，以太网头类型改为 0x8100
		if b.link.VLAN > 0x0FFF {
			return nil, fmt.Errorf("vlan identifier %d is too high", b.link.VLAN)
		}
		ethWireType = layers.EthernetTypeDot1Q
	}
	eth := layers.Ethernet{
		SrcMAC:       srcMAC,
		DstMAC:       dstMAC,
		EthernetType: ethWireType,
	}

	buf := gopacket.NewSerializeBuffer()
	opts := gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}
	serializable := make([]gopacket.SerializableLayer, 0, 5)
	serializable = append(serializable, &eth)

	if b.link.VLAN != 0 {
		dot1q := &layers.Dot1Q{VLANIdentifier: b.link.VLAN, Type: ethType}
		serializable = append(serializable, dot1q)
	}

	if b.link.IPv6 {
		ip := &layers.IPv6{
			Version:    6,
			NextHeader: layers.IPProtocolTCP,
			HopLimit:   64,
			SrcIP:      srcIP,
			DstIP:      dstIP,
		}
		if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
			return nil, err
		}
		serializable = append(serializable, ip)
	} else {
		ip := &layers.IPv4{
			Version:  4,
			IHL:      5,
			TTL:      64,
			Protocol: layers.IPProtocolTCP,
			Id:       uint16(len(b.packets) + 1),
			SrcIP:    srcIP,
			DstIP:    dstIP,
		}
		if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
			return nil, err
		}
		serializable = append(serializable, ip)
	}

	serializable = append(serializable, tcp, gopacket.Payload(payload))
	if err := gopacket.SerializeLayers(buf, opts, serializable...); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
