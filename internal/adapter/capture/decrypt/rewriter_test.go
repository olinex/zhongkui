package decrypt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	// 第三方
	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
)

var rewriterTestTimestamp = time.Date(2026, 12, 10, 8, 0, 0, 123, time.UTC)

type rewriterTestFrameOptions struct {
	ipv6     bool
	vlan     int
	qinQ     bool
	tcpOpts  bool
	linkType layers.LinkType
	payload  []byte
	srcMAC   net.HardwareAddr
	dstMAC   net.HardwareAddr
	srcIP    net.IP
	dstIP    net.IP
	srcPort  layers.TCPPort
	dstPort  layers.TCPPort
	seq      uint32
	ack      uint32
	flags    uint8
	window   uint16
}

func defaultRewriterTestFrameOptions() rewriterTestFrameOptions {
	return rewriterTestFrameOptions{
		srcMAC:   net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x01},
		dstMAC:   net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x02},
		srcIP:    net.IPv4(192, 0, 2, 10),
		dstIP:    net.IPv4(198, 51, 100, 20),
		srcPort:  49152,
		dstPort:  443,
		seq:      1000,
		ack:      2000,
		flags:    rewriterTCPFlagACK,
		window:   64240,
		payload:  []byte("ciphertext-payload-that-is-not-copied"),
		linkType: layers.LinkTypeEthernet,
	}
}

