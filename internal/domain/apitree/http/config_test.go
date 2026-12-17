package http

import (
	"math/big"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/models"
)

// TestNewCompareSimilarityConfig 测试 NewCompareSimilarityConfig 构造函数
func TestNewCompareSimilarityConfig(t *testing.T) {
	Convey("测试 NewCompareSimilarityConfig 构造函数", t, func() {

		Convey("使用合法参数应成功创建配置", func() {
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)

			So(cfg, ShouldNotBeNil)
			So(cfg.ConfidenceThreshold, ShouldNotBeNil)
			So(cfg.PopularityWeight, ShouldNotBeNil)
			So(cfg.DispersionWeight, ShouldNotBeNil)
			So(cfg.ConcentrationWeight, ShouldNotBeNil)

			So(cfg.ConfidenceThreshold.Cmp(big.NewFloat(0.8)), ShouldEqual, 0)
			So(cfg.PopularityWeight.Cmp(big.NewFloat(0.33)), ShouldEqual, 0)
			So(cfg.DispersionWeight.Cmp(big.NewFloat(0.33)), ShouldEqual, 0)
			So(cfg.ConcentrationWeight.Cmp(big.NewFloat(0.34)), ShouldEqual, 0)
		})

		Convey("未手动设置的字段应为零值", func() {
			cfg := NewCompareSimilarityConfig(0.5, 0.4, 0.3, 0.3)

			So(cfg.AppendMergeInterval, ShouldEqual, 0)
			So(cfg.HitsThreshold, ShouldEqual, 0)
			So(cfg.ChildsThreshold, ShouldEqual, 0)
			So(cfg.ClearHitsThreshold, ShouldEqual, 0)
			So(cfg.ClearTimeout, ShouldEqual, time.Duration(0))
		})

		Convey("创建后手动设置非核心字段应生效", func() {
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.HitsThreshold = 5
			cfg.ChildsThreshold = 3
			cfg.ClearHitsThreshold = 2
			cfg.ClearTimeout = time.Hour

			So(cfg.AppendMergeInterval, ShouldEqual, 100)
			So(cfg.HitsThreshold, ShouldEqual, 5)
			So(cfg.ChildsThreshold, ShouldEqual, 3)
			So(cfg.ClearHitsThreshold, ShouldEqual, 2)
			So(cfg.ClearTimeout, ShouldEqual, time.Hour)
		})

		Convey("边界值：所有参数为 0 应成功", func() {
			cfg := NewCompareSimilarityConfig(0, 0, 0, 1)
			So(cfg, ShouldNotBeNil)
			So(cfg.ConfidenceThreshold.Cmp(big.NewFloat(0)), ShouldEqual, 0)
		})

		Convey("边界值：所有参数为 1 应成功", func() {
			cfg := NewCompareSimilarityConfig(1, 1, 0, 0)
			So(cfg, ShouldNotBeNil)
			So(cfg.ConfidenceThreshold.Cmp(big.NewFloat(1)), ShouldEqual, 0)
		})

		Convey("权重均匀分配应成功", func() {
			cfg := NewCompareSimilarityConfig(0.5, 1.0/3, 1.0/3, 1.0/3)
			So(cfg, ShouldNotBeNil)
		})
	})
}

// TestNewCompareSimilarityConfigConfidenceThresholdValidation 测试置信度阈值校验
func TestNewCompareSimilarityConfigConfidenceThresholdValidation(t *testing.T) {
	Convey("测试 ConfidenceThreshold 参数校验", t, func() {

		Convey("ConfidenceThreshold 小于 0 应触发 panic", func() {
			So(func() {
				NewCompareSimilarityConfig(-0.1, 0.33, 0.33, 0.34)
			}, ShouldPanicWith, "confidenceThreshold -0.100000 must be in [0, 1]")
		})

		Convey("ConfidenceThreshold 大于 1 应触发 panic", func() {
			So(func() {
				NewCompareSimilarityConfig(1.5, 0.33, 0.33, 0.34)
			}, ShouldPanicWith, "confidenceThreshold 1.500000 must be in [0, 1]")
		})
	})
}

// TestNewCompareSimilarityConfigPopularityWeightValidation 测试热度权重校验
func TestNewCompareSimilarityConfigPopularityWeightValidation(t *testing.T) {
	Convey("测试 PopularityWeight 参数校验", t, func() {

		Convey("PopularityWeight 小于 0 应触发 panic", func() {
			So(func() {
				NewCompareSimilarityConfig(0.5, -0.1, 0.55, 0.55)
			}, ShouldPanicWith, "popularityWeight -0.100000 must be in [0, 1]")
		})

		Convey("PopularityWeight 大于 1 应触发 panic", func() {
			So(func() {
				NewCompareSimilarityConfig(0.5, 1.5, -0.25, -0.25)
			}, ShouldPanicWith, "popularityWeight 1.500000 must be in [0, 1]")
		})
	})
}

