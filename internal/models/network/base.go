package network

import (
	"database/sql/driver"
	"encoding/json"
	"time"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"gorm.io/datatypes"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

var (
	_ driver.Valuer = (*LayerStack)(nil)
)

// LayerInfo 表示网络层的详细信息
// 包含协议层级、协议类型和对应的头部信息
type LayerInfo struct {
	Level   models.LayerLevel  `json:"level"`   // 协议层级（如链路层、网络层等）
	Proto   gopacket.LayerType `json:"proto"`   // 协议类型（如Ethernet、IPv4、TCP等）
	Headers any                `json:"headers"` // 协议头部信息，具体类型由Proto决定
}

// LayerStack 表示网络层的堆栈结构
// 按照从底层到高层的顺序存储网络协议层信息
type LayerStack []*LayerInfo

// Value 实现数据库序列化接口
// 将LayerStack序列化为JSON字符串存储到数据库
func (l LayerStack) Value() (driver.Value, error) {
	if l == nil {
		return "[]", nil
	}
	if bytes, err := json.Marshal(l); err != nil {
		panic(err)
		// return nil, errors.Cause(err)
	} else {
		return string(bytes), nil
	}
}

// Scan 实现数据库反序列化接口
// 从数据库读取JSON字符串并反序列化为LayerStack
func (l *LayerStack) Scan(value any) error {
	if value == nil {
		*l = nil
		return nil
	}
	var bytes []byte
	switch raw := value.(type) {
	case []byte:
		if len(raw) == 0 {
			*l = nil
			return nil
		}
		bytes = raw
	case string:
		if raw == "" {
			*l = nil
			return nil
		}
		bytes = []byte(raw)
	default:
		return errors.Newf("Layer_stack scan failed, except []byte, got %T", value)
	}
	return json.Unmarshal(bytes, l)
}

// FrameInfo 表示数据包的帧信息
// 包含时间戳和对应的网络层堆栈信息
type FrameInfo struct {
	Timestamp  time.Time  `json:"timestamp"`  // 数据包捕获时间戳
	LayerStack LayerStack `json:"layerStack"` // 网络层堆栈信息
}

// BaseMeta 表示基础元数据信息
// 所有网络数据模型的基础字段，用于数据分区和查询优化
type BaseMeta struct {
	// WARN：gorm 的 clickhouse driver 有着严重的 bug
	// 在进行FindInBatches时， 若返回的数据数量超过 batchSize，会根据主键排序
	// 若此时表没有主键， 会导致报错 primary key required，因此 clickhouse 表必须设置一个伪主键，且不能是联合主键
	Tenant    string             `gorm:"type:LowCardinality(String) CODEC(ZSTD(3));primaryKey" json:"tenant"` // 租户名称
	Capture   string             `gorm:"type:LowCardinality(String) CODEC(ZSTD(3))" json:"capture"`           // 抓包实例标识
	Version   string             `gorm:"type:LowCardinality(String) CODEC(ZSTD(3))" json:"version"`           // 数据版本
	SessionID serializer.HexUUID `gorm:"type:UUID CODEC(ZSTD(3))" json:"sessionID"`                           // 会话唯一标识
}

// RowMeta 行唯一标识元数据
// 为流量数据行提供全局唯一 ID，供行详情接口按 tenant + id 定位单行
type RowMeta struct {
	ID serializer.HexUUID `gorm:"type:UUID CODEC(ZSTD(3))" json:"id"` // 全局唯一 ID
}

// TimestampMeta 表示时间元数据
// 包含采集时间与入库时间，使用高精度时间格式存储
type TimestampMeta struct {
	Timestamp time.Time `gorm:"type:DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(3))" json:"timestamp"` // 采集时间：数据包被捕获的时刻
	CreatedAt time.Time `gorm:"type:DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(3))" json:"createdAt"` // 入库时间：数据写入数据库的时刻
}

// TraceMeta 表示链路追踪元数据，携带用于关联同一请求各环节的追踪 ID
type TraceMeta struct {
	// TraceID 链路追踪 ID，用于关联同一请求各环节的追踪记录
	TraceID serializer.HexUUID `gorm:"type:UUID CODEC(ZSTD(3))" json:"traceID"`
}

// DirectionMeta 表示数据包方向元数据
// Cli2Srv 标记该数据包是否为客户端到服务端方向（true表示客户端到服务端，false表示服务端到客户端）
type DirectionMeta struct {
	Cli2Srv bool `gorm:"column:cli_2_srv;type:Bool" json:"cli2Srv"` // 是否为客户端到服务端方向
}

// CaptureMeta 表示捕获元数据
// 包含数据包捕获时的状态信息
type CaptureMeta struct {
	Truncated     bool   `gorm:"type:Bool" json:"truncated"`                      // 数据包是否被截断
	CaptureLength uint32 `gorm:"type:UInt32 CODEC(ZSTD(3))" json:"captureLength"` // 实际捕获长度（字节）
}

// PacketMeta 表示数据包元数据
// 包含原始数据包的网络层堆栈信息
type PacketMeta struct {
	LayerStack LayerStack `gorm:"type:String CODEC(ZSTD(3))" json:"layerStack"` // 网络层堆栈信息
}

// TagsMeta 表示风险标签元数据，存储去重排序后的标签数组与每个标签的规则归属
type TagsMeta struct {
	// Tags 风险标签组合，存储去重排序后的标签数组
	// ClickHouse 中使用 Array(String) 类型存储
	Tags []string `gorm:"type:Array(String)" json:"tags"`
	// TagRules 标签归属：标签 → 产生该标签的标签规则 ID 集合，以 JSON 文本存储
	// （ClickHouse 中使用 String 类型），供反馈入口与传输详情把标签回链到规则；
	// 历史数据为空串，表示该传输尚未记录归属
	TagRules datatypes.JSON `gorm:"column:tag_rules;type:String CODEC(ZSTD(3))" json:"tagRules"`
}

// MarshalTagRules 把「标签 → 规则 ID 集合」编码为存储用的 JSON 文本。
// 空集合返回 nil，避免在列里写入无意义的 "{}"；规则 ID 由调用方保证去重排序。
// 编码失败返回错误，由调用方决定中断写入还是按无归属降级。
func MarshalTagRules(rules map[string][]uint) (datatypes.JSON, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		return nil, errors.Wrapf(err, "network: marshal tag rules failed")
	}
	return datatypes.JSON(raw), nil
}