func serializeRewriterTestFrame(t *testing.T, opts rewriterTestFrameOptions) []byte {
	t.Helper()
	if len(opts.srcIP) == 0 {
		opts.srcIP = defaultRewriterTestFrameOptions().srcIP
	}
	if len(opts.dstIP) == 0 {
		opts.dstIP = defaultRewriterTestFrameOptions().dstIP
	}

	tcp := &layers.TCP{
		SrcPort: opts.srcPort,
		DstPort: opts.dstPort,
		Seq:     opts.seq,
		Ack:     opts.ack,
		Window:  opts.window,
		PSH:     opts.flags&rewriterTCPFlagPSH != 0,
		ACK:     opts.flags&rewriterTCPFlagACK != 0,
		SYN:     opts.flags&rewriterTCPFlagSYN != 0,
		FIN:     opts.flags&rewriterTCPFlagFIN != 0,
		RST:     opts.flags&rewriterTCPFlagRST != 0,
	}
	if opts.tcpOpts {
		tcp.Options = []layers.TCPOption{
			{OptionType: layers.TCPOptionKindMSS, OptionData: []byte{0x05, 0xb4}},
			{OptionType: layers.TCPOptionKindNop},
			{OptionType: layers.TCPOptionKindWindowScale, OptionData: []byte{7}},
		}
	}

	ip := gopacket.NetworkLayer(nil)
	var serializableIP gopacket.SerializableLayer
	if opts.ipv6 {
		ip6 := &layers.IPv6{
			Version:    6,
			NextHeader: layers.IPProtocolTCP,
			HopLimit:   64,
			SrcIP:      opts.srcIP,
			DstIP:      opts.dstIP,
		}
		ip = ip6
		serializableIP = ip6
	} else {
		ip4 := &layers.IPv4{
			Version:  4,
			IHL:      5,
			TTL:      64,
			Id:       0x1234,
			Protocol: layers.IPProtocolTCP,
			SrcIP:    opts.srcIP,
			DstIP:    opts.dstIP,
		}
		ip = ip4
		serializableIP = ip4
	}
	if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatalf("set TCP checksum network layer: %v", err)
	}

	buf := gopacket.NewSerializeBuffer()
	serializeOpts := gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}
	var layersToSerialize []gopacket.SerializableLayer
	var rawLinkHeader []byte

	switch opts.linkType {
	case layers.LinkTypeEthernet:
		etherType := layers.EthernetTypeIPv4
		if opts.ipv6 {
			etherType = layers.EthernetTypeIPv6
		}
		eth := &layers.Ethernet{
			SrcMAC: opts.srcMAC, DstMAC: opts.dstMAC, EthernetType: etherType,
		}
		layersToSerialize = append(layersToSerialize, eth)
		next := layers.EthernetTypeIPv4
		if opts.ipv6 {
			next = layers.EthernetTypeIPv6
		}
		if opts.qinQ {
			eth.EthernetType = layers.EthernetTypeQinQ
			layersToSerialize = append(layersToSerialize, &layers.Dot1Q{
				VLANIdentifier: 100, Type: layers.EthernetTypeDot1Q,
			})
			layersToSerialize = append(layersToSerialize, &layers.Dot1Q{
				VLANIdentifier: uint16(opts.vlan), Type: next,
			})
		} else if opts.vlan != 0 {
			eth.EthernetType = layers.EthernetTypeDot1Q
			layersToSerialize = append(layersToSerialize, &layers.Dot1Q{
				VLANIdentifier: uint16(opts.vlan), Type: next,
			})
		}
	case layers.LinkTypeLinuxSLL:
		etherType := layers.EthernetTypeIPv4
		if opts.ipv6 {
			etherType = layers.EthernetTypeIPv6
		}
		sll := make([]byte, 16)
		binary.BigEndian.PutUint16(sll[0:2], uint16(layers.LinuxSLLPacketTypeOutgoing))
		binary.BigEndian.PutUint16(sll[2:4], 1)
		binary.BigEndian.PutUint16(sll[4:6], 6)
		copy(sll[6:12], opts.srcMAC)
		binary.BigEndian.PutUint16(sll[14:16], uint16(etherType))
		rawLinkHeader = sll
	case layers.LinkTypeLinuxSLL2:
		etherType := layers.EthernetTypeIPv4
		if opts.ipv6 {
			etherType = layers.EthernetTypeIPv6
		}
		sll2 := make([]byte, 20)
		binary.BigEndian.PutUint16(sll2[0:2], uint16(etherType))
		binary.BigEndian.PutUint32(sll2[4:8], 3)
		binary.BigEndian.PutUint16(sll2[8:10], uint16(layers.ARPHardwareTypeEthernet))
		sll2[10] = byte(layers.LinuxSLL2PacketTypeOutgoing)
		sll2[11] = 6
		copy(sll2[12:18], opts.srcMAC)
		rawLinkHeader = sll2
	case layers.LinkTypeNull, layers.LinkTypeLoop:
		family := layers.ProtocolFamilyIPv4
		if opts.ipv6 {
			family = layers.ProtocolFamilyIPv6BSD
		}
		layersToSerialize = append(layersToSerialize, &layers.Loopback{Family: family})
	case layers.LinkTypeRaw:
		// Raw IP 没有链路层，直接从 IP 开始序列化。
	default:
		t.Fatalf("unsupported test link type %v", opts.linkType)
	}

	layersToSerialize = append(layersToSerialize, serializableIP, tcp, gopacket.Payload(opts.payload))
	if err := gopacket.SerializeLayers(buf, serializeOpts, layersToSerialize...); err != nil {
		t.Fatalf("serialize reference frame: %v", err)
	}
	frame := make([]byte, 0, len(rawLinkHeader)+len(buf.Bytes()))
	frame = append(frame, rawLinkHeader...)
	frame = append(frame, buf.Bytes()...)
	return frame
}

func parseRewriterTestPacket(t *testing.T, raw *wire.RawPacket, linkType layers.LinkType) (gopacket.Packet, *layers.TCP) {
	t.Helper()
	if raw == nil {
		t.Fatal("nil synthesized packet")
	}
	if raw.Err != nil {
		t.Fatalf("unexpected packet error: %v", raw.Err)
	}
	if raw.CaptureInfo.Timestamp.IsZero() {
		t.Fatal("synthesized packet timestamp is zero")
	}
	if raw.CaptureInfo.CaptureLength != len(raw.Data) || raw.CaptureInfo.Length != len(raw.Data) {
		t.Fatalf("capture lengths (%d, %d), data len %d", raw.CaptureInfo.CaptureLength, raw.CaptureInfo.Length, len(raw.Data))
	}
	packet := gopacket.NewPacket(raw.Data, linkType, gopacket.Default)
	if errLayer := packet.ErrorLayer(); errLayer != nil {
		t.Fatalf("decode synthesized frame: %v", errLayer.Error())
	}
	tcpLayer, ok := packet.Layer(layers.LayerTypeTCP).(*layers.TCP)
	if !ok {
		t.Fatal("TCP layer missing")
	}
	return packet, tcpLayer
}

