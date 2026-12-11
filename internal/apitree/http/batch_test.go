package http

import (
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
)

// TestConvertBatch 测试小时批次号与时间之间的换算。
func TestConvertBatch(t *testing.T) {
	Convey("测试 convertBatch 与 convertBatchToTime", t, func() {
		now := time.Date(2026, 12, 4, 13, 27, 45, 123, time.UTC)

		Convey("批次号应取 Unix 小时数", func() {
			So(convertBatch(now), ShouldEqual, uint32(now.Unix()/3600))
		})

		Convey("批次号还原后应为整点且不晚于原时间", func() {
			batch := convertBatch(now)
			restored := convertBatchToTime(batch)
			So(restored, ShouldEqual, time.Date(2026, 12, 4, 13, 0, 0, 0, time.UTC))
			So(restored.After(now), ShouldBeFalse)
		})

		Convey("批次号换算应可逆", func() {
			batch := convertBatch(now)
			So(convertBatch(convertBatchToTime(batch)), ShouldEqual, batch)
		})
	})
}

// TestTreeBatch 测试树的批次读取。
func TestTreeBatch(t *testing.T) {
	Convey("测试 Tree.Batch", t, func() {
		Convey("批次号应与创建时间一致", func() {
			now := time.Now()
			tree := NewTree(now)
			So(tree.Batch(), ShouldEqual, convertBatch(now))
		})

		Convey("SetBatch 后批次号应与指定时间一致", func() {
			now := time.Now()
			tree := NewTree(now.Add(-3 * time.Hour))
			tree.SetBatch(now)
			So(tree.Batch(), ShouldEqual, convertBatch(now))
		})
	})
}
