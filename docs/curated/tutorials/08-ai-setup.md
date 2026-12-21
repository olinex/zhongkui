# 第 8 章：如何接入 AI

> 状态：已校对
> 责任人：@olinex
> 依据：`internal/domain/ai/llmaccess/store.go`、`internal/domain/ai/config/params.go`、`internal/domain/ai/llmaccess/probe.go`、`internal/pkg/llm/client.go`、`web/src/pages/[language]/admin/llm-config.vue`

本章完成 AI 能力的最小可用配置：一个对话模型、一个向量化模型，并绑定必需档位。完成后顶栏「AI 助手」可用。

## 你将完成什么

- 在「系统管理 → LLM 配置」中登记对话模型与向量化模型。
- 绑定 `standard` 与 `embedding` 档位，使 AI 能力变为可用。
- 打开 AI 助手并收到一次流式回答。

## 前置条件

- 拥有「系统管理 → LLM 配置」的访问权限（通常为管理员）。
- 一个兼容 OpenAI 接口的模型服务地址与 API Key。
- 一个向量化模型及其向量维度；数据库已启用 pgvector 并完成 AI 相关迁移。
- 平台网络能访问模型服务地址。

> **接入地址填到哪里为止**：填 OpenAI 兼容接口的**版本前缀**（如 `https://api.openai.com/v1`、`https://dashscope.aliyuncs.com/compatible-mode/v1`、`https://ark.cn-beijing.volces.com/api/v3`），平台会自行追加 `/chat/completions`、`/embeddings`、`/models`。不要填完整接口地址（含 `/chat/completions`、`/embeddings`、`/embeddings/multimodal`）或厂商的原生管理地址（如阿里云的 `/api/v1`），否则连通性测试会得到 404（响应体可能为空）或厂商侧 500。

## 步骤

### 1. 打开 LLM 配置

进入「系统管理 → LLM 配置」。页面有五个分栏：

- 模型：登记可用的对话与向量化模型。
- 档位绑定：把模型绑定到固定槽位。
- Agent 参数：调整工具轮次、检索、会话上下文等行为。
- MCP 服务器：接入外部 MCP 工具。
- 工具：查看与管理 Agent 可用工具。

验证：五个分栏均可切换，模型列表为空时给出空状态。

### 2. 登记对话模型

在「模型」分栏点击新建：

| 字段 | 说明 |
| --- | --- |
| 名称 | 本地展示名，例如 `chat-standard` |
| 模型类型 | 选择对话（chat） |
| API 模式 | `chat`（Chat Completions，默认）或 `responses` |
| 接入地址 | 模型服务 Base URL |
| 凭据 | API Key，加密存储 |
| 模型名 | 供应商侧的模型标识 |
| 超时（秒） | 单次请求超时 |
| 温度 | 0–2 |
| 最大输出 Token | 单次回答上限 |
| 上下文容量 Token | 对话模型必填，Agent 据此计算上下文占用 |
| 启用 | 开启 |
| 描述 | 可选 |

验证：保存后列表显示模型类型为对话、启用状态为开启；凭据列显示为加密值。列表行的操作菜单可点「连通性测试」：对话模型以 `GET {接入地址}/models` 探活，任何 HTTP 响应都视为端点可达。

### 3. 登记向量化模型

再次新建，模型类型选择向量化（embedding）：

- 填写接入地址、凭据、模型名与超时。
- 「向量维度」可留 0：表示请求不传 `dimensions`，取模型默认维度；显式填写时必须与数据库向量列维度一致。
- 对话相关字段（温度、上下文容量等）不适用于向量化模型。
- 该模型必须支持 OpenAI 兼容的 `POST {接入地址}/embeddings` 契约（文本数组 → 多条向量）。只支持厂商私有协议（如火山方舟的多模态向量 `/embeddings/multimodal`）的模型不能直接登记。

验证：保存后类型为向量化，维度列显示你填写的值（留 0 显示为空）；点「连通性测试」会执行一次最小向量化请求，返回非空向量才算通过。

### 4. 绑定档位

切到「档位绑定」分栏，把模型绑定到槽位：

| 档位 | 是否必需 | 用途 |
| --- | --- | --- |
| `standard` | 必需 | 日常问答的默认对话模型 |
| `embedding` | 必需 | 知识库索引与向量检索 |
| `flash` | 可选 | 低时延、低成本对话 |
| `advanced` | 可选 | 复杂推理与长输出 |

只有 `standard` 与 `embedding` 都可用时，AI 能力才算启用。

验证：绑定后列表显示「已绑定」「可用」；缺少任一必需档位时，AI 助手会提示功能未开通并引导到本页。

### 5. 按需调整 Agent 参数、MCP 与工具

- Agent 参数：控制工具调用轮次、检索融合、rerank、会话上下文等；不确定时保持默认。
- MCP 服务器：需要外部工具时按传输方式、地址、请求头与超时接入。
- 工具：查看当前可用工具，确认工具名与描述符合预期。

验证：修改参数后保存成功；MCP 服务器列表显示启用状态；工具列表可见。

### 6. 验证 AI 助手可用

回到任意页面，点击顶栏「AI 助手」：

- 选择租户。
- 新建会话。
- 发送一句简单问题，例如「用一句话介绍当前平台」。

验证：回答以流式方式返回；不再出现「功能未开通」提示。

## 成功标志

`standard` 与 `embedding` 档位均绑定且可用，AI 助手能正常发起会话并收到流式回答。

## 下一步

- 继续[第 9 章：用 AI 助手分析数据](09-ai-analyze-data.md)。
- 架构与事件协议见[AI Agent 功能架构详解](../explanation/agent-architecture.md)与[AI 助手自定义 SSE 事件协议](../explanation/ai-assistant-sse-schema.md)。

## 常见问题

- **AI 助手仍提示未开通**：检查 `standard` 与 `embedding` 是否都绑定、绑定模型是否启用、模型服务是否可达。
- **连通性测试失败怎么定位**：先看厂商返回的状态码与错误码，再对照下表：

  | 现象 | 常见原因 |
  | --- | --- |
  | `404` 且响应体为空 / `unexpected end of JSON input` | 接入地址填成了完整接口或厂商原生地址，平台再拼 `/embeddings` 后路径不存在 |
  | `404` + `InvalidEndpointOrModel.NotFound` / `ModelNotOpen` | 模型未在厂商侧开通，或该 API Key 所属账号 / 项目 / 地域没有该模型；模型被标记为下线（`Retiring`）时同样按不可用处理 |
  | `400` + `does not support this api` | 模型不支持 OpenAI 兼容接口（例如只提供多模态向量接口），需换文本向量模型或接入点 |
  | `500` + 厂商内部错误 | 路径或参数不被厂商接受，优先核对接入地址是否到版本前缀、模型名是否与厂商控制台一致 |

- **向量维度不一致**：更换向量化模型导致维度变化时，先在「档位绑定」解绑 `embedding` 档位，执行 `zki sync embedding-dimensions --dimensions <新维度>` 重建向量列，再执行 `zki sync embeddings --tenant <租户>` 重嵌入知识库，最后重新绑定 `embedding`。未解绑时该命令会拒绝执行。
- **调用报鉴权错误**：确认 API Key 未过期，更新模型时留空凭据表示沿用原值。
- **回答很慢或超时**：检查接入地址网络、超时设置与模型服务负载。