func verifyRewriterTestTCPChecksum(t *testing.T, packet gopacket.Packet, tcpLayer *layers.TCP) {
	t.Helper()
	var network gopacket.NetworkLayer
	if ip4 := packet.Layer(layers.LayerTypeIPv4); ip4 != nil {
		network = ip4.(*layers.IPv4)
		if _, result := network.(*layers.IPv4).VerifyChecksum(); !result.Valid {
			t.Fatalf("IPv4 header checksum invalid: actual=%d correct=%d", result.Actual, result.Correct)
		}
	} else {
		network = packet.Layer(layers.LayerTypeIPv6).(*layers.IPv6)
	}
	if err := tcpLayer.SetNetworkLayerForChecksum(network); err != nil {
		t.Fatalf("set checksum verification network: %v", err)
	}
	want, err := tcpLayer.ComputeChecksum()
	if err != nil {
		t.Fatalf("recompute TCP checksum: %v", err)
	}
	if want != 0 {
		t.Fatalf("TCP checksum verification failed: recomputed residue 0x%04x, checksum 0x%04x", want, tcpLayer.Checksum)
	}
}

func TestBuildFrameIPv4VLANOptions(t *testing.T) {
	opts := defaultRewriterTestFrameOptions()
	opts.vlan = 100
	opts.qinQ = true
	opts.tcpOpts = true
	reference := serializeRewriterTestFrame(t, opts)
	template, err := parseFrameTemplate(reference, opts.linkType)
	if err != nil {
		t.Fatalf("parse template: %v", err)
	}

	plaintext := []byte("GET / HTTP/1.1\r\nHost: example.test\r\n\r\n")
	raw, err := buildFrame(template, 0x10203040, 0x50607080, rewriterTCPFlagACK|rewriterTCPFlagPSH, plaintext, rewriterTestTimestamp)
	if err != nil {
		t.Fatalf("build frame: %v", err)
	}
	// 修改模板与输入不能影响已生成帧。
	template.prefix[template.tcpOffset] ^= 0xff
	plaintext[0] = 'X'

	packet, tcpLayer := parseRewriterTestPacket(t, raw, opts.linkType)
	ip4 := packet.Layer(layers.LayerTypeIPv4).(*layers.IPv4)
	if ip4.SrcIP.String() != opts.srcIP.String() || ip4.DstIP.String() != opts.dstIP.String() {
		t.Fatalf("IP endpoints changed: %s -> %s", ip4.SrcIP, ip4.DstIP)
	}
	if ip4.Id != 0x1234 || ip4.TTL != 64 {
		t.Fatalf("IPv4 ID/TTL not preserved: id=%d ttl=%d", ip4.Id, ip4.TTL)
	}
	if int(ip4.Length) != len(raw.Data)-template.ipOffset {
		t.Fatalf("IPv4 total length = %d, frame IP length = %d", ip4.Length, len(raw.Data)-template.ipOffset)
	}
	if tcpLayer.SrcPort != opts.srcPort || tcpLayer.DstPort != opts.dstPort || tcpLayer.Window != opts.window {
		t.Fatalf("TCP ports/window changed: %d -> %d window %d", tcpLayer.SrcPort, tcpLayer.DstPort, tcpLayer.Window)
	}
	if tcpLayer.Seq != 0x10203040 || tcpLayer.Ack != 0x50607080 {
		t.Fatalf("seq/ack = %d/%d", tcpLayer.Seq, tcpLayer.Ack)
	}
	if !tcpLayer.ACK || !tcpLayer.PSH || tcpLayer.SYN || tcpLayer.FIN || tcpLayer.RST || tcpLayer.URG {
		t.Fatalf("unexpected TCP flags: %+v", tcpLayer)
	}
	if tcpLayer.DataOffset != 7 || len(tcpLayer.Options) != 3 {
		t.Fatalf("TCP options not preserved: offset=%d options=%v", tcpLayer.DataOffset, tcpLayer.Options)
	}
	if !bytes.Equal(tcpLayer.Payload, []byte("GET / HTTP/1.1\r\nHost: example.test\r\n\r\n")) {
		t.Fatalf("TCP payload = %q", tcpLayer.Payload)
	}
	verifyRewriterTestTCPChecksum(t, packet, tcpLayer)

	eth := packet.Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
	if !bytes.Equal(eth.SrcMAC, opts.srcMAC) || !bytes.Equal(eth.DstMAC, opts.dstMAC) {
		t.Fatalf("Ethernet addresses changed: %s -> %s", eth.SrcMAC, eth.DstMAC)
	}
}

