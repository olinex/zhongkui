package api

// 本文件集中声明模型对应的数据库表名，供 GORM 与文档生成统一读取。
// 各模型的 TableName() 必须直接返回字面量，因为文档生成器以 AST 字面量识别表名；
// 需要表名做 DDL 拼接的调用方直接调用对应模型的 TableName()，不另外声明常量。

// TableName 返回 HttpApiMeta 对应的数据库表名。
func (m *HttpApiMeta) TableName() string {
	return "http_api_meta"
}

// TableName 返回 HttpApiNode 对应的数据库表名。
func (m *HttpApiNode) TableName() string {
	return "http_api_nodes"
}

// TableName 返回 HttpApiMetaHead 对应的数据库表名（PostgreSQL head 快照）。
func (m *HttpApiMetaHead) TableName() string {
	return "http_api_meta_head"
}

// TableName 返回 HttpApiNodeHead 对应的数据库表名（PostgreSQL head 快照）。
func (m *HttpApiNodeHead) TableName() string {
	return "http_api_nodes_head"
}

// TableName 返回 HttpApiMetaHeadStaging 对应的数据库表名（head 写入缓冲区）。
func (m *HttpApiMetaHeadStaging) TableName() string {
	return "http_api_meta_head_staging"
}

// TableName 返回 HttpApiNodeHeadStaging 对应的数据库表名（head 写入缓冲区）。
func (m *HttpApiNodeHeadStaging) TableName() string {
	return "http_api_nodes_head_staging"
}
