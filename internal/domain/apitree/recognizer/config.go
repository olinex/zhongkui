// 本文件定义 API 识别运行时的配置项。配置项由 Viper 以 "apitree" 前缀加载，
// 通过 provider 注入 Recognizer / Learner / SnapshotRefresher；
// 默认值与说明由 default / comment 标签统一推导，供 `zki describe config`
// 与默认配置生成复用。

package recognizer

import (
	"time"

	"github.com/creasty/defaults"
	"github.com/go-playground/validator/v10"
	"github.com/spf13/viper"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/pkg/config"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// Prefix 是 API 识别运行时配置在配置文件中的前缀。
const Prefix = "apitree"

// Config API 识别运行时配置，覆盖相似度判定、树学习与多实例快照同步。
type Config struct {
	// ConfidenceThreshold 相似度置信度阈值，相似度大于等于该值才判定为同一 API。
	ConfidenceThreshold float64 `mapstructure:"confidenceThreshold" default:"0.8" binding:"gte=0,lte=1" comment:"API 相似度置信度阈值，相似度大于等于该值才判定为同一 API"`
	// PopularityWeight 子节点热度在相似度计算中的权重。
	PopularityWeight float64 `mapstructure:"popularityWeight" default:"0.3" binding:"gte=0,lte=1" comment:"API 相似度计算中子节点热度的权重"`
	// DispersionWeight 子节点值离散度在相似度计算中的权重。
	DispersionWeight float64 `mapstructure:"dispersionWeight" default:"0.3" binding:"gte=0,lte=1" comment:"API 相似度计算中子节点值离散度的权重"`
	// ConcentrationWeight 子节点值集中度在相似度计算中的权重。
	ConcentrationWeight float64 `mapstructure:"concentrationWeight" default:"0.4" binding:"gte=0,lte=1" comment:"API 相似度计算中子节点值集中度的权重"`
	// AppendMergeInterval 每追加多少条流量触发一次相似节点合并。
	AppendMergeInterval uint64 `mapstructure:"appendMergeInterval" default:"100" binding:"gt=0" comment:"API 树学习时每追加多少条流量触发一次相似节点合并"`
	// HitsThreshold 参与两两相似度比较的段节点命中次数下限。
	HitsThreshold uint64 `mapstructure:"hitsThreshold" default:"2" comment:"API 树合并阶段参与两两相似度比较的段节点命中次数下限"`
	// ChildsThreshold 触发类型识别与分组升格的子节点数量阈值。
	ChildsThreshold uint64 `mapstructure:"childsThreshold" default:"5" binding:"gt=0" comment:"API 树中子节点数量达到该值才触发类型识别与分组升格"`
	// ClearHitsThreshold 过期清理的命中次数下限。
	ClearHitsThreshold uint64 `mapstructure:"clearHitsThreshold" default:"1" comment:"API 树过期清理时保留节点的命中次数下限"`
	// ClearTimeout 过期清理的超时时间，超过该时间未命中的低频节点会被清理。
	ClearTimeout time.Duration `mapstructure:"clearTimeout" default:"24h" binding:"gt=0" comment:"API 树过期清理的超时时间，超过该时间未命中的低频节点会被清理"`
	// BatchSize 数据库批量读写条数。
	BatchSize int `mapstructure:"batchSize" default:"10000" binding:"gte=100" comment:"API 识别学习与快照加载时的数据库批量读写条数"`
	// RefreshInterval 快照兜底轮询间隔，用于事件丢失时对齐最新批次。
	RefreshInterval time.Duration `mapstructure:"refreshInterval" default:"5m" binding:"gt=0" comment:"快照兜底轮询间隔，事件丢失时按该间隔对齐最新批次"`
	// LockTTL 快照刷新锁的租约时长。
	LockTTL time.Duration `mapstructure:"lockTtl" default:"30s" binding:"gt=0" comment:"快照刷新分布式锁的租约时长，持锁节点崩溃后锁自动失效"`
	// BarrierTimeout 等待其他节点完成同一批次刷新的超时时间。
	BarrierTimeout time.Duration `mapstructure:"barrierTimeout" default:"1m" binding:"gt=0" comment:"等待其他节点完成同一批次快照刷新的超时时间"`
	// LockJitter 抢锁前的随机抖动上限，避免所有节点同时竞争同一把锁。
	LockJitter time.Duration `mapstructure:"lockJitter" default:"2s" binding:"gte=0" comment:"抢快照刷新锁前的随机抖动上限，避免所有节点同时竞争同一把锁"`
}

// Similarity 按配置构建 API 树的相似度比较配置。
func (c *Config) Similarity() *apithttp.CompareSimilarityConfig {
	cfg := apithttp.NewCompareSimilarityConfig(
		c.ConfidenceThreshold,
		c.PopularityWeight,
		c.DispersionWeight,
		c.ConcentrationWeight,
	)
	cfg.AppendMergeInterval = c.AppendMergeInterval
	cfg.HitsThreshold = c.HitsThreshold
	cfg.ChildsThreshold = c.ChildsThreshold
	cfg.ClearHitsThreshold = c.ClearHitsThreshold
	cfg.ClearTimeout = c.ClearTimeout
	return cfg
}

// ExtractConfig 从 Viper 配置管理器中提取 API 识别运行时配置。
// 未声明 [apitree] 配置段的旧配置（升级场景）直接使用结构体默认值，
// 避免新增配置段导致既有部署启动失败。
func ExtractConfig(viper *viper.Viper, validate *validator.Validate) (*Config, error) {
	if viper.Sub(Prefix) == nil {
		var cfg Config
		if err := defaults.Set(&cfg); err != nil {
			return nil, errors.WithStack(err)
		}
		if err := validate.Struct(&cfg); err != nil {
			return nil, errors.WithStack(err)
		}
		return &cfg, nil
	}
	return config.ExtractConfig[Config](viper, validate, Prefix)
}

// DescribeConfig 返回 API 识别运行时配置的结构化描述信息。
func DescribeConfig() config.ConfigDescriptions {
	return config.DescribeConfig[Config](Prefix)
}
