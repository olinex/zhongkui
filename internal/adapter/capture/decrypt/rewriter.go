package decrypt

import (
	"encoding/binary"
	"net"
	"time"

	// 第三方
	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	rewriterEthernetHeaderLen = 14
	rewriterIPv4MinHeaderLen  = 20
	rewriterIPv6HeaderLen     = 40
	rewriterTCPMinHeaderLen   = 20

	rewriterTCPFlagFIN = 0x01
	rewriterTCPFlagSYN = 0x02
	rewriterTCPFlagRST = 0x04
	rewriterTCPFlagPSH = 0x08
	rewriterTCPFlagACK = 0x10
)

// frameTemplate 保存一个真实方向帧的链路、IP 与 TCP 头布局。
//
// prefix 包含从链路层头到 TCP 头（含选项）的全部字节，重写时整体复制；
// ipHeaderLen 与 tcpHeaderLen 均只表示头部长度，不包含原 TCP 载荷。
type frameTemplate struct {
	linkType layers.LinkType

	l2Len        int
	ipOffset     int
	ipVersion    uint8
	ipHeaderLen  int
	tcpOffset    int
	tcpHeaderLen int

	srcIP   net.IP
	dstIP   net.IP
	srcPort uint16
	dstPort uint16
	window  uint16
	prefix  []byte
}

// parseFrameTemplate 从原始帧解析可复用的头部模板。
// 仅支持未分片的 IPv4/TCP 或不含 Fragment 头的 IPv6/TCP。
func parseFrameTemplate(data []byte, linkType layers.LinkType) (*frameTemplate, error) {
	t := &frameTemplate{linkType: linkType}

	switch linkType {
	case layers.LinkTypeEthernet:
		if len(data) < rewriterEthernetHeaderLen {
			return nil, errors.Newf("decrypt: ethernet frame too short: %d", len(data))
		}
		t.l2Len = rewriterEthernetHeaderLen
		etherType := binary.BigEndian.Uint16(data[12:14])
		for rewriterIsVLANType(etherType) {
			if t.l2Len+4 > len(data) {
				return nil, errors.Newf("decrypt: truncated VLAN header at offset %d", t.l2Len)
			}
			etherType = binary.BigEndian.Uint16(data[t.l2Len+2 : t.l2Len+4])
			t.l2Len += 4
		}
		if etherType != uint16(layers.EthernetTypeIPv4) && etherType != uint16(layers.EthernetTypeIPv6) {
			return nil, errors.Wrapf(errUnsupported, "decrypt: ethertype 0x%04x", etherType)
		}
	case layers.LinkTypeLinuxSLL:
		const sllHeaderLength = 16
		if len(data) < sllHeaderLength {
			return nil, errors.Newf("decrypt: Linux SLL frame too short: %d", len(data))
		}
		t.l2Len = sllHeaderLength
		etherType := binary.BigEndian.Uint16(data[14:16])
		if etherType != uint16(layers.EthernetTypeIPv4) && etherType != uint16(layers.EthernetTypeIPv6) {
			return nil, errors.Wrapf(errUnsupported, "decrypt: SLL protocol 0x%04x", etherType)
		}
	case layers.LinkTypeLinuxSLL2:
		const sll2HeaderLength = 20
		if len(data) < sll2HeaderLength {
			return nil, errors.Newf("decrypt: Linux SLL2 frame too short: %d", len(data))
		}
		t.l2Len = sll2HeaderLength
		etherType := binary.BigEndian.Uint16(data[0:2])
		if etherType != uint16(layers.EthernetTypeIPv4) && etherType != uint16(layers.EthernetTypeIPv6) {
			return nil, errors.Wrapf(errUnsupported, "decrypt: SLL2 protocol 0x%04x", etherType)
		}
	case layers.LinkTypeRaw:
		t.l2Len = 0
	case layers.LinkTypeNull, layers.LinkTypeLoop:
		const loopbackHeaderLength = 4
		if len(data) < loopbackHeaderLength {
			return nil, errors.Newf("decrypt: loopback frame too short: %d", len(data))
		}
		t.l2Len = loopbackHeaderLength
	default:
		return nil, errors.Wrapf(errUnsupportedLink, "decrypt: link type %s(%d)", linkType, linkType)
	}

	t.ipOffset = t.l2Len
	if t.ipOffset >= len(data) {
		return nil, errors.Newf("decrypt: missing IP header")
	}

	var err error
	switch data[t.ipOffset] >> 4 {
	case 4:
		err = t.parseIPv4(data)
	case 6:
		err = t.parseIPv6(data)
	default:
		return nil, errors.Wrapf(errUnsupported, "decrypt: IP version %d", data[t.ipOffset]>>4)
	}
	if err != nil {
		return nil, err
	}

	if t.tcpOffset+rewriterTCPMinHeaderLen > len(data) {
		return nil, errors.Newf("decrypt: truncated TCP header at offset %d", t.tcpOffset)
	}
	t.tcpHeaderLen = int(data[t.tcpOffset+12]>>4) * 4
	if t.tcpHeaderLen < rewriterTCPMinHeaderLen || t.tcpOffset+t.tcpHeaderLen > len(data) {
		return nil, errors.Newf("decrypt: invalid or truncated TCP data offset %d", t.tcpHeaderLen)
	}

	t.srcPort = binary.BigEndian.Uint16(data[t.tcpOffset : t.tcpOffset+2])
	t.dstPort = binary.BigEndian.Uint16(data[t.tcpOffset+2 : t.tcpOffset+4])
	t.window = binary.BigEndian.Uint16(data[t.tcpOffset+14 : t.tcpOffset+16])
	t.prefix = append([]byte(nil), data[:t.tcpOffset+t.tcpHeaderLen]...)

	return t, nil
}