// UnmarshalTagRules 解析存储的标签归属 JSON 文本：空值返回空集合；
// 非法内容返回错误，由调用方决定中断请求还是按「无归属」降级展示。
func UnmarshalTagRules(raw datatypes.JSON) (map[string][]uint, error) {
	rules := make(map[string][]uint)
	if len(raw) == 0 {
		return rules, nil
	}
	if err := json.Unmarshal(raw, &rules); err != nil {
		return nil, errors.Wrapf(err, "network: unmarshal tag rules failed")
	}
	if rules == nil {
		rules = make(map[string][]uint)
	}
	return rules, nil
}

// LinkMeta 表示链路层元数据
// 记录数据包实际捕获链路的类型，供上层模型按链路类型解释通用槽位
type LinkMeta struct {
	// LinkType pcap 链路类型，如 Ethernet、Linux SLL、PPP、Raw IP 等
	LinkType layers.LinkType `gorm:"column:link_type;type:UInt16 CODEC(ZSTD(3))" json:"linkType"`
}

// AsPacket 表示数据包的结构
// 用于存储原始网络数据包，包含完整的元数据和载荷
type AsPacket struct {
	BaseMeta
	LinkMeta
	TimestampMeta
	CaptureMeta
	PacketMeta
}

// PacketLink 表示链路无关的数据包基座
// 组合数据包元数据与行唯一标识，供各类链路模型与上层模型嵌入
type PacketLink struct {
	AsPacket
	RowMeta
}
