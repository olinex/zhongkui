package tcp

import (
	"bufio"
	"encoding/binary"
	"io"
	"os"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"github.com/gopacket/gopacket/pcapgo"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// pcapngMagic 是 pcapng 文件头的 Section Header Block 类型字段。
const pcapngMagic uint32 = 0x0a0d0d0a

// errStopPcapPackets 由遍历回调返回以提前结束读取，视为正常退出。
var errStopPcapPackets = errors.New("stop pcap iteration")

// forEachPcapPacket 按文件顺序把抓包中的每个报文连同其链路类型交给回调。
//
// 与 libpcap 只暴露单一链路类型不同，这里对 pcapng 启用逐包链路类型：
// 同一文件内混用 Ethernet / Linux SLL 等封装时，每个报文按其接口声明的
// 链路类型解码，避免用首个接口的类型去解析全部报文。
func forEachPcapPacket(path string, fn func(gopacket.Packet, layers.LinkType) error) error {
	file, err := os.Open(path)
	if err != nil {
		return errors.WithStack(err)
	}
	defer file.Close()

	reader := bufio.NewReader(file)
	magic, err := reader.Peek(4)
	if err != nil {
		return errors.WithStack(err)
	}
	if binary.LittleEndian.Uint32(magic) == pcapngMagic {
		return forEachNgPacket(reader, fn)
	}
	return forEachClassicPacket(reader, fn)
}

// forEachNgPacket 读取 pcapng 报文，链路类型优先取逐包附带的接口类型。
func forEachNgPacket(reader io.Reader, fn func(gopacket.Packet, layers.LinkType) error) error {
	ng, err := pcapgo.NewNgReader(reader, pcapgo.NgReaderOptions{
		WantMixedLinkType:  true,
		SkipUnknownVersion: true,
	})
	if err != nil {
		return errors.WithStack(err)
	}
	for {
		data, captureInfo, err := ng.ReadPacketData()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errors.WithStack(err)
		}
		linkType := ng.LinkType()
		if len(captureInfo.AncillaryData) > 0 {
			if perPacket, ok := captureInfo.AncillaryData[0].(layers.LinkType); ok {
				linkType = perPacket
			}
		}
		packet := gopacket.NewPacket(data, linkType, gopacket.Default)
		packet.Metadata().CaptureInfo = captureInfo
		if err := fn(packet, linkType); err != nil {
			if errors.Is(err, errStopPcapPackets) {
				return nil
			}
			return err
		}
	}
}

// forEachClassicPacket 读取 pcap 报文，整个文件共用一个链路类型。
func forEachClassicPacket(reader io.Reader, fn func(gopacket.Packet, layers.LinkType) error) error {
	classic, err := pcapgo.NewReader(reader)
	if err != nil {
		return errors.WithStack(err)
	}
	linkType := classic.LinkType()
	for {
		data, captureInfo, err := classic.ReadPacketData()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errors.WithStack(err)
		}
		packet := gopacket.NewPacket(data, linkType, gopacket.Default)
		packet.Metadata().CaptureInfo = captureInfo
		if err := fn(packet, linkType); err != nil {
			if errors.Is(err, errStopPcapPackets) {
				return nil
			}
			return err
		}
	}
}