func rewriterIsVLANType(etherType uint16) bool {
	switch layers.EthernetType(etherType) {
	case layers.EthernetTypeDot1Q, layers.EthernetTypeQinQ:
		return true
	default:
		// 部分抓包将 0x9100 作为 QinQ 外层标签，gopacket 未为其定义统一常量。
		return etherType == 0x9100 || etherType == 0x9200
	}
}

func (t *frameTemplate) parseIPv4(data []byte) error {
	if t.ipOffset+rewriterIPv4MinHeaderLen > len(data) {
		return errors.Newf("decrypt: truncated IPv4 header at offset %d", t.ipOffset)
	}
	ihl := int(data[t.ipOffset]&0x0f) * 4
	if ihl < rewriterIPv4MinHeaderLen || t.ipOffset+ihl > len(data) {
		return errors.Newf("decrypt: invalid or truncated IPv4 header length %d", ihl)
	}

	fragment := binary.BigEndian.Uint16(data[t.ipOffset+6 : t.ipOffset+8])
	if fragment&0x3fff != 0 { // MF 或 fragment offset；DF(0x4000) 可保留。
		return errors.Wrapf(errUnsupported, "decrypt: fragmented IPv4 packet")
	}
	if data[t.ipOffset+9] != uint8(layers.IPProtocolTCP) {
		return errors.Wrapf(errUnsupported, "decrypt: IPv4 protocol %d is not TCP", data[t.ipOffset+9])
	}
	totalLength := int(binary.BigEndian.Uint16(data[t.ipOffset+2 : t.ipOffset+4]))
	if totalLength < ihl+rewriterTCPMinHeaderLen {
		return errors.Newf("decrypt: invalid IPv4 total length %d (IHL %d)", totalLength, ihl)
	}

	t.ipVersion = 4
	t.ipHeaderLen = ihl
	t.tcpOffset = t.ipOffset + ihl
	t.srcIP = append(net.IP(nil), data[t.ipOffset+12:t.ipOffset+16]...)
	t.dstIP = append(net.IP(nil), data[t.ipOffset+16:t.ipOffset+20]...)
	return nil
}