// TestNewCompareSimilarityConfigDispersionWeightValidation 测试离散度权重校验
func TestNewCompareSimilarityConfigDispersionWeightValidation(t *testing.T) {
	Convey("测试 DispersionWeight 参数校验", t, func() {

		Convey("DispersionWeight 小于 0 应触发 panic", func() {
			So(func() {
				NewCompareSimilarityConfig(0.5, 0.55, -0.1, 0.55)
			}, ShouldPanicWith, "dispersionWeight -0.100000 must be in [0, 1]")
		})

		Convey("DispersionWeight 大于 1 应触发 panic", func() {
			So(func() {
				NewCompareSimilarityConfig(0.5, 0, 1.5, 0)
			}, ShouldPanicWith, "dispersionWeight 1.500000 must be in [0, 1]")
		})
	})
}

// TestNewCompareSimilarityConfigConcentrationWeightValidation 测试集中度权重校验
func TestNewCompareSimilarityConfigConcentrationWeightValidation(t *testing.T) {
	Convey("测试 ConcentrationWeight 参数校验", t, func() {

		Convey("ConcentrationWeight 小于 0 应触发 panic", func() {
			So(func() {
				NewCompareSimilarityConfig(0.5, 0.55, 0.55, -0.1)
			}, ShouldPanicWith, "concentrationWeight -0.100000 must be in [0, 1]")
		})

		Convey("ConcentrationWeight 大于 1 应触发 panic", func() {
			So(func() {
				NewCompareSimilarityConfig(0.5, 0, 0, 1.5)
			}, ShouldPanicWith, "concentrationWeight 1.500000 must be in [0, 1]")
		})
	})
}

// TestNewCompareSimilarityConfigTotalWeightValidation 测试权重总和校验
func TestNewCompareSimilarityConfigTotalWeightValidation(t *testing.T) {
	Convey("测试三个权重之和的校验", t, func() {

		Convey("权重之和小于 0.99 应触发 panic", func() {
			So(func() {
				NewCompareSimilarityConfig(0.5, 0.3, 0.3, 0.3)
			}, ShouldPanic)
		})

		Convey("权重之和大于 1.01 应触发 panic", func() {
			So(func() {
				NewCompareSimilarityConfig(0.5, 0.4, 0.4, 0.4)
			}, ShouldPanic)
		})

		Convey("权重之和恰好为 1 应成功", func() {
			cfg := NewCompareSimilarityConfig(0.8, 0.5, 0.3, 0.2)
			So(cfg, ShouldNotBeNil)
		})

		Convey("权重之和在 0.99~1.01 范围内应成功", func() {
			cfg := NewCompareSimilarityConfig(0.8, 0.34, 0.33, 0.33)
			So(cfg, ShouldNotBeNil)
		})
	})
}

// TestCompareSimilarityConfigFieldTypes 测试配置字段类型和精度
func TestCompareSimilarityConfigFieldTypes(t *testing.T) {
	Convey("测试配置字段类型和 big.Float 精度", t, func() {

		Convey("ConfidenceThreshold 应为 *big.Float 类型", func() {
			cfg := NewCompareSimilarityConfig(0.75, 0.4, 0.3, 0.3)
			So(cfg.ConfidenceThreshold, ShouldHaveSameTypeAs, &big.Float{})
		})

		Convey("权重字段应为 *big.Float 类型", func() {
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			So(cfg.PopularityWeight, ShouldHaveSameTypeAs, &big.Float{})
			So(cfg.DispersionWeight, ShouldHaveSameTypeAs, &big.Float{})
			So(cfg.ConcentrationWeight, ShouldHaveSameTypeAs, &big.Float{})
		})

		Convey("big.Float 精度应足够表示小数权重", func() {
			cfg := NewCompareSimilarityConfig(0.123456789, 0.333333333, 0.333333333, 0.333333334)
			So(cfg.ConfidenceThreshold.String(), ShouldNotBeEmpty)
			So(cfg.PopularityWeight.String(), ShouldNotBeEmpty)
		})

		Convey("ClearTimeout 应为 time.Duration 类型", func() {
			cfg := NewCompareSimilarityConfig(0.5, 0.4, 0.3, 0.3)
			cfg.ClearTimeout = 30 * time.Minute
			So(cfg.ClearTimeout, ShouldEqual, 30*time.Minute)
			So(cfg.ClearTimeout.Seconds(), ShouldEqual, 1800)
		})
	})
}

