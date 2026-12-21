// Package ragbench 提供 RAG 基准测试的数据集获取与三档裁剪能力，并调度两条评测链路：
// 离线确定性评测（清洗 → 切片 → BM25，复用 ragquality）与在线端到端评测（导入知识库后走
// 真实 embedding + 混合检索）。本包属于工具层，只用于开发与运维基准：离线链路不联网、不依赖
// 数据库；在线链路的依赖由调用方（CLI）从 AI 运行时与 core 库注入。
package ragbench