func TestBuildFrameIPv6(t *testing.T) {
	opts := defaultRewriterTestFrameOptions()
	opts.ipv6 = true
	opts.srcIP = net.ParseIP("2001:db8::10")
	opts.dstIP = net.ParseIP("2001:db8::20")
	opts.tcpOpts = true
	reference := serializeRewriterTestFrame(t, opts)
	template, err := parseFrameTemplate(reference, opts.linkType)
	if err != nil {
		t.Fatalf("parse IPv6 template: %v", err)
	}

	plaintext := []byte("ipv6-plaintext")
	raw, err := buildFrame(template, 42, 84, rewriterTCPFlagACK, plaintext, rewriterTestTimestamp)
	if err != nil {
		t.Fatalf("build IPv6 frame: %v", err)
	}
	packet, tcpLayer := parseRewriterTestPacket(t, raw, opts.linkType)
	ip6 := packet.Layer(layers.LayerTypeIPv6).(*layers.IPv6)
	if !ip6.SrcIP.Equal(opts.srcIP) || !ip6.DstIP.Equal(opts.dstIP) {
		t.Fatalf("IPv6 endpoints changed: %s -> %s", ip6.SrcIP, ip6.DstIP)
	}
	if int(ip6.Length) != len(raw.Data)-template.ipOffset-rewriterIPv6HeaderLen {
		t.Fatalf("IPv6 payload length = %d, actual = %d", ip6.Length, len(raw.Data)-template.ipOffset-rewriterIPv6HeaderLen)
	}
	if !bytes.Equal(tcpLayer.Payload, plaintext) {
		t.Fatalf("payload = %q, want %q", tcpLayer.Payload, plaintext)
	}
	verifyRewriterTestTCPChecksum(t, packet, tcpLayer)
}

func TestBuildFrameLinkTypes(t *testing.T) {
	for _, linkType := range []layers.LinkType{
		layers.LinkTypeEthernet,
		layers.LinkTypeLinuxSLL,
		layers.LinkTypeLinuxSLL2,
		layers.LinkTypeRaw,
		layers.LinkTypeNull,
		layers.LinkTypeLoop,
	} {
		t.Run(linkType.String(), func(t *testing.T) {
			opts := defaultRewriterTestFrameOptions()
			opts.linkType = linkType
			opts.payload = []byte("old payload")
			reference := serializeRewriterTestFrame(t, opts)
			template, err := parseFrameTemplate(reference, linkType)
			if err != nil {
				t.Fatalf("parse template: %v", err)
			}
			raw, err := buildFrame(template, 11, 22, rewriterTCPFlagSYN|rewriterTCPFlagACK, []byte("new"), rewriterTestTimestamp)
			if err != nil {
				t.Fatalf("build frame: %v", err)
			}
			packet, tcpLayer := parseRewriterTestPacket(t, raw, linkType)
			if !bytes.Equal(tcpLayer.Payload, []byte("new")) {
				t.Fatalf("payload = %q", tcpLayer.Payload)
			}
			if !tcpLayer.SYN || !tcpLayer.ACK || tcpLayer.PSH {
				t.Fatalf("flags not replaced: %+v", tcpLayer)
			}
			verifyRewriterTestTCPChecksum(t, packet, tcpLayer)
		})
	}
}

