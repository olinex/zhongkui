package detectors

import (
	"bufio"
	"context"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	n "zhongkuisec.com/zhongkui/internal/models/network"
)

// stubDetector 是注册表测试用的占位检测器，三个阶段的返回值均为零值。
type stubDetector struct{}

// Detect 恒不匹配，注册表测试不关心协议判定结果。
func (s *stubDetector) Detect(ctx context.Context, peek []byte, c2s bool) (bool, error) {
	return false, nil
}

// Extract 恒返回空载荷，注册表测试不会走到提取阶段。
func (s *stubDetector) Extract(ctx context.Context, clientReader, serverReader *bufio.Reader) (any, any, error) {
	return nil, nil, nil
}

// Build 恒返回空对象，注册表测试不会走到组装阶段。
func (s *stubDetector) Build(
	ctx context.Context,
	baseMeta *n.BaseMeta,
	streamMeta *StreamMeta,
	streamIndex uint32,
	clientPayload, serverPayload any,
	buildTailer BuildTailer,
) (any, error) {
	return nil, nil
}

// indexOfProtocol 返回协议在有序条目中的下标，未注册时返回 -1。
func indexOfProtocol(entries []DetectorEntry, protocol AppProtocol) int {
	for i := range entries {
		if entries[i].Protocol == protocol {
			return i
		}
	}
	return -1
}

// TestOrderedDetectorsByPriority 验证注册表按显式优先级排序，且同优先级保持注册顺序。
func TestOrderedDetectorsByPriority(t *testing.T) {
	Convey("Test ordered detector registry", t, func() {
		firstKey := AppProtocol("test-order-first")
		secondKey := AppProtocol("test-order-second")
		highestKey := AppProtocol("test-order-highest")
		lowestKey := AppProtocol("test-order-lowest")

		RegisterAppProtocolDetector(firstKey, &stubDetector{})
		RegisterAppProtocolDetector(secondKey, &stubDetector{})
		RegisterAppProtocolDetectorWithPriority(highestKey, &stubDetector{}, DetectorPriorityH2)
		RegisterAppProtocolDetectorWithPriority(lowestKey, &stubDetector{}, DetectorPriorityEncrypted)
		defer UnregisterAppProtocolDetector(firstKey)
		defer UnregisterAppProtocolDetector(secondKey)
		defer UnregisterAppProtocolDetector(highestKey)
		defer UnregisterAppProtocolDetector(lowestKey)

		Convey("Priority decides order and registration order breaks ties", func() {
			entries := OrderedDetectors()
			highest := indexOfProtocol(entries, highestKey)
			first := indexOfProtocol(entries, firstKey)
			second := indexOfProtocol(entries, secondKey)
			lowest := indexOfProtocol(entries, lowestKey)

			// 高优先级（数值小）在前，同优先级按注册顺序，最低优先级在后
			So(highest, ShouldBeGreaterThanOrEqualTo, 0)
			So(highest < first, ShouldBeTrue)
			So(first < second, ShouldBeTrue)
			So(second < lowest, ShouldBeTrue)
		})

		Convey("Iteration order is stable across calls", func() {
			expected := OrderedDetectors()
			So(len(expected), ShouldBeGreaterThan, 0)
			for i := 0; i < 5; i++ {
				got := OrderedDetectors()
				So(got, ShouldResemble, expected)
			}
		})

		Convey("Repeated registration is rejected and keeps a single entry", func() {
			So(func() {
				RegisterAppProtocolDetector(firstKey, &stubDetector{})
			}, ShouldPanicWith, `detectors: duplicate protocol "test-order-first"`)
			count := 0
			for _, entry := range OrderedDetectors() {
				if entry.Protocol == firstKey {
					count++
				}
			}
			So(count, ShouldEqual, 1)
		})

		Convey("Unregister removes the entry", func() {
			UnregisterAppProtocolDetector(secondKey)
			So(indexOfProtocol(OrderedDetectors(), secondKey), ShouldEqual, -1)
		})
	})
}

// TestEncryptedDetectorRegistered 验证加密流量检测器已随包初始化注册，且优先级低于明文协议。
func TestEncryptedDetectorRegistered(t *testing.T) {
	Convey("Test encrypted detector registration", t, func() {
		entries := OrderedDetectors()
		index := indexOfProtocol(entries, AppEncrypted)
		So(index, ShouldBeGreaterThanOrEqualTo, 0)
		So(entries[index].Priority, ShouldEqual, DetectorPriorityEncrypted)
		So(DetectorPriorityH2 < DetectorPriorityDefault, ShouldBeTrue)
		So(DetectorPriorityDefault < DetectorPriorityEncrypted, ShouldBeTrue)

		// 优先级排序后，加密检测器排在缺省优先级的明文检测器之后
		for _, entry := range entries {
			if entry.Priority == DetectorPriorityDefault {
				So(indexOfProtocol(entries, entry.Protocol), ShouldBeLessThan, index)
			}
		}
	})
}

// TestRegisterAppProtocolDetectorRejectsDuplicate 守卫注册表的唯一性约束：
//
//	detectors 是运行期固定装配的全局表，同一协议重复注册属于装配错误，
//
// 必须直接 panic，而不是静默覆盖已有实例。
func TestRegisterAppProtocolDetectorRejectsDuplicate(t *testing.T) {
	Convey("同一协议重复注册会 panic，且查找只能命中已注册实例", t, func() {
		key := AppProtocol("test-duplicate")
		first := &stubDetector{}
		RegisterAppProtocolDetector(key, first)
		defer UnregisterAppProtocolDetector(key)

		detector, ok := LookupAppProtocolDetector(key)
		So(ok, ShouldBeTrue)
		So(detector, ShouldEqual, first)

		So(func() {
			RegisterAppProtocolDetector(key, &stubDetector{})
		}, ShouldPanicWith, `detectors: duplicate protocol "test-duplicate"`)

		UnregisterAppProtocolDetector(key)
		_, ok = LookupAppProtocolDetector(key)
		So(ok, ShouldBeFalse)
	})
}
