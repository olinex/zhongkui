package api

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
)

// 编译期守卫：API 树节点持久化模型的节点类型 / 值类型字段必须使用平台模型层的枚举具名类型
// （models.NodeType / models.ValueType，枚举类 apiNodeType / apiValueType），
// 字段回退为基础类型（如 int64）会使本文件编译失败。
var (
	_ models.NodeType  = HttpApiNodeHead{}.NType
	_ models.ValueType = HttpApiNodeHead{}.VType
	_ models.NodeType  = HttpApiNode{}.NType
	_ models.ValueType = HttpApiNode{}.VType
)