func TestParseFrameTemplateRejectsUnsupported(t *testing.T) {
	opts := defaultRewriterTestFrameOptions()
	reference := serializeRewriterTestFrame(t, opts)
	if _, err := parseFrameTemplate(reference, layers.LinkTypePPP); !errors.Is(err, errUnsupportedLink) {
		t.Fatalf("unsupported link error = %v, want errUnsupportedLink", err)
	}

	fragmented := append([]byte(nil), reference...)
	fragmentOffset := 14 + 6
	binary.BigEndian.PutUint16(fragmented[fragmentOffset:fragmentOffset+2], 0x2000)
	if _, err := parseFrameTemplate(fragmented, layers.LinkTypeEthernet); !errors.Is(err, errUnsupported) {
		t.Fatalf("IPv4 fragment error = %v, want errUnsupported", err)
	}

	ipv6Opts := defaultRewriterTestFrameOptions()
	ipv6Opts.ipv6 = true
	ipv6Opts.srcIP = net.ParseIP("2001:db8::10")
	ipv6Opts.dstIP = net.ParseIP("2001:db8::20")
	ipv6Frame := serializeRewriterTestFrame(t, ipv6Opts)
	ipv6Frame[14+6] = uint8(layers.IPProtocolIPv6Fragment)
	fragmentHeader := make([]byte, 8)
	fragmentHeader[0] = uint8(layers.IPProtocolTCP)
	ipv6Frame = append(ipv6Frame[:54], append(fragmentHeader, ipv6Frame[54:]...)...)
	binary.BigEndian.PutUint16(ipv6Frame[14+4:14+6], uint16(len(ipv6Frame)-14-40))
	if _, err := parseFrameTemplate(ipv6Frame, layers.LinkTypeEthernet); !errors.Is(err, errUnsupported) {
		t.Fatalf("IPv6 fragment error = %v, want errUnsupported", err)
	}
}