// TestCompareSimilarityConfigUsedInCompare 测试配置在节点比较中的实际应用
func TestCompareSimilarityConfigUsedInCompare(t *testing.T) {
	Convey("测试配置在节点比较中的实际应用", t, func() {

		Convey("配置应能正常传递给 compare 方法", func() {
			now := time.Now()
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.HitsThreshold = 2
			cfg.ChildsThreshold = 2

			root := newRootNode(now)
			child1 := newEndpointNode(root, "https://api.example.com:443", now)
			child2 := newEndpointNode(root, "https://api.example.com:443", now)
			child2.Parent = root

			similarity, same := child1.compare(child2, cfg)
			So(similarity, ShouldNotBeNil)
			So(same, ShouldBeTrue)
		})

		Convey("高置信度阈值应使差异节点判定为不相似", func() {
			now := time.Now()
			cfg := NewCompareSimilarityConfig(0.999, 0.33, 0.33, 0.34)

			root := newRootNode(now)
			child1 := newEndpointNode(root, "https://api1.com:443", now)
			child2 := newEndpointNode(root, "https://api2.com:443", now)
			child2.Parent = root

			child1.calChildsClusterFeature()
			child2.calChildsClusterFeature()

			child1.ChildsPopularity.AddInt64(100)
			child2.ChildsPopularity.AddInt64(1)

			_, same := child1.compare(child2, cfg)
			So(same, ShouldBeFalse)
		})

		Convey("低置信度阈值应使节点更容易判定为相似", func() {
			now := time.Now()
			cfg := NewCompareSimilarityConfig(0.0, 0.33, 0.33, 0.34)

			root := newRootNode(now)
			child1 := newEndpointNode(root, "https://api.example.com:443", now)
			child2 := newEndpointNode(root, "https://api.example.com:443", now)
			child2.Parent = root

			_, same := child1.compare(child2, cfg)
			So(same, ShouldBeTrue)
		})
	})
}

// TestCompareSimilarityConfigUsedInClearChildTimeout 测试配置在清除过期节点中的实际应用
func TestCompareSimilarityConfigUsedInClearChildTimeout(t *testing.T) {
	Convey("测试配置在清除过期节点中的实际应用", t, func() {

		Convey("ClearHitsThreshold 和 ClearTimeout 应能正确清除过期节点", func() {
			now := time.Now()
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.ClearHitsThreshold = 5
			cfg.ClearTimeout = time.Hour

			root := newRootNode(now)
			child := newEndpointNode(root, "https://api.example.com:443", now)
			root.setChild(child)

			child.Hits = 1
			child.LastHitTime = now.Add(-2 * time.Hour)

			err := root.clearChildTimeout(cfg)
			So(err, ShouldBeNil)
			So(len(root.Childs), ShouldEqual, 0)
		})

		Convey("高 Hits 的节点不应被清除", func() {
			now := time.Now()
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.ClearHitsThreshold = 5
			cfg.ClearTimeout = time.Hour

			root := newRootNode(now)
			child := newEndpointNode(root, "https://api.example.com:443", now)
			root.setChild(child)

			child.Hits = 10
			child.LastHitTime = now.Add(-2 * time.Hour)

			err := root.clearChildTimeout(cfg)
			So(err, ShouldBeNil)
			So(len(root.Childs), ShouldEqual, 1)
		})

		Convey("最近命中的节点不应被清除", func() {
			now := time.Now()
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.ClearHitsThreshold = 5
			cfg.ClearTimeout = time.Hour

			root := newRootNode(now)
			child := newEndpointNode(root, "https://api.example.com:443", now)
			root.setChild(child)

			child.Hits = 1
			child.LastHitTime = now

			err := root.clearChildTimeout(cfg)
			So(err, ShouldBeNil)
			So(len(root.Childs), ShouldEqual, 1)
		})
	})
}

// TestCompareSimilarityConfigUsedInMerge 测试配置在节点合并中的实际应用
func TestCompareSimilarityConfigUsedInMerge(t *testing.T) {
	Convey("测试配置在节点合并中的实际应用", t, func() {

		Convey("ChildsThreshold 应控制 STAGE1 升格的触发", func() {
			now := time.Now()
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.ChildsThreshold = 3

			root := newRootNode(now)
			a := newSegmentNode(root, models.ValueTypeFix, "1", now, 1)
			b := newSegmentNode(root, models.ValueTypeFix, "2", now, 1)
			c := newSegmentNode(root, models.ValueTypeFix, "3", now, 1)

			root.Childs = map[string]*Node{
				a.MapKey(): a,
				b.MapKey(): b,
				c.MapKey(): c,
			}

			err := root.merge(cfg)
			So(err, ShouldBeNil)

			found := false
			for _, child := range root.Childs {
				if child.NType == models.NodeTypeSegment && child.VType == models.ValueTypeInt {
					found = true
				}
			}
			So(found, ShouldBeTrue)
		})

		Convey("HitsThreshold 应控制 STAGE2 混合升格的参与条件", func() {
			now := time.Now()
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.HitsThreshold = 2

			root := newRootNode(now)
			x := newSegmentNode(root, models.ValueTypeFix, "1", now, 2)
			y := newSegmentNode(root, models.ValueTypeFix, "1.2", now, 2)

			root.Childs = map[string]*Node{
				x.MapKey(): x,
				y.MapKey(): y,
			}

			err := root.merge(cfg)
			So(err, ShouldBeNil)

			So(root.getChild(getMapKey(models.NodeTypeSegment, models.ValueTypeFix, "1")), ShouldBeNil)
			So(root.getChild(getMapKey(models.NodeTypeSegment, models.ValueTypeFix, "1.2")), ShouldBeNil)

			found := false
			for _, child := range root.Childs {
				if child.NType == models.NodeTypeSegment && child.VType == models.ValueTypeFloat {
					found = true
				}
			}
			So(found, ShouldBeTrue)
		})
	})
}