func (t *frameTemplate) parseIPv6(data []byte) error {
	if t.ipOffset+rewriterIPv6HeaderLen > len(data) {
		return errors.Newf("decrypt: truncated IPv6 header at offset %d", t.ipOffset)
	}

	nextHeader := data[t.ipOffset+6]
	headerLen := rewriterIPv6HeaderLen
	offset := t.ipOffset + rewriterIPv6HeaderLen
	for {
		switch layers.IPProtocol(nextHeader) {
		case layers.IPProtocolTCP:
			t.ipVersion = 6
			t.ipHeaderLen = headerLen
			t.tcpOffset = offset
			t.srcIP = append(net.IP(nil), data[t.ipOffset+8:t.ipOffset+24]...)
			t.dstIP = append(net.IP(nil), data[t.ipOffset+24:t.ipOffset+40]...)
			return nil
		case layers.IPProtocolIPv6Fragment:
			return errors.Wrapf(errUnsupported, "decrypt: IPv6 fragment header")
		case layers.IPProtocolIPv6HopByHop, layers.IPProtocolIPv6Routing, layers.IPProtocolIPv6Destination:
			if offset+2 > len(data) {
				return errors.Newf("decrypt: truncated IPv6 extension header at offset %d", offset)
			}
			extensionLen := (int(data[offset+1]) + 1) * 8
			if extensionLen <= 0 || offset+extensionLen > len(data) {
				return errors.Newf("decrypt: invalid IPv6 extension header length %d", extensionLen)
			}
			nextHeader = data[offset]
			offset += extensionLen
			headerLen += extensionLen
		default:
			return errors.Wrapf(errUnsupported, "decrypt: IPv6 next header %d is not TCP", nextHeader)
		}
	}
}

// buildFrame 复制模板头部并生成一个完全独立的明文 TCP 帧。
func buildFrame(template *frameTemplate, seq, ack uint32, flags uint8, payload []byte, ts time.Time) (*wire.RawPacket, error) {
	if template == nil {
		return nil, errors.Newf("decrypt: cannot build frame without a template")
	}
	if template.prefix == nil || template.l2Len < 0 || template.ipOffset < template.l2Len ||
		template.ipHeaderLen < 0 || template.tcpOffset != template.ipOffset+template.ipHeaderLen ||
		template.tcpHeaderLen < rewriterTCPMinHeaderLen || template.tcpOffset < template.ipOffset ||
		template.tcpOffset+template.tcpHeaderLen > len(template.prefix) ||
		template.tcpOffset+rewriterTCPMinHeaderLen > len(template.prefix) {
		return nil, errors.Newf("decrypt: invalid frame template")
	}

	ipPayloadLen := template.ipHeaderLen + template.tcpHeaderLen + len(payload)
	switch template.ipVersion {
	case 4:
		if ipPayloadLen > 65535 {
			return nil, errors.Newf("decrypt: TCP segment too large for IPv4 total length: %d", ipPayloadLen)
		}
	case 6:
		ipv6PayloadLen := template.ipHeaderLen - rewriterIPv6HeaderLen + template.tcpHeaderLen + len(payload)
		if ipv6PayloadLen > 65535 {
			return nil, errors.Newf("decrypt: TCP segment too large for IPv6 payload length: %d", ipv6PayloadLen)
		}
	default:
		return nil, errors.Newf("decrypt: unsupported IP version %d", template.ipVersion)
	}
	frameLen := template.l2Len + ipPayloadLen
	if frameLen < len(template.prefix) {
		return nil, errors.Newf("decrypt: invalid template lengths")
	}

	frame := make([]byte, frameLen)
	copy(frame, template.prefix)
	tcpEnd := template.tcpOffset + template.tcpHeaderLen
	copy(frame[tcpEnd:], payload)

	binary.BigEndian.PutUint32(frame[template.tcpOffset+4:template.tcpOffset+8], seq)
	binary.BigEndian.PutUint32(frame[template.tcpOffset+8:template.tcpOffset+12], ack)
	// 保留 data offset，清除 NS；其余 flags 位严格使用入参。
	frame[template.tcpOffset+12] &= 0xf0
	frame[template.tcpOffset+13] = flags
	// 合成报文不携带紧急指针。
	binary.BigEndian.PutUint16(frame[template.tcpOffset+18:template.tcpOffset+20], 0)
	binary.BigEndian.PutUint16(frame[template.tcpOffset+16:template.tcpOffset+18], 0)

	switch template.ipVersion {
	case 4:
		totalLength := ipPayloadLen
		binary.BigEndian.PutUint16(frame[template.ipOffset+2:template.ipOffset+4], uint16(totalLength))
		binary.BigEndian.PutUint16(frame[template.ipOffset+10:template.ipOffset+12], 0)
		ipChecksum := gopacket.ComputeChecksum(frame[template.ipOffset:template.ipOffset+template.ipHeaderLen], 0)
		binary.BigEndian.PutUint16(frame[template.ipOffset+10:template.ipOffset+12], gopacket.FoldChecksum(ipChecksum))
	case 6:
		payloadLength := template.ipHeaderLen - rewriterIPv6HeaderLen + template.tcpHeaderLen + len(payload)
		binary.BigEndian.PutUint16(frame[template.ipOffset+4:template.ipOffset+6], uint16(payloadLength))
	default:
		return nil, errors.Newf("decrypt: unsupported IP version %d", template.ipVersion)
	}

	tcpLength := template.tcpHeaderLen + len(payload)
	pseudoSum := uint32(layers.IPProtocolTCP) + uint32(tcpLength)
	switch template.ipVersion {
	case 4:
		pseudoSum = gopacket.ComputeChecksum(frame[template.ipOffset+12:template.ipOffset+20], pseudoSum)
	case 6:
		pseudoSum = gopacket.ComputeChecksum(frame[template.ipOffset+8:template.ipOffset+40], pseudoSum)
	}
	tcpChecksum := gopacket.ComputeChecksum(frame[template.tcpOffset:tcpEnd+len(payload)], pseudoSum)
	binary.BigEndian.PutUint16(frame[template.tcpOffset+16:template.tcpOffset+18], gopacket.FoldChecksum(tcpChecksum))

	return &wire.RawPacket{
		Data: frame,
		CaptureInfo: gopacket.CaptureInfo{
			Timestamp:     ts,
			CaptureLength: len(frame),
			Length:        len(frame),
		},
	}, nil
}