func TestFlowSequencerMissingAllHandshake(t *testing.T) {
	cOpts := defaultRewriterTestFrameOptions()
	cOpts.seq = 1000
	c2sTemplate := mustRewriterTestTemplate(t, cOpts)
	sOpts := cOpts
	sOpts.srcMAC, sOpts.dstMAC = cOpts.dstMAC, cOpts.srcMAC
	sOpts.srcIP, sOpts.dstIP = cOpts.dstIP, cOpts.srcIP
	sOpts.srcPort, sOpts.dstPort = cOpts.dstPort, cOpts.srcPort
	sOpts.seq = 5000
	s2cTemplate := mustRewriterTestTemplate(t, sOpts)

	seq := newFlowSequencer()
	seq.setISN(true, 1000, false, c2sTemplate, rewriterTestTimestamp)
	seq.setISN(false, 5000, false, s2cTemplate, rewriterTestTimestamp)

	frames, err := seq.ensureHandshakeChecked()
	if err != nil {
		t.Fatalf("ensure handshake: %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("handshake frame count = %d, want 3", len(frames))
	}
	_, syn := parseRewriterTestPacket(t, frames[0], layers.LinkTypeEthernet)
	assertRewriterTestTCPSeqAckFlags(t, syn, 1000, 0, false, true, false, false)
	if syn.ACK {
		t.Fatal("SYN must not have ACK")
	}
	_, synAck := parseRewriterTestPacket(t, frames[1], layers.LinkTypeEthernet)
	assertRewriterTestTCPSeqAckFlags(t, synAck, 5000, 1001, false, true, false, true)
	if !synAck.ACK {
		t.Fatal("SYN-ACK must have ACK")
	}
	_, ack := parseRewriterTestPacket(t, frames[2], layers.LinkTypeEthernet)
	assertRewriterTestTCPSeqAckFlags(t, ack, 1001, 5001, false, false, false, true)

	if again, err := seq.ensureHandshakeChecked(); err != nil || len(again) != 0 {
		t.Fatalf("second ensureHandshakeChecked returned %d frames, err=%v", len(again), err)
	}

	data1, err := seq.data(true, []byte("abc"), rewriterTestTimestamp)
	if err != nil {
		t.Fatalf("first data: %v", err)
	}
	_, tcp1 := parseRewriterTestPacket(t, data1, layers.LinkTypeEthernet)
	assertRewriterTestTCPSeqAckFlags(t, tcp1, 1001, 5001, false, false, true, true)
	data2, err := seq.data(true, []byte("de"), rewriterTestTimestamp.Add(time.Second))
	if err != nil {
		t.Fatalf("second data: %v", err)
	}
	_, tcp2 := parseRewriterTestPacket(t, data2, layers.LinkTypeEthernet)
	assertRewriterTestTCPSeqAckFlags(t, tcp2, 1004, 5001, false, false, true, true)

	serverData, err := seq.data(false, []byte("response"), rewriterTestTimestamp)
	if err != nil {
		t.Fatalf("server data: %v", err)
	}
	_, serverTCP := parseRewriterTestPacket(t, serverData, layers.LinkTypeEthernet)
	if serverTCP.SrcPort != 443 || serverTCP.DstPort != 49152 {
		t.Fatalf("server direction ports = %d -> %d", serverTCP.SrcPort, serverTCP.DstPort)
	}
	clientData3, err := seq.data(true, []byte("f"), rewriterTestTimestamp)
	if err != nil {
		t.Fatalf("third client data: %v", err)
	}
	_, tcp3 := parseRewriterTestPacket(t, clientData3, layers.LinkTypeEthernet)
	if tcp3.Ack != 5009 {
		t.Fatalf("client ack after server 8 bytes = %d, want 5009", tcp3.Ack)
	}

	fin, err := seq.fin(true, rewriterTestTimestamp)
	if err != nil {
		t.Fatalf("client FIN: %v", err)
	}
	_, finTCP := parseRewriterTestPacket(t, fin, layers.LinkTypeEthernet)
	assertRewriterTestTCPSeqAckFlags(t, finTCP, 1007, 5009, true, false, false, true)
	rst, err := seq.rst(true, rewriterTestTimestamp)
	if err != nil {
		t.Fatalf("client RST: %v", err)
	}
	_, rstTCP := parseRewriterTestPacket(t, rst, layers.LinkTypeEthernet)
	assertRewriterTestTCPSeqAckFlags(t, rstTCP, 1008, 5009, false, false, false, true)
	if !rstTCP.RST || rstTCP.FIN {
		t.Fatalf("RST flags incorrect: %+v", rstTCP)
	}
}

func TestFlowSequencerCapturedSYNAndThirdACK(t *testing.T) {
	cOpts := defaultRewriterTestFrameOptions()
	cOpts.seq = 1000
	cTemplate := mustRewriterTestTemplate(t, cOpts)
	sOpts := cOpts
	sOpts.srcIP, sOpts.dstIP = cOpts.dstIP, cOpts.srcIP
	sOpts.srcPort, sOpts.dstPort = cOpts.dstPort, cOpts.srcPort
	sTemplate := mustRewriterTestTemplate(t, sOpts)

	seq := newFlowSequencer()
	seq.setISN(true, 1000, true, cTemplate, rewriterTestTimestamp)
	seq.setISN(false, 5000, true, sTemplate, rewriterTestTimestamp)
	seq.markThirdAck()

	frames, err := seq.ensureHandshakeChecked()
	if err != nil {
		t.Fatalf("fully captured handshake error = %v", err)
	}
	if len(frames) != 0 {
		t.Fatalf("fully captured handshake returned %d frames", len(frames))
	}
}

func TestFlowSequencerOnlyMissingThirdACK(t *testing.T) {
	cOpts := defaultRewriterTestFrameOptions()
	cTemplate := mustRewriterTestTemplate(t, cOpts)
	seq := newFlowSequencer()
	seq.setISN(true, 1000, true, cTemplate, rewriterTestTimestamp)
	seq.setISN(false, 5000, true, nil, rewriterTestTimestamp)

	frames, err := seq.ensureHandshakeChecked()
	if err != nil {
		t.Fatalf("ensure handshake: %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("handshake frames = %d, want only third ACK", len(frames))
	}
	_, ack := parseRewriterTestPacket(t, frames[0], layers.LinkTypeEthernet)
	if ack.Seq != 1001 || ack.Ack != 5001 || !ack.ACK || ack.SYN {
		t.Fatalf("unexpected third ACK: seq=%d ack=%d SYN=%v ACK=%v", ack.Seq, ack.Ack, ack.SYN, ack.ACK)
	}
}

func TestFlowSequencerWithoutTemplateReturnsError(t *testing.T) {
	seq := newFlowSequencer()
	seq.setISN(true, 1, false, nil, rewriterTestTimestamp)
	seq.setISN(false, 2, false, nil, rewriterTestTimestamp)
	if frames, err := seq.ensureHandshakeChecked(); err == nil || len(frames) != 0 {
		t.Fatalf("ensureHandshakeChecked without template = %d frames, err=%v", len(frames), err)
	}
	if _, err := seq.data(true, []byte("x"), rewriterTestTimestamp); err == nil {
		t.Fatal("data without template succeeded")
	}
}

func TestFlowSequencerOnlyClientTemplateSwapsForServer(t *testing.T) {
	cOpts := defaultRewriterTestFrameOptions()
	cTemplate := mustRewriterTestTemplate(t, cOpts)
	seq := newFlowSequencer()
	seq.setISN(true, 1000, false, cTemplate, rewriterTestTimestamp)
	seq.setISN(false, 5000, false, nil, rewriterTestTimestamp)

	frames, err := seq.ensureHandshakeChecked()
	if err != nil {
		t.Fatalf("ensure handshake with swapped template: %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("frames = %d, want 3", len(frames))
	}
	_, synAck := parseRewriterTestPacket(t, frames[1], layers.LinkTypeEthernet)
	if synAck.SrcPort != 443 || synAck.DstPort != 49152 {
		t.Fatalf("swapped SYN-ACK ports = %d -> %d", synAck.SrcPort, synAck.DstPort)
	}
	data, err := seq.data(false, []byte("s"), rewriterTestTimestamp)
	if err != nil {
		t.Fatalf("server data: %v", err)
	}
	packet, tcp := parseRewriterTestPacket(t, data, layers.LinkTypeEthernet)
	ip4 := packet.Layer(layers.LayerTypeIPv4).(*layers.IPv4)
	if ip4.SrcIP.String() != cOpts.dstIP.String() || ip4.DstIP.String() != cOpts.srcIP.String() {
		t.Fatalf("swapped IP endpoints = %s -> %s", ip4.SrcIP, ip4.DstIP)
	}
	if tcp.Seq != 5001 {
		t.Fatalf("server seq = %d, want 5001", tcp.Seq)
	}
}

func TestFlowSequencerSequenceWraparound(t *testing.T) {
	cOpts := defaultRewriterTestFrameOptions()
	seq := newFlowSequencer()
	seq.setISN(true, 0xffffffff, true, mustRewriterTestTemplate(t, cOpts), rewriterTestTimestamp)
	seq.setISN(false, 100, true, nil, rewriterTestTimestamp)
	seq.s2c.template = seq.c2s.template.swapped()

	frame, err := seq.data(true, []byte{1, 2, 3}, rewriterTestTimestamp)
	if err != nil {
		t.Fatalf("data near wrap: %v", err)
	}
	_, tcp := parseRewriterTestPacket(t, frame, layers.LinkTypeEthernet)
	if tcp.Seq != 0 {
		t.Fatalf("wrapped seq = %d, want 0", tcp.Seq)
	}
}

func mustRewriterTestTemplate(t *testing.T, opts rewriterTestFrameOptions) *frameTemplate {
	t.Helper()
	data := serializeRewriterTestFrame(t, opts)
	tmpl, err := parseFrameTemplate(data, opts.linkType)
	if err != nil {
		t.Fatalf("parse test template: %v", err)
	}
	return tmpl
}

func assertRewriterTestTCPSeqAckFlags(t *testing.T, tcp *layers.TCP, seq, ack uint32, fin, syn, psh, wantACK bool) {
	t.Helper()
	if tcp.Seq != seq || tcp.Ack != ack {
		t.Fatalf("seq/ack = %d/%d, want %d/%d", tcp.Seq, tcp.Ack, seq, ack)
	}
	if tcp.FIN != fin || tcp.SYN != syn || tcp.PSH != psh || tcp.ACK != wantACK {
		t.Fatalf("flags FIN=%v SYN=%v PSH=%v ACK=%v, want FIN=%v SYN=%v PSH=%v ACK=%v",
			tcp.FIN, tcp.SYN, tcp.PSH, tcp.ACK, fin, syn, psh, wantACK)
	}
}
