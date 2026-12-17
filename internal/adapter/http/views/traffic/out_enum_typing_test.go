package traffic

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
)

// 编译期守卫：网络层级别与 API 树节点类型 / 值类型字段必须使用各自的枚举具名类型，
// 任一字段回退为基础类型（如 uint8 / int64）都会使本文件编译失败。
var (
	_ models.LayerLevel = LayerInfoOut{}.Level
	_ models.LayerLevel = NetworkStackListGetListItemOut{}.Level
	_ models.NodeType   = ApiTreeNodeOut{}.NType
	_ models.ValueType  = ApiTreeNodeOut{}.VType
)