// swapTemplate 返回用于对向合成的模板副本：交换 IP、端口以及以太网 MAC。
func swapTemplate(t *frameTemplate) *frameTemplate {
	if t == nil {
		return nil
	}
	clone := *t
	clone.prefix = append([]byte(nil), t.prefix...)
	clone.srcIP, clone.dstIP = append(net.IP(nil), t.dstIP...), append(net.IP(nil), t.srcIP...)
	clone.srcPort, clone.dstPort = t.dstPort, t.srcPort

	if t.linkType == layers.LinkTypeEthernet && t.l2Len >= rewriterEthernetHeaderLen {
		for i := 0; i < 6; i++ {
			clone.prefix[i], clone.prefix[i+6] = t.prefix[i+6], t.prefix[i]
		}
	}

	switch t.ipVersion {
	case 4:
		for i := 0; i < 4; i++ {
			src := t.ipOffset + 12 + i
			dst := t.ipOffset + 16 + i
			clone.prefix[src], clone.prefix[dst] = t.prefix[dst], t.prefix[src]
		}
	case 6:
		for i := 0; i < 16; i++ {
			src := t.ipOffset + 8 + i
			dst := t.ipOffset + 24 + i
			clone.prefix[src], clone.prefix[dst] = t.prefix[dst], t.prefix[src]
		}
	}

	binary.BigEndian.PutUint16(clone.prefix[t.tcpOffset:t.tcpOffset+2], t.dstPort)
	binary.BigEndian.PutUint16(clone.prefix[t.tcpOffset+2:t.tcpOffset+4], t.srcPort)
	return &clone
}

// swapped 是 swapTemplate 的方法形式。
func (t *frameTemplate) swapped() *frameTemplate {
	return swapTemplate(t)
}
