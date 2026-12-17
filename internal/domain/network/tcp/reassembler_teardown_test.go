package tcp

import (
	"context"
	"fmt"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	n "zhongkuisec.com/zhongkui/internal/models/network"
)

// waitHTTPTransport 从目标管道读取下一条 HttpTransport，忽略网络层帧记录。
// 超时未读到则返回 nil，供用例断言收尾阶段是否丢消息。
func waitHTTPTransport(dstChan <-chan any, timeout time.Duration) *n.HttpTransport {
	deadline := time.After(timeout)
	for {
		select {
		case item, ok := <-dstChan:
			if !ok {
				return nil
			}
			if transport, isHTTP := item.(*n.HttpTransport); isHTTP {
				return transport
			}
		case <-deadline:
			return nil
		}
	}
}

// TestReassemblerParse_CloseExtractsRemaining 校验流结束时会把缓冲区里「数据已到、
// 但信号已不再到达」的完整消息提取出来。
//
// 背景：信号通道容量有限，生产侧在通道满时会丢弃信号；若解析器只依赖信号驱动，
// 最后一条消息可能因「数据已写入缓冲区、触发它的信号却被丢弃」而在收尾时丢失。
// 本用例只投递一次信号，随后直接关闭信号通道，模拟尾部信号丢失的收尾路径。
func TestReassemblerParse_CloseExtractsRemaining(t *testing.T) {
	InitMetrics()

	Convey("流收尾时应提取缓冲区中剩余的完整消息", t, func() {
		fixture := newTestReassemblerWithHandshakeWithoutBuffer(t, 0x42)
		defer fixture.rsmCancel()
		defer fixture.rsm.Close()

		client, server := fixture.rsm.client.brw, fixture.rsm.server.brw
		for i := 0; i < 2; i++ {
			_, err := fmt.Fprintf(client, "GET /teardown/%d HTTP/1.1\r\nHost: example.com\r\n\r\n", i)
			So(err, ShouldBeNil)
			_, err = fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
			So(err, ShouldBeNil)
		}
		So(client.Flush(), ShouldBeNil)
		So(server.Flush(), ShouldBeNil)

		signalChan := make(chan any, 4)
		dstChan := fixture.dstChan
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan error, 1)
		go func() {
			done <- fixture.rsm.parse(ctx, fixture.meta, signalChan, dstChan)
		}()

		// 只投递一次信号：第一组事务被提取后，第二组不再有任何信号驱动。
		signalChan <- nil
		first := waitHTTPTransport(dstChan, 2*time.Second)
		So(first, ShouldNotBeNil)
		if first != nil {
			So(first.URL, ShouldEqual, "/teardown/0")
		}

		// 关闭信号通道触发收尾：缓冲区里第二组完整消息必须在收尾阶段被取出。
		close(signalChan)
		second := waitHTTPTransport(dstChan, 2*time.Second)
		SoMsg("流收尾时不应丢失已到达的完整事务", second, ShouldNotBeNil)
		if second != nil {
			So(second.URL, ShouldEqual, "/teardown/1")
		}

		select {
		case err := <-done:
			So(err, ShouldBeNil)
		case <-time.After(2 * time.Second):
			t.Fatal("parse 未在收尾后退出")
		}
	})
}
