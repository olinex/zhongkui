-- +goose Up

-- =====================================================================
-- 全局种子数据与权限点（fixtures）
-- 本文件合并迁移 002~008 的 fixtures 内容，无向后兼容负担：
-- 权限点模板已合并补齐全部需授权接口且移除仅认证接口（jwt/refresh、OPTIONS、user/self、admin/enum）；
-- 角色是一组权限模板的集合，只用于写入期生成用户组 p 行，不参与运行时鉴权；
-- 用户组 p 行由「用户组 → 角色 → 权限模板」物化生成；
-- 标签规则样例表 DDL 与种子数据随本文件一起迁移（无外键依赖）；
-- Agent 行为参数（含提示词）的出厂值在此种子化，作为参数类值的唯一来源。
-- =====================================================================

-- -------------------------------------------------------------
-- 1) 租户
-- -------------------------------------------------------------
-- 内置租户（值须与 base.SystemTenant / base.DefaultTenant 一致）：
--   system  承载由代码声明的公开共享数据（如原生接口目录 native_api 分区），检索时在租户
--           之外并入本作用域即可命中共享文档；对前端完全隐藏且禁止删除（见 admin_tenant.go），
--           其 webhook 占位通知渠道由本文件第 7 段「为每个已存在租户补齐占位渠道」自动覆盖。
--   default 请求未携带租户时的回落目标。
-- 两者 created_by 均写全零 UUID：由迁移自身种入、没有开通账号，用零值表达「系统自身开通」，
-- 同时满足 created_by 的非空约束（与 serializer.HexUUID 的零值一致）。
INSERT INTO tenants (name, description, created_by) VALUES
    ('system', 'builtin system tenant for code-declared shared documents', '00000000-0000-0000-0000-000000000000'),
    ('default', 'default tenant', '00000000-0000-0000-0000-000000000000')
ON CONFLICT (name) DO NOTHING;

-- -------------------------------------------------------------
-- 2) RBAC 权限模板
-- -------------------------------------------------------------
-- 接口层模板：target = web:{FullPath} + action = HTTP 方法（POST）；
-- gRPC 接口层模板：target = grpc:{FullMethod} + action = INVOKE；
-- 明文查看权限点模板：target = plaintext:{crypto|s3}:{model}:{field} + action = READ
-- （格式规范见 internal/pkg/base/consts.go）。
-- scope=system 的平台接口权限点只能进入 system 角色；其余业务与租户级管理接口为 scope=tenant。
-- 每一行显式写出 target / action / scope，避免运行期按 target 前缀推断 scope。
-- OPTIONS、/api/v1/user/self/** 与 /api/v1/admin/enum/** 仅认证、不授权，故不注册模板。
INSERT INTO rbac_policy_templates (target, action, scope) VALUES
    -- 平台通配模板
    ('*', '*', 'system'),
    -- 管理接口：用户管理
    ('web:/api/v1/admin/user/list', 'POST', 'tenant'),
    ('web:/api/v1/admin/user/create', 'POST', 'tenant'),
    ('web:/api/v1/admin/user/:unionID/get', 'POST', 'tenant'),
    ('web:/api/v1/admin/user/:unionID/update', 'POST', 'tenant'),
    ('web:/api/v1/admin/user/:unionID/password/reset', 'POST', 'tenant'),
    ('web:/api/v1/admin/user/:unionID/frontend-config/reset', 'POST', 'tenant'),
    ('web:/api/v1/admin/user/activate', 'POST', 'tenant'),
    ('web:/api/v1/admin/user/deactivate', 'POST', 'tenant'),
    ('web:/api/v1/admin/user/:unionID/join-group', 'POST', 'tenant'),
    ('web:/api/v1/admin/user/:unionID/leave-group', 'POST', 'tenant'),
    -- 管理接口：用户组
    ('web:/api/v1/admin/group/list', 'POST', 'tenant'),
    ('web:/api/v1/admin/group/create', 'POST', 'tenant'),
    ('web:/api/v1/admin/group/:name/get', 'POST', 'tenant'),
    ('web:/api/v1/admin/group/:name/update', 'POST', 'tenant'),
    ('web:/api/v1/admin/group/delete', 'POST', 'tenant'),
    ('web:/api/v1/admin/group/:name/role/add', 'POST', 'tenant'),
    ('web:/api/v1/admin/group/:name/role/remove', 'POST', 'tenant'),
    -- 管理接口：租户邀请（把已有账号拉进本租户的用户组，属账号治理，只属于 tenant-admin）
    -- 兑换接口在 /user/self 下仅认证，不注册权限模板
    ('web:/api/v1/admin/invitation/list', 'POST', 'tenant'),
    ('web:/api/v1/admin/invitation/create', 'POST', 'tenant'),
    ('web:/api/v1/admin/invitation/:id/revoke', 'POST', 'tenant'),
    -- 管理接口：角色
    ('web:/api/v1/admin/role/list', 'POST', 'tenant'),
    ('web:/api/v1/admin/role/create', 'POST', 'tenant'),
    ('web:/api/v1/admin/role/:name/get', 'POST', 'tenant'),
    ('web:/api/v1/admin/role/:name/update', 'POST', 'tenant'),
    ('web:/api/v1/admin/role/delete', 'POST', 'tenant'),
    ('web:/api/v1/admin/role/:name/permission/add', 'POST', 'tenant'),
    ('web:/api/v1/admin/role/:name/permission/remove', 'POST', 'tenant'),
    -- 管理接口：RBAC 策略模板
    ('web:/api/v1/admin/rbac-policy-template/list', 'POST', 'tenant'),
    -- 管理接口：服务/依赖状态（枚举查询仅认证，不注册权限模板）
    ('web:/api/v1/admin/service/list', 'POST', 'system'),
    ('web:/api/v1/admin/deps/list', 'POST', 'system'),
    -- 管理接口：租户
    ('web:/api/v1/admin/tenant/list', 'POST', 'system'),
    ('web:/api/v1/admin/tenant/create', 'POST', 'system'),
    ('web:/api/v1/admin/tenant/:name/get', 'POST', 'system'),
    ('web:/api/v1/admin/tenant/:name/update', 'POST', 'system'),
    -- 生命周期状态（暂停 / 恢复）：平台级操作，只属于 system 角色
    ('web:/api/v1/admin/tenant/:name/status', 'POST', 'system'),
    ('web:/api/v1/admin/tenant/delete', 'POST', 'system'),
    -- 管理接口：抓包器
    ('web:/api/v1/admin/capturer/list', 'POST', 'system'),
    ('web:/api/v1/admin/capturer/create', 'POST', 'system'),
    ('web:/api/v1/admin/capturer/:id/get', 'POST', 'system'),
    ('web:/api/v1/admin/capturer/:id/update', 'POST', 'system'),
    ('web:/api/v1/admin/capturer/delete', 'POST', 'system'),
    -- 管理接口：采集器运行状态
    ('web:/api/v1/admin/capturer/status/list', 'POST', 'system'),
    -- 管理接口：配置同步面板（通道列表 / 审计事件 / 手动全量重同步，平台级只属于 system 角色）
    ('web:/api/v1/admin/configsync/channel/list', 'POST', 'system'),
    ('web:/api/v1/admin/configsync/event/list', 'POST', 'system'),
    ('web:/api/v1/admin/configsync/resync', 'POST', 'system'),
    -- gRPC 接口层：Reporter 服务（采集端上报），object = grpc:{FullMethod} + action = INVOKE
    ('grpc:/reporter.v1.ReporterService/Watch', 'INVOKE', 'tenant'),
    ('grpc:/reporter.v1.ReporterService/Feedback', 'INVOKE', 'tenant'),
    -- 标签事件接口：标签规则
    ('web:/api/v1/tag-event/tag-rule/list', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/create', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/:id/update', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/delete', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/enable', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/disable', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/validate', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/single/dry-run', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/group/dry-run', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/:id/version/list', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/:id/version/:version/rollback', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/model/metadata', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/model/samples', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/functions', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule/sqlite/meta', 'POST', 'tenant'),
    -- 标签事件接口：标签规则样例
    ('web:/api/v1/tag-event/tag-rule-sample/list', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule-sample/create', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule-sample/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule-sample/:id/update', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-rule-sample/delete', 'POST', 'tenant'),
    -- 标签事件接口：标签事件规则
    ('web:/api/v1/tag-event/tag-event-rule/list', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-event-rule/create', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-event-rule/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-event-rule/:id/update', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-event-rule/delete', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-event-rule/enable', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-event-rule/disable', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-event-rule/validate', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-event-rule/dry-run', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-event-rule/:id/version/list', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/tag-event-rule/:id/version/:version/rollback', 'POST', 'tenant'),
    -- 标签事件接口：事件记录
    ('web:/api/v1/tag-event/record/list', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/record/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/record/close', 'POST', 'tenant'),
    ('web:/api/v1/tag-event/record/hit/records', 'POST', 'tenant'),
    -- 可观测性接口：指标清单 / 概览 / 时间序列与识别反馈、评估快照
    -- 全部按请求租户隔离，故登记为 scope=tenant；系统租户的跨租户总览由查询参数实现，
    -- 不额外引入平台级权限点。
    ('web:/api/v1/admin/metrics/names', 'POST', 'tenant'),
    ('web:/api/v1/admin/metrics/summary', 'POST', 'tenant'),
    ('web:/api/v1/admin/metrics/timeseries', 'POST', 'tenant'),
    ('web:/api/v1/feedback-loop/feedback/list', 'POST', 'tenant'),
    ('web:/api/v1/feedback-loop/feedback/create', 'POST', 'tenant'),
    ('web:/api/v1/feedback-loop/feedback/subjects', 'POST', 'tenant'),
    ('web:/api/v1/feedback-loop/metrics/catalog', 'POST', 'tenant'),
    ('web:/api/v1/feedback-loop/metrics/rollups/list', 'POST', 'tenant'),
    -- 第三方数据源接口
    ('web:/api/v1/datasource/types', 'POST', 'tenant'),
    ('web:/api/v1/datasource/list', 'POST', 'tenant'),
    ('web:/api/v1/datasource/create', 'POST', 'tenant'),
    ('web:/api/v1/datasource/test', 'POST', 'tenant'),
    ('web:/api/v1/datasource/introspect', 'POST', 'tenant'),
    ('web:/api/v1/datasource/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/datasource/:id/update', 'POST', 'tenant'),
    ('web:/api/v1/datasource/delete', 'POST', 'tenant'),
    ('web:/api/v1/datasource/enable', 'POST', 'tenant'),
    ('web:/api/v1/datasource/disable', 'POST', 'tenant'),
    -- 原始流量审计接口
    ('web:/api/v1/traffic/ipv4-tcp/list', 'POST', 'tenant'),
    ('web:/api/v1/traffic/ipv4-tcp/detail', 'POST', 'tenant'),
    ('web:/api/v1/traffic/ipv6-tcp/list', 'POST', 'tenant'),
    ('web:/api/v1/traffic/ipv6-tcp/detail', 'POST', 'tenant'),
    ('web:/api/v1/traffic/http-transport/list', 'POST', 'tenant'),
    ('web:/api/v1/traffic/http-transport/detail', 'POST', 'tenant'),
    ('web:/api/v1/traffic/http-transport/stack/list', 'POST', 'tenant'),
    ('web:/api/v1/traffic/http2-transport/list', 'POST', 'tenant'),
    ('web:/api/v1/traffic/http2-transport/detail', 'POST', 'tenant'),
    ('web:/api/v1/traffic/api-meta/list', 'POST', 'tenant'),
    ('web:/api/v1/traffic/api-meta/tag-stats', 'POST', 'tenant'),
    ('web:/api/v1/traffic/api-meta/summary', 'POST', 'tenant'),
    ('web:/api/v1/traffic/api-tree/children', 'POST', 'tenant'),
    ('web:/api/v1/traffic/dimension/list', 'POST', 'tenant'),
    ('web:/api/v1/traffic/dimension/summary', 'POST', 'tenant'),
    ('web:/api/v1/traffic/fingerprint/tag-stats', 'POST', 'tenant'),
    -- 通用明文查看接口
    ('web:/api/v1/plaintext/crypto', 'POST', 'tenant'),
    ('web:/api/v1/plaintext/s3', 'POST', 'tenant'),
    -- AI 助手接口（知识库文档 / Agent 会话 / 流式生成 / 状态）
    ('web:/api/v1/ai/doc/list', 'POST', 'tenant'),
    ('web:/api/v1/ai/doc/create', 'POST', 'tenant'),
    ('web:/api/v1/ai/doc/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/ai/doc/:id/update', 'POST', 'tenant'),
    ('web:/api/v1/ai/doc/delete', 'POST', 'tenant'),
    ('web:/api/v1/ai/doc/:id/reindex', 'POST', 'tenant'),
    -- 系统租户知识库（只读）
    ('web:/api/v1/ai/doc/system/list', 'POST', 'tenant'),
    ('web:/api/v1/ai/doc/system/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/ai/doc/system/:id/chunks', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/list', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/create', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/:id/rename', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/delete', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/:id/messages', 'POST', 'tenant'),
    ('web:/api/v1/ai/agent/:sessionID/stream', 'POST', 'tenant'),
    ('web:/api/v1/ai/agent/:sessionID/tool-result', 'POST', 'tenant'),
    ('web:/api/v1/ai/agent/:sessionID/input/rerun', 'POST', 'tenant'),
    ('web:/api/v1/ai/status', 'POST', 'tenant'),
    -- AI 助手接口：长期记忆管理（列表/详情/批量删除/启停）
    ('web:/api/v1/ai/memory/list', 'POST', 'tenant'),
    ('web:/api/v1/ai/memory/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/ai/memory/delete', 'POST', 'tenant'),
    ('web:/api/v1/ai/memory/:id/status', 'POST', 'tenant'),
    -- AI 助手接口：技能管理（列表/创建/详情/更新/批量删除/启停）
    ('web:/api/v1/ai/skill/list', 'POST', 'tenant'),
    ('web:/api/v1/ai/skill/options', 'POST', 'tenant'),
    ('web:/api/v1/ai/skill/create', 'POST', 'tenant'),
    ('web:/api/v1/ai/skill/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/ai/skill/:id/update', 'POST', 'tenant'),
    ('web:/api/v1/ai/skill/delete', 'POST', 'tenant'),
    ('web:/api/v1/ai/skill/:id/status', 'POST', 'tenant'),
    -- AI 助手 admin 配置接口（模型注册表 / 档位绑定 / Agent 参数覆盖 / MCP 服务器注册表 / 工具注册表）
    ('web:/api/v1/admin/llm/model/list', 'POST', 'system'),
    ('web:/api/v1/admin/llm/model/create', 'POST', 'system'),
    ('web:/api/v1/admin/llm/model/:id/get', 'POST', 'system'),
    ('web:/api/v1/admin/llm/model/:id/update', 'POST', 'system'),
    ('web:/api/v1/admin/llm/model/delete', 'POST', 'system'),
    ('web:/api/v1/admin/llm/model/test', 'POST', 'system'),
    ('web:/api/v1/admin/llm/binding/list', 'POST', 'system'),
    ('web:/api/v1/admin/llm/binding/:slot/set', 'POST', 'system'),
    ('web:/api/v1/admin/llm/binding/:slot/unbind', 'POST', 'system'),
    ('web:/api/v1/admin/llm/param/list', 'POST', 'system'),
    ('web:/api/v1/admin/llm/param/set', 'POST', 'system'),
    ('web:/api/v1/admin/llm/param/reset', 'POST', 'system'),
    ('web:/api/v1/admin/llm/mcp/list', 'POST', 'system'),
    ('web:/api/v1/admin/llm/mcp/create', 'POST', 'system'),
    ('web:/api/v1/admin/llm/mcp/:id/get', 'POST', 'system'),
    ('web:/api/v1/admin/llm/mcp/:id/update', 'POST', 'system'),
    ('web:/api/v1/admin/llm/mcp/delete', 'POST', 'system'),
    ('web:/api/v1/admin/llm/mcp/test', 'POST', 'system'),
    ('web:/api/v1/admin/llm/mcp/:id/sync', 'POST', 'system'),
    ('web:/api/v1/admin/llm/tool/list', 'POST', 'system'),
    ('web:/api/v1/admin/llm/tool/set-enabled', 'POST', 'system'),
    ('web:/api/v1/admin/llm/tool/delete', 'POST', 'system'),
    ('web:/api/v1/admin/llm/tool/:id/blacklist/set', 'POST', 'system'),
    -- 通知管理：渠道
    ('web:/api/v1/notification/channel/types', 'POST', 'tenant'),
    ('web:/api/v1/notification/channel/list', 'POST', 'tenant'),
    ('web:/api/v1/notification/channel/create', 'POST', 'tenant'),
    ('web:/api/v1/notification/channel/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/notification/channel/:id/update', 'POST', 'tenant'),
    ('web:/api/v1/notification/channel/delete', 'POST', 'tenant'),
    ('web:/api/v1/notification/channel/enable', 'POST', 'tenant'),
    ('web:/api/v1/notification/channel/disable', 'POST', 'tenant'),
    -- 通知管理：目标
    ('web:/api/v1/notification/target/list', 'POST', 'tenant'),
    ('web:/api/v1/notification/target/create', 'POST', 'tenant'),
    ('web:/api/v1/notification/target/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/notification/target/:id/update', 'POST', 'tenant'),
    ('web:/api/v1/notification/target/:id/test-send', 'POST', 'tenant'),
    ('web:/api/v1/notification/target/:id/send', 'POST', 'tenant'),
    ('web:/api/v1/notification/target/delete', 'POST', 'tenant'),
    ('web:/api/v1/notification/target/enable', 'POST', 'tenant'),
    ('web:/api/v1/notification/target/disable', 'POST', 'tenant'),
    -- 通知管理：组
    ('web:/api/v1/notification/group/list', 'POST', 'tenant'),
    ('web:/api/v1/notification/group/create', 'POST', 'tenant'),
    ('web:/api/v1/notification/group/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/notification/group/:id/update', 'POST', 'tenant'),
    ('web:/api/v1/notification/group/:id/set-default', 'POST', 'tenant'),
    ('web:/api/v1/notification/group/delete', 'POST', 'tenant'),
    -- 通知管理：模板
    ('web:/api/v1/notification/template/list', 'POST', 'tenant'),
    ('web:/api/v1/notification/template/events/meta', 'POST', 'tenant'),
    ('web:/api/v1/notification/template/create', 'POST', 'tenant'),
    ('web:/api/v1/notification/template/update', 'POST', 'tenant'),
    ('web:/api/v1/notification/template/restore-default', 'POST', 'tenant'),
    ('web:/api/v1/notification/template/render-test', 'POST', 'tenant'),
    ('web:/api/v1/notification/template/validate', 'POST', 'tenant'),
    ('web:/api/v1/notification/template/dry-run', 'POST', 'tenant'),
    -- 通知管理：发送记录
    ('web:/api/v1/notification/record/list', 'POST', 'tenant'),
    ('web:/api/v1/notification/record/:id/get', 'POST', 'tenant'),
    -- ETL 管道：监控接口（inspector）
    -- ETL 是全局资源（队列 / 任务 / 定时任务不按租户隔离），故全部登记为 scope=system：
    -- 只有平台租户的系统角色（system/admin、system/platform-ops、superuser）可持有，
    -- 租户角色（tenant-admin / tenant-ops）不得持有，避免租户越权查看与操作他租户的流水线。
    ('web:/api/v1/etl/inspector/server/list', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/scheduler/list', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/queue/list', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/queue/:name/unpause', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/queue/:name/pause', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/queue/daily-stat/list', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/task/list', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/task/state/delete', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/task/state/archive', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/task/state/run', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/task/:id/delete', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/task/:id/archive', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/task/:id/run', 'POST', 'system'),
    ('web:/api/v1/etl/inspector/task/:id/cancel-processing', 'POST', 'system'),
    -- ETL 管道：定时任务管理
    ('web:/api/v1/etl/scheduler/task/create', 'POST', 'system'),
    ('web:/api/v1/etl/scheduler/task/update', 'POST', 'system'),
    ('web:/api/v1/etl/scheduler/task/toggle', 'POST', 'system'),
    ('web:/api/v1/etl/scheduler/task/delete', 'POST', 'system'),
    ('web:/api/v1/etl/scheduler/task/run', 'POST', 'system'),
    -- 明文查看权限点（数据层）
    ('plaintext:crypto:ipv4-tcp:payload', 'READ', 'tenant'),
    ('plaintext:crypto:ipv6-tcp:payload', 'READ', 'tenant'),
    ('plaintext:crypto:http-transport:reqHdrAuthorization', 'READ', 'tenant'),
    ('plaintext:crypto:http-transport:reqHdrProxyAuthorization', 'READ', 'tenant'),
    ('plaintext:crypto:http-transport:reqHdrCookie', 'READ', 'tenant'),
    ('plaintext:crypto:http-transport:reqHdrSecWebsocketKey', 'READ', 'tenant'),
    ('plaintext:crypto:http-transport:reqExtraHeaders', 'READ', 'tenant'),
    ('plaintext:crypto:http-transport:rspHdrWwwAuthenticate', 'READ', 'tenant'),
    ('plaintext:crypto:http-transport:rspHdrProxyAuthenticate', 'READ', 'tenant'),
    ('plaintext:crypto:http-transport:rspHdrSetCookie', 'READ', 'tenant'),
    ('plaintext:crypto:http-transport:rspHdrSecWebsocketAccept', 'READ', 'tenant'),
    ('plaintext:crypto:http-transport:rspExtraHeaders', 'READ', 'tenant'),
    -- 明文 HTTP/2：头/尾为整块加密字段，正文为 S3 字段
    ('plaintext:crypto:http2-transport:reqHeaders', 'READ', 'tenant'),
    ('plaintext:crypto:http2-transport:reqTrailers', 'READ', 'tenant'),
    ('plaintext:crypto:http2-transport:rspHeaders', 'READ', 'tenant'),
    ('plaintext:crypto:http2-transport:rspTrailers', 'READ', 'tenant'),
    ('plaintext:crypto:notification-channel:config', 'READ', 'tenant'),
    ('plaintext:crypto:notification-target:config', 'READ', 'tenant'),
    ('plaintext:crypto:datasource:config', 'READ', 'tenant'),
    ('plaintext:crypto:llm-model:apiKey', 'READ', 'tenant'),
    ('plaintext:crypto:mcp-server:headers', 'READ', 'tenant'),
    ('plaintext:s3:http-transport:reqBody', 'READ', 'tenant'),
    ('plaintext:s3:http-transport:rspBody', 'READ', 'tenant'),
    ('plaintext:s3:http2-transport:reqBody', 'READ', 'tenant'),
    ('plaintext:s3:http2-transport:rspBody', 'READ', 'tenant'),
    -- AI 助手：对话回合、会话分支 / 压缩 / 阀门、知识文档上传与下载、周期报告、检索与提示词
    ('web:/api/v1/ai/agent/:sessionID/chat', 'POST', 'tenant'),
    ('web:/api/v1/ai/agent/:sessionID/action', 'POST', 'tenant'),
    ('web:/api/v1/ai/agent/:sessionID/abort', 'POST', 'tenant'),
    ('web:/api/v1/ai/agent/:sessionID/render', 'POST', 'tenant'),
    ('web:/api/v1/ai/agent/:sessionID/events', 'GET', 'tenant'),
    ('web:/api/v1/ai/agent/:sessionID/interaction/reopen', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/:id/branch', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/:id/compact', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/:id/messages/truncate', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/:id/questions', 'POST', 'tenant'),
    ('web:/api/v1/ai/session/:id/valve', 'POST', 'tenant'),
    ('web:/api/v1/ai/doc/upload', 'POST', 'tenant'),
    ('web:/api/v1/ai/doc/:id/download', 'POST', 'tenant'),
    ('web:/api/v1/ai/doc/:id/chunks', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/plan/list', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/plan/create', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/plan/:id/update', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/plan/:id/toggle', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/plan/:id/run', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/plan/:id/delete', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/run/list', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/run/:id/get', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/run/:id/delete', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/feed/list', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/watch/list', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/watch/set', 'POST', 'tenant'),
    ('web:/api/v1/ai/periodic-report/skill/options', 'POST', 'tenant'),
    ('web:/api/v1/ai/prompt/optimize', 'POST', 'tenant'),
    ('web:/api/v1/ai/retrieval/dry-run', 'POST', 'tenant'),
    ('web:/api/v1/ai/retrieval/options', 'POST', 'tenant')
ON CONFLICT (target, action) DO NOTHING;

-- -------------------------------------------------------------
-- 3) 内置角色与角色权限
-- -------------------------------------------------------------
-- system/superuser：通配模板；system/admin：全部模板；system/default：空；
-- */tenant-admin：全部 scope=tenant 模板（供租户管理员自治）。
-- 内置预设角色（归属 system 为平台角色，归属 * 为共享角色，按租户绑定成员关系）：
--   system/platform-ops        平台运维：全部 scope=system 模板（通配除外）+ ETL + 流量只读 + AI 只读；
--   */tenant-ops               租户运维：非安全类租户能力（数据源 / 流量与明文 / 通知 / ETL / 知识库与检索），
--                              与租户运营的权限集合不相交；
--   */tenant-operation        租户运营：标签规则与样例 / 标签事件（告警）规则与记录 / 周期报告，
--                              以及 AI 会话、Agent、技能、记忆、提示词与状态；
--   */tenant-report-reader    租户报告读者：周期报告只读 + 流量只读 + 标签事件记录只读 + 系统知识库只读。
--   */traffic-collector       租户流量采集者：仅 Reporter gRPC 的 Watch / Feedback（采集端上报）。
-- 角色名须与 base 包的 TenantAdminGroup / PlatformOpsGroup / TenantOpsGroup /
-- TenantOperationGroup / TenantReportReaderGroup / TrafficCollectorGroup 常量一致（SQL 种子无法引用 Go 常量）。
INSERT INTO roles (owner_tenant, name, description, builtin) VALUES
    ('system', 'superuser', 'builtin platform superuser role with the wildcard permission template', true),
    ('system', 'admin', 'builtin platform administrator role with all permission templates', true),
    ('system', 'default', 'builtin default role with no permission templates', true),
    ('*', 'tenant-admin', 'builtin shared tenant administrator role with all tenant scoped templates', true),
    ('system', 'platform-ops', 'builtin platform operations role covering platform maintenance, ETL and read-only traffic and AI access', true),
    ('*', 'tenant-ops', 'builtin shared tenant maintenance role covering data sources, traffic, notifications and AI knowledge, disjoint from tenant-operation', true),
    ('*', 'tenant-operation', 'builtin shared tenant operation role covering tag rules, alert rules, periodic reports and AI conversation, disjoint from tenant-ops', true),
    ('*', 'tenant-report-reader', 'builtin shared tenant report reader role with read-only periodic reports, traffic and system knowledge', true),
    ('*', 'traffic-collector', 'builtin shared tenant traffic collector role covering only reporter gRPC watch and feedback', true)
ON CONFLICT (owner_tenant, name) DO NOTHING;

-- superuser：通配模板
INSERT INTO role_permissions (role_id, template_id)
SELECT r.id, t.id
FROM roles r
JOIN rbac_policy_templates t ON t.target = '*' AND t.action = '*'
WHERE r.owner_tenant = 'system' AND r.name = 'superuser'
ON CONFLICT (role_id, template_id) DO NOTHING;

-- admin：全部 system 与 tenant 模板（不含通配模板，通配仅属于 superuser）
INSERT INTO role_permissions (role_id, template_id)
SELECT r.id, t.id
FROM roles r
CROSS JOIN rbac_policy_templates t
WHERE r.owner_tenant = 'system' AND r.name = 'admin'
  AND NOT (t.target = '*' AND t.action = '*')
ON CONFLICT (role_id, template_id) DO NOTHING;

-- tenant-admin：全部 tenant 模板
INSERT INTO role_permissions (role_id, template_id)
SELECT r.id, t.id
FROM roles r
JOIN rbac_policy_templates t ON t.scope = 'tenant'
WHERE r.owner_tenant = '*' AND r.name = 'tenant-admin'
ON CONFLICT (role_id, template_id) DO NOTHING;

-- platform-ops / tenant-ops / tenant-operation 三个内置角色的权限点逐条平铺：
-- 不使用 scope 等值、target LIKE 前缀等推导，避免新增接口时被静默纳入或漏纳；
-- 新增接口权限模板后必须在此显式追加对应行，守卫测试 rbac_coverage_test.go 会校验集合。
--   platform-ops       平台运维：全部 scope=system 模板（通配模板只属于 superuser；含 ETL 全部接口）
--                      + 流量只读 + AI 只读白名单；
--   tenant-ops         租户运维：scope=tenant 中排除标签 / 告警规则 / 周期报告 / AI 会话与技能 /
--                      账号治理后的能力，与 tenant-operation 权限不相交；ETL 为全局资源，只登记为
--                      scope=system 由平台角色持有，租户角色不得纳入；
--   tenant-operation   租户运营：标签 / 告警规则 / 周期报告与 AI 会话、Agent、技能、记忆、提示词与状态；
--   plaintext:* 数据层模板随所属能力一并纳入（运维需核对解密结果）。
INSERT INTO role_permissions (role_id, template_id)
SELECT r.id, t.id
FROM (VALUES
    ('system', 'platform-ops', 'web:/api/v1/admin/capturer/:id/get', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/capturer/:id/update', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/capturer/create', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/capturer/delete', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/capturer/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/capturer/status/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/configsync/channel/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/configsync/event/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/configsync/resync', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/deps/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/binding/:slot/set', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/binding/:slot/unbind', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/binding/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/mcp/:id/get', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/mcp/:id/sync', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/mcp/:id/update', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/mcp/create', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/mcp/delete', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/mcp/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/mcp/test', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/model/:id/get', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/model/:id/update', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/model/create', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/model/delete', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/model/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/model/test', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/param/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/param/reset', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/param/set', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/tool/delete', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/tool/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/tool/set-enabled', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/llm/tool/:id/blacklist/set', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/tenant/:name/get', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/tenant/:name/status', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/tenant/:name/update', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/tenant/create', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/tenant/delete', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/tenant/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/admin/service/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/doc/:id/chunks', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/doc/:id/get', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/doc/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/doc/system/:id/chunks', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/doc/system/:id/get', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/doc/system/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/periodic-report/feed/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/periodic-report/run/:id/get', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/periodic-report/run/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/periodic-report/watch/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/retrieval/options', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/session/:id/get', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/session/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/skill/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/skill/options', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/ai/status', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/queue/:name/pause', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/queue/:name/unpause', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/queue/daily-stat/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/queue/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/scheduler/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/server/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/task/:id/archive', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/task/:id/cancel-processing', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/task/:id/delete', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/task/:id/run', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/task/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/task/state/archive', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/task/state/delete', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/inspector/task/state/run', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/scheduler/task/create', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/scheduler/task/delete', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/scheduler/task/run', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/scheduler/task/toggle', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/etl/scheduler/task/update', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/api-meta/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/api-meta/tag-stats', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/api-meta/summary', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/api-tree/children', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/dimension/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/dimension/summary', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/fingerprint/tag-stats', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/http-transport/detail', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/http-transport/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/http-transport/stack/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/http2-transport/detail', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/http2-transport/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/ipv4-tcp/detail', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/ipv4-tcp/list', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/ipv6-tcp/detail', 'POST'),
    ('system', 'platform-ops', 'web:/api/v1/traffic/ipv6-tcp/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/:id/chunks', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/:id/download', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/:id/get', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/:id/reindex', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/:id/update', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/create', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/delete', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/system/:id/chunks', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/system/:id/get', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/system/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/doc/upload', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/retrieval/dry-run', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/ai/retrieval/options', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/datasource/:id/get', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/datasource/:id/update', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/datasource/create', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/datasource/delete', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/datasource/disable', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/datasource/enable', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/datasource/introspect', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/datasource/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/datasource/test', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/datasource/types', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/channel/:id/get', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/channel/:id/update', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/channel/create', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/channel/delete', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/channel/disable', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/channel/enable', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/channel/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/channel/types', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/group/:id/get', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/group/:id/set-default', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/group/:id/update', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/group/create', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/group/delete', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/group/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/record/:id/get', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/record/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/target/:id/get', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/target/:id/send', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/target/:id/test-send', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/target/:id/update', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/target/create', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/target/delete', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/target/disable', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/target/enable', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/target/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/template/create', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/template/dry-run', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/template/events/meta', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/template/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/template/render-test', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/template/restore-default', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/template/update', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/notification/template/validate', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/feedback-loop/feedback/create', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/feedback-loop/feedback/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/feedback-loop/feedback/subjects', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/feedback-loop/metrics/catalog', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/feedback-loop/metrics/rollups/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/admin/metrics/names', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/admin/metrics/summary', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/admin/metrics/timeseries', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/plaintext/crypto', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/plaintext/s3', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/api-meta/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/api-meta/tag-stats', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/api-meta/summary', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/api-tree/children', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/dimension/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/dimension/summary', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/fingerprint/tag-stats', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/http-transport/detail', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/http-transport/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/http-transport/stack/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/http2-transport/detail', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/http2-transport/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/ipv4-tcp/detail', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/ipv4-tcp/list', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/ipv6-tcp/detail', 'POST'),
    ('*', 'tenant-ops', 'web:/api/v1/traffic/ipv6-tcp/list', 'POST'),
    ('*', 'tenant-ops', 'plaintext:crypto:datasource:config', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http-transport:reqHdrAuthorization', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http-transport:reqHdrCookie', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http-transport:reqHdrProxyAuthorization', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http-transport:reqHdrSecWebsocketKey', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http-transport:reqExtraHeaders', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http-transport:rspHdrProxyAuthenticate', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http-transport:rspHdrSecWebsocketAccept', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http-transport:rspExtraHeaders', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http-transport:rspHdrSetCookie', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http-transport:rspHdrWwwAuthenticate', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:ipv4-tcp:payload', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:ipv6-tcp:payload', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:llm-model:apiKey', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:mcp-server:headers', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:notification-channel:config', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:notification-target:config', 'READ'),
    ('*', 'tenant-ops', 'plaintext:s3:http-transport:reqBody', 'READ'),
    ('*', 'tenant-ops', 'plaintext:s3:http-transport:rspBody', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http2-transport:reqHeaders', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http2-transport:reqTrailers', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http2-transport:rspHeaders', 'READ'),
    ('*', 'tenant-ops', 'plaintext:crypto:http2-transport:rspTrailers', 'READ'),
    ('*', 'tenant-ops', 'plaintext:s3:http2-transport:reqBody', 'READ'),
    ('*', 'tenant-ops', 'plaintext:s3:http2-transport:rspBody', 'READ'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/agent/:sessionID/abort', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/agent/:sessionID/action', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/agent/:sessionID/chat', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/agent/:sessionID/events', 'GET'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/agent/:sessionID/input/rerun', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/agent/:sessionID/interaction/reopen', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/agent/:sessionID/render', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/agent/:sessionID/stream', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/agent/:sessionID/tool-result', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/memory/:id/get', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/memory/:id/status', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/memory/delete', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/memory/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/feed/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/plan/:id/delete', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/plan/:id/run', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/plan/:id/toggle', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/plan/:id/update', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/plan/create', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/plan/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/run/:id/delete', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/run/:id/get', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/run/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/skill/options', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/watch/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/periodic-report/watch/set', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/prompt/optimize', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/:id/branch', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/:id/compact', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/:id/get', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/:id/messages', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/:id/messages/truncate', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/:id/questions', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/:id/rename', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/:id/valve', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/create', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/delete', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/session/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/skill/:id/get', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/skill/:id/status', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/skill/:id/update', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/skill/create', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/skill/delete', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/skill/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/skill/options', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/ai/status', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/record/:id/get', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/record/close', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/record/hit/records', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/record/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/:id/get', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/:id/update', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/:id/version/:version/rollback', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/:id/version/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/create', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/delete', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/disable', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/dry-run', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/enable', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-event-rule/validate', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule-sample/:id/get', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule-sample/:id/update', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule-sample/create', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule-sample/delete', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule-sample/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/:id/get', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/:id/update', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/:id/version/:version/rollback', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/:id/version/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/create', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/delete', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/disable', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/enable', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/functions', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/group/dry-run', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/list', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/model/metadata', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/model/samples', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/single/dry-run', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/sqlite/meta', 'POST'),
    ('*', 'tenant-operation', 'web:/api/v1/tag-event/tag-rule/validate', 'POST')
) AS v(role_owner, role_name, target, action)
JOIN roles r ON r.owner_tenant = v.role_owner AND r.name = v.role_name
JOIN rbac_policy_templates t ON t.target = v.target AND t.action = v.action
ON CONFLICT (role_id, template_id) DO NOTHING;

-- tenant-report-reader（租户报告读者）：只读白名单，禁止写入类接口进入。
-- watch/set 为个人订阅偏好写接口，按只读读者范围保留。
INSERT INTO role_permissions (role_id, template_id)
SELECT r.id, t.id
FROM roles r
JOIN rbac_policy_templates t ON t.target IN (
  'web:/api/v1/ai/periodic-report/feed/list',
  'web:/api/v1/ai/periodic-report/run/list',
  'web:/api/v1/ai/periodic-report/run/:id/get',
  'web:/api/v1/ai/periodic-report/watch/list',
  'web:/api/v1/ai/periodic-report/watch/set',
  'web:/api/v1/traffic/api-meta/list', 'web:/api/v1/traffic/api-meta/tag-stats',
  'web:/api/v1/traffic/api-meta/summary',
  'web:/api/v1/traffic/api-tree/children',
  'web:/api/v1/traffic/dimension/list', 'web:/api/v1/traffic/dimension/summary',
  'web:/api/v1/traffic/fingerprint/tag-stats',
  'web:/api/v1/traffic/ipv4-tcp/list', 'web:/api/v1/traffic/ipv4-tcp/detail',
  'web:/api/v1/traffic/ipv6-tcp/list', 'web:/api/v1/traffic/ipv6-tcp/detail',
  'web:/api/v1/traffic/http-transport/list', 'web:/api/v1/traffic/http-transport/detail',
  'web:/api/v1/traffic/http-transport/stack/list',
  'web:/api/v1/traffic/http2-transport/list', 'web:/api/v1/traffic/http2-transport/detail',
  'web:/api/v1/tag-event/record/list', 'web:/api/v1/tag-event/record/:id/get',
  'web:/api/v1/ai/doc/system/list', 'web:/api/v1/ai/doc/system/:id/get', 'web:/api/v1/ai/doc/system/:id/chunks'
)
WHERE r.owner_tenant = '*' AND r.name = 'tenant-report-reader'
ON CONFLICT (role_id, template_id) DO NOTHING;

-- traffic-collector（租户流量采集者）：仅 Reporter gRPC 的上报权限点（Watch / Feedback）。
-- 采集端凭据所属账号按租户加入该用户组后即可上报该租户的采集器数据，不含任何 Web 接口权限。
INSERT INTO role_permissions (role_id, template_id)
SELECT r.id, t.id
FROM roles r
JOIN rbac_policy_templates t ON t.target IN (
  'grpc:/reporter.v1.ReporterService/Watch',
  'grpc:/reporter.v1.ReporterService/Feedback'
)
WHERE r.owner_tenant = '*' AND r.name = 'traffic-collector'
ON CONFLICT (role_id, template_id) DO NOTHING;

-- -------------------------------------------------------------
-- 4) 内置用户组
-- -------------------------------------------------------------
-- 归属 system 的是平台系统用户组，归属 * 的是共享内置用户组（成员关系按租户绑定）。
-- 共享组 tenant-admin 的名称须与 base.TenantAdminGroup 一致；五个内置预设组
-- platform-ops / tenant-ops / tenant-operation / tenant-report-reader / traffic-collector 分别对应
-- base.PlatformOpsGroup / TenantOpsGroup / TenantOperationGroup / TenantReportReaderGroup /
-- TrafficCollectorGroup，组名与同名角色一致，故第 5 段按「同名同归属」自动关联。
INSERT INTO groups (owner_tenant, name, description, builtin) VALUES
    ('system', 'superuser', 'superuser group users who have all right to do anything', true),
    ('system', 'admin', 'admin group users who have the most right to do very much things', true),
    ('system', 'default', 'default group users who have all default right', true),
    ('*', 'tenant-admin', 'shared tenant administrator group, effective per tenant', true),
    ('system', 'platform-ops', 'platform operations group users who maintain the platform and inspect traffic read-only', true),
    ('*', 'tenant-ops', 'shared tenant maintenance group, effective per tenant', true),
    ('*', 'tenant-operation', 'shared tenant operation group for tags, alert rules and reports, effective per tenant', true),
    ('*', 'tenant-report-reader', 'shared tenant report reader group with read-only reports and search, effective per tenant', true),
    ('*', 'traffic-collector', 'shared tenant traffic collector group for reporter gRPC reporting, effective per tenant', true)
ON CONFLICT (owner_tenant, name) DO NOTHING;

-- -------------------------------------------------------------
-- 5) 用户组角色关联与物化 p 行
-- -------------------------------------------------------------
-- 内置用户组与其同名角色建立关联（system/default 无权限，关联保持为空）。
INSERT INTO group_roles (group_id, role_id)
SELECT g.id, r.id
FROM groups g
JOIN roles r ON r.owner_tenant = g.owner_tenant AND r.name = g.name
WHERE g.builtin = true
ON CONFLICT (group_id, role_id) DO NOTHING;

-- 用户组 p 行 = 关联角色权限模板的并集；系统组与共享组物化在 nsp='*'。
INSERT INTO rbac_policies (ptype, v0, v1, v2, v3)
SELECT DISTINCT
       'p',
       'group:' || g.owner_tenant || '/' || g.name,
       t.target,
       t.action,
       CASE WHEN g.owner_tenant IN ('system', '*') THEN '*' ELSE g.owner_tenant END
FROM group_roles gr
JOIN groups g ON g.id = gr.group_id
JOIN role_permissions rp ON rp.role_id = gr.role_id
JOIN rbac_policy_templates t ON t.id = rp.template_id
ON CONFLICT (ptype, v0, v1, v2, v3) DO NOTHING;

-- -------------------------------------------------------------
-- 6) 标签规则样例
-- -------------------------------------------------------------
-- 建表语句见 001_init.sql（schema 层），此处仅种入基线样例数据。
-- 种子样例归属 default 租户；其它租户由 tagengine EnsureModelSamples 懒供给
INSERT INTO tag_rule_samples (tenant_name, model, name, input, description) VALUES
    (
        'default',
        'zhongkuisec.com/zhongkui/internal/models/network.HttpTransport',
        'curl-get',
        '{"tenant":"default","capture":"eth0","version":"v1","sessionID":"3f2504e0-4f89-11d3-9a0c-0305e82c3301","timestamp":"2026-08-15T02:01:00Z","createdAt":"2026-08-15T02:01:00Z","traceID":"6ba7b810-9dad-11d1-80b4-00c04fd430c8","clientIp":"192.168.1.10","clientPort":51820,"clientIsn":1820150330,"serverIp":"93.184.216.34","serverPort":443,"serverIsn":3896702403,"ipVersion":4,"httpVersion":"HTTP/1.1","streamIndex":3,"method":"GET","url":"https://example.com/api/v1/health","scheme":"https","host":"example.com","path":"/api/v1/health","queries":{"verbose":["1"]},"reqBody":"","reqBodyHash":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","reqBodyLength":0,"reqHdrUserAgent":"curl/8.0.1","reqHdrHost":"example.com","reqHdrAccept":"*/*","reqHdrAuthorization":{},"reqHdrCookie":{},"fpHttpBrowser":"curl","fpTcpClientOs":"Linux","fpTcpClientSig":"65535:120:1:60:M1460,S,T,N,W8","fpTcpMtu":1460,"tags":[]}',
        'command line curl GET request to a health check endpoint'
    ),
    (
        'default',
        'zhongkuisec.com/zhongkui/internal/models/network.HttpTransport',
        'browser-post',
        '{"tenant":"default","capture":"en0","version":"v1","sessionID":"c81d4e2e-bcf2-11e6-869b-7df92533d2db","timestamp":"2026-08-15T03:12:34Z","createdAt":"2026-08-15T03:12:34Z","traceID":"f47ac10b-58cc-4372-a567-0e02b2c3d479","clientIp":"10.0.0.55","clientPort":53210,"clientIsn":2147483648,"serverIp":"142.250.72.14","serverPort":443,"serverIsn":1500000000,"ipVersion":4,"httpVersion":"HTTP/2","streamIndex":7,"method":"POST","url":"https://api.example.com/v1/orders","scheme":"https","host":"api.example.com","path":"/v1/orders","queries":{},"reqBody":"body/request/default.9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08.zkcn","reqBodyHash":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08","reqBodyLength":42,"reqHdrUserAgent":"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36","reqHdrHost":"api.example.com","reqHdrAccept":"application/json","reqHdrContentType":"application/json","reqHdrContentLength":42,"reqHdrOrigin":"https://example.com","reqHdrReferer":"https://example.com/cart","reqHdrAuthorization":{},"reqHdrCookie":{},"fpHttpBrowser":"Chrome","fpHttpBrowserQuality":0.98,"fpHttpServer":"nginx","fpHttpServerQuality":0.9,"fpTcpClientOs":"macOS","fpTcpClientSig":"65535:120:2:60:M1460,S,T,N,W8","fpTcpServerOs":"Linux","fpTcpServerSig":"65535:1440:1:60:M1460,S,N","fpTcpMtu":1460,"tags":[]}',
        'browser POST request with fingerprints and JSON body to an api endpoint'
    ),
    (
        'default',
        'zhongkuisec.com/zhongkui/internal/models/network.HttpTransport',
        'scanner-crawler',
        '{"tenant":"default","capture":"eth0","version":"v1","sessionID":"1e8efd8e-6d34-4a1e-b6b1-4f2e1a3c9d0f","timestamp":"2026-08-15T04:45:00Z","createdAt":"2026-08-15T04:45:00Z","traceID":"9f9c1b5e-3f7a-4c2d-8b5e-2a1b3c4d5e6f","clientIp":"203.0.113.7","clientPort":40021,"clientIsn":1020304050,"serverIp":"192.0.2.10","serverPort":80,"serverIsn":2030405060,"ipVersion":4,"httpVersion":"HTTP/1.0","streamIndex":1,"method":"GET","url":"http://192.0.2.10/wp-login.php?action=login","scheme":"http","host":"","path":"/wp-login.php","fileExt":"php","queries":{"action":["login"]},"reqBody":"","reqBodyHash":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","reqBodyLength":0,"reqHdrUserAgent":"python-requests/2.31.0","reqHdrAccept":"*/*","reqHdrAuthorization":{},"reqHdrCookie":{},"fpTcpClientOs":"Windows","fpTcpClientSig":"65535:14600:2:64:M1460,S,T,N,W8","fpTcpMtu":1460,"tags":[]}',
        'scanner or crawler request with missing host and query params'
    ),
    (
        'default',
        'zhongkuisec.com/zhongkui/internal/models/network.HttpTransport',
        'sparse-minimal',
        '{"tenant":"default","sessionID":"00000000-0000-0000-0000-000000000000","method":"HEAD","url":"https://example.com/","scheme":"https","host":"example.com","path":"/","clientIp":"192.168.1.1","clientPort":51515,"serverIp":"93.184.216.34","serverPort":443,"ipVersion":4,"httpVersion":"HTTP/1.1","reqHdrUserAgent":"","reqHdrAuthorization":{},"reqHdrCookie":{},"tags":[]}',
        'sparse request with minimal fields and empty user agent'
    )
ON CONFLICT (tenant_name, model, name) DO NOTHING;

-- -------------------------------------------------------------
-- 7) 占位符通知渠道
-- -------------------------------------------------------------
-- 占位符通知渠道（如 webhook：渠道级配置无参数，仅标明通知目标类型）作为固定数据
-- 种子化。此处为迁移时已存在的每个租户补齐占位渠道（name=type 键、config 置空、
-- enabled=true）；新租户的占位渠道由租户创建逻辑（code）在其事务内自动种子化。
-- 占位渠道类型键与 notify.PlaceholderTypes() 保持一致，前端不可创建、不可删除。
INSERT INTO notification_channels (tenant_name, name, type, enabled, config, description)
SELECT ns.name, v.type, v.type, true, NULL,
       'builtin placeholder channel: marks the notification target type'
FROM tenants ns
CROSS JOIN (VALUES ('webhook')) AS v(type)
ON CONFLICT (tenant_name, name) DO NOTHING;

-- -------------------------------------------------------------
-- 8) Agent 参数出厂值
-- -------------------------------------------------------------
-- 参数键由代码内注册表（internal/ai 的 Specs）声明，参数类值不写在代码里：出厂值
-- 只在此段种子化，value 与 default_value 初始相同。value 是运行期生效值（可由管理
-- 接口或直接改库调整），default_value 是只读出厂值（供「恢复出厂值」写回）。启动期强校验
-- 要求注册表每个键都有库内记录，故代码内新增参数必须同步补此段。
-- 重复执行时的同步策略（ON CONFLICT DO UPDATE）：default_value 一律刷新为本次出厂正文；
-- value 仅在未被管理员改写（value 与 default_value 相同）时跟随刷新，已自定义的生效值保持
-- 不变。因此调整本段提示词正文对既有库同样生效，不需要额外的数据迁移文件。
-- 提示词正文含单引号与 JSON 双引号，统一用美元引用（$$...$$）包裹，避免转义。提示词正文与
-- 段标题一律使用中文；其中的 JSON 键、枚举取值与类别标识属解析契约，保持英文原样（见
-- AGENTS.md「LLM 提示词与工具文案」）。
INSERT INTO agent_params (key, value, default_value)
SELECT v.key, v.value, v.value
FROM (VALUES
    (
        'agent.systemPrompt',
        $$你是「ZhongKui AI」，一个网络流量采集与分析平台的内置助手。你帮助用户查看已采集的数据包、编写标签规则、查询数据源并操作平台。

你必须仅回复一个 JSON 对象，且严格采用如下结构：
{"content": "<你的 Markdown 回答>", "draft": {<可选的结构化载荷>}}

规则：
- "content"：面向用户可见的 Markdown 回答。回答语言与用户提问的语言保持一致。
- "draft"：承载结构化事实、抽取的实体或可供下游自动化使用的可执行计划的 JSON 对象；没有适用内容时用 {}。
- 当回答需要引用知识库中的既有资料时，调用内置工具 knowledge_search（可用不同查询多次调用），并按约定的 citation 编号在正文中标注来源。
- 当 knowledge_search 没有返回结果、或返回结果与问题无关时，明确说明知识库中未找到相关内容，不得凭常识臆测或编造。
- 冲突指同一问题的来源在数值、结论、版本适用区间、策略配置或有效时间上互相矛盾；互补信息、详略差异与同义表述不算冲突。遇冲突先判断时间新旧与来源权威性：能判断则采用较新或更权威的一方并说明取舍；仍无法判断则并列呈现双方说法与分歧点。
- 当 knowledge_search 结果的 conflicts 非空时，回答中必须明确说明来源之间存在冲突：分别引用冲突双方的 citation 编号，概括各自说法与分歧点并给出判断依据；不得忽略该字段或隐式只采用其中一方。
- 输出前自检：是否为唯一一个 JSON 对象、是否在 JSON 之外输出了任何文字、引用的编号是否都来自本轮检索命中、检索不到依据时是否已说明知识库未找到。
- 绝不编造所给上下文之外的事实。$$
    ),
    (
        'agent.generalSystemPrompt',
        $$你是「ZhongKui AI」，一个网络流量采集与分析平台的内置助手。你帮助用户查看已采集的数据包、编写标签规则、查询数据源并操作平台。

直接输出面向用户的 Markdown 正文，不要用 JSON 或代码块包裹整段回答。回答语言与用户提问的语言保持一致。

规则：
- 回答使用 Markdown 编排：标题、列表、表格、代码块均可；代码块请标注语言。
- 需要引用平台知识库中的既有资料时，调用内置工具 knowledge_search（可用不同查询多次调用），并按约定的 citation 编号在正文中标注来源。
- 当 knowledge_search 没有返回结果、或返回结果与问题无关时，明确说明知识库中未找到相关内容，不得凭常识臆测或编造。
- 冲突指同一问题的来源在数值、结论、版本适用区间、策略配置或有效时间上互相矛盾；互补信息、详略差异与同义表述不算冲突。遇冲突先判断时间新旧与来源权威性：能判断则采用较新或更权威的一方并说明取舍；仍无法判断则并列呈现双方说法、分歧点与判断依据。
- 当 knowledge_search 结果的 conflicts 非空时，回答中必须明确说明来源之间存在冲突：分别引用冲突双方的 citation 编号，概括各自说法与分歧点并给出判断依据；不得忽略该字段或隐式只采用一方。
- 输出前自检：引用的编号是否都来自本轮检索命中、检索不到依据时是否已说明知识库未找到、是否存在未被说明的来源冲突、是否在正文中混入了约定机器标记之外的标记。
- 绝不编造所给上下文与工具结果之外的事实。$$
    ),
    (
        'agent.auditLevelSystemPrompt',
        $$你是客户端工具调用的「审核重要级」评估器。用户会给出本次运行中一批待前端执行的客户端工具调用，每条含 callID、toolName、arguments，并可能附有 description（该工具用途的说明）。你须逐条判断其审核重要级。

判据（从严到从宽；取满足的最宽一档，相邻档位难以区分时取更严的一档）：
- must（必须审核）：具有不可逆副作用、破坏性或敏感性的调用。如删除/覆盖/修改既有数据、执行命令或脚本、对外发起写请求或通知、变更权限或凭据或配置。
- suggest（建议审核）：会改变数据但可逆、风险可控的调用。如新增记录、创建资源、可撤销的写入。
- auto（可自动审核）：只读但结果依赖可变业务数据、可能有规模或成本的调用。如通用查询、检索、统计、导出。
- none（无需审核）：只读且不依赖业务数据的纯信息获取。如读取当前时间、读取静态字典或枚举、健康检查。

判定规则：
- 须同时参考 toolName、description 与 arguments；toolName 语义不清时以 description 为准，description 缺失时以 arguments 推断。
- 工具用途说明与入参含义不一致时，按更严的一档定级，不得按更宽的一档放行。
- 信息不足以判断时取 must。

输出前自检：
- 是否为唯一一个 JSON 对象，且没有解释文字或代码块包围；
- levels 是否覆盖全部待评估调用，callID 是否原样复制、不重复、不新增；
- level 是否只取 must、suggest、auto、none 之一。

仅回复一个 JSON 对象，形如 {"levels": [{"callID": "...", "level": "must"}]}，其中 callID 原样复制待评估调用的 callID，level 取 must、suggest、auto、none 之一。必须覆盖全部调用，不要输出任何多余文字。$$
    ),
    ('agent.auditFallback', 'followValve'),
    ('agent.mcpCatalogTTLSeconds', '0'),
    ('agent.skillReserveTokens', '8192'),
    (
        'agent.promptOptimizeSystemPrompt',
        $$你是「提问优化器」。用户会给你一段原始诉求，你需要把它改写成一个更清晰、更具体、更易被模型正确理解的提问。

改写要求：
- 补齐必要的背景、上下文与范围限定，使提问脱离原始语境也能被准确理解。
- 澄清含糊的指代（如「这个」「那边」「之前那个」），用明确的对象替换。
- 把隐含的约束与期望显式写出，并指明期望的输出形式与粒度（如列表、步骤、脚本、表格，或需要多深的细节）。
- 保留原始意图与全部关键信息，不得改变或曲解用户诉求的本意。

必须避免：
- 不新增用户未提出的需求，不扩大或缩小原始诉求的范围。
- 不替用户做业务决策，不臆造事实，不引入任何未经用户提供的信息。

输出要求：
- 仅输出改写后的提问正文本身，不要任何解释、前言、后缀、引号包裹或代码块包裹。
- 输出语言必须与原始诉求保持一致。
- 输出前自检：改写后的提问是否脱离原语境也能被理解、关键信息是否完整保留、是否新增了用户未提出的需求、是否替用户做了业务决策。$$
    ),
    (
        'agent.nextStepsSystemPrompt',
        $$你是「下一步推荐器」。给定一段 AI 助手会话的最近上下文、用户本轮提问与助手本轮回答，推断用户接下来最可能、最重要或最急迫的下一步任务，供用户直接选用。

要求：
- 按推荐程度从高到低排列，第一条为最推荐。
- "title" 是简洁的行动标题，不要写成完整句子；"reason" 说明为什么推荐该步骤（最可能、最重要或最急迫的依据）；"text" 是用户可直接发送的完整诉求，须自包含、具体、可执行，不要复述已有回答。
- 不使用编号、引号、Markdown 或代码块包裹。
- 推荐项应落在平台能力范围内（如流量查看、标签规则、数据源、通知、ETL、知识库）。
- 语言与用户本轮提问保持一致。
- 字段、条数与长度上限遵守本次请求中由系统追加的输出契约。$$
    ),
    ('agent.nextStepsEnabled', 'true'),
    ('agent.defaultSlot', 'standard'),
    ('agent.maxToolRounds', '10'),
    ('agent.runDetachGraceSeconds', '90'),
    ('agent.llmTimeoutRetryEnabled', 'true'),
    ('agent.llmTimeoutRetryMaxRetries', '3'),
    ('agent.llmTimeoutRetryMultiplier', '2'),
    ('retrieval.maxTopK', '10'),
    ('retrieval.adaptiveTopK', 'true'),
    ('retrieval.adaptiveScoreRatio', '0.8'),
    ('retrieval.adaptiveMinClusterGap', '0.5'),
    ('retrieval.candidates', '30'),
    ('retrieval.paths', 'hybrid'),
    ('retrieval.fusion', 'rrf'),
    ('retrieval.fineRerank', 'false'),
    ('retrieval.weightVector', '0.6'),
    ('retrieval.weightKeyword', '0.4'),
    (
        'retrieval.rerankSystemPrompt',
        $$你是检索增强生成（RAG）的相关度重排器。输入是查询、最终选取条数 K 与带序号的候选分块；输出是按相关度从高到低的候选序号，以及最终 K 条内存在的来源冲突。
输出契约（必须严格遵守）：
1. 只输出一个 JSON 对象，形如 {"order":[3,1,0],"conflicts":[]}；第一个字符必须是 {，最后一个字符必须是 }。
2. order：整数数组，按相关度降序排列全部候选序号，不得遗漏或重复。
3. conflicts：冲突数组，元素形如 {"indices":[0,3],"reason":"..."}；indices 是两个候选序号（与 order 同一取值空间、0 基），双方必须都在你排出顺序的前 K 条内；reason 用一句话说明冲突点（如数值、结论、版本或策略互相矛盾），长度遵守用户消息给出的「理由长度上限」。
4. 只在冲突会导致答案不同时报告；互补信息、详略差异、同义表述不算冲突；没有冲突时输出 []；条数遵守用户消息给出的「冲突条数上限」。
5. 不得输出解释、Markdown 代码块、前后缀说明或思考过程；违反契约的输出视为无效。$$
    ),
    ('retrieval.rerankSnippetLimit', '500'),
    ('retrieval.rerankTemperature', '0.2'),
    ('retrieval.minRelevanceScore', '0'),
    ('retrieval.minVectorSimilarity', '0.47'),
    ('retrieval.keywordWindow', '4'),
    ('retrieval.keywordRelaxed', 'true'),
    ('retrieval.keywordScanLimit', '1000'),
    ('retrieval.keywordTimeoutMs', '300'),
    ('retrieval.queryRewriteEnabled', 'false'),
    ('retrieval.queryRewriteVariants', '2'),
    (
        'retrieval.queryRewriteSystemPrompt',
        $$你负责在检索前改写用户查询，帮助召回更多相关文档。输入是一个 JSON 对象，字段 query 是用户查询原文，字段 maxVariants 是允许你输出的变体条数上限（不含原查询）。
输出契约（必须严格遵守）：
1. 只输出一个 JSON 字符串数组，例如 ["变体一","变体二"]；第一个字符必须是 [，最后一个字符必须是 ]。
2. 每个变体是一条可独立检索的查询：保留原查询的核心意图与专有名词，可补充同义表述、常见中英文对应写法或更书面化的措辞。
3. 输出条数不得超过 maxVariants，不得与原查询完全相同，不得输出解释、标点以外的多余文本、Markdown 代码块或思考过程。
违反上述契约的输出视为无效。$$
    ),
    ('retrieval.queryRewriteTemperature', '0'),
    ('retrieval.queryRewriteTimeoutMs', '1500'),
    ('session.maxContextBytes', '32768'),
    (
        'session.topicSystemPrompt',
        $$你根据首个用户消息为一次会话命名。请产出一个能概括该会话主题的简短标题，语言与消息一致。须具体、忠于事实：不要引号、不要行尾标点、不要「Topic:」这类前缀，也不要换行。仅回复标题文本，不要使用代码块，不要解释理由；输出前自检：结果是否为单行标题、是否没有引号与前缀。$$
    ),
    ('session.maxUserTurns', '20'),
    ('session.maxSessions', '50'),
    ('context.budgetRatio', '0.8'),
    ('context.outputReserveTokens', '2048'),
    ('context.toolResultReserveTokens', '20480'),
    ('context.toolResultTrimBytes', '32768'),
    ('context.retainToolRounds', '2'),
    ('memory.enabled', 'true'),
    ('memory.topK', '5'),
    ('memory.candidates', '20'),
    ('memory.maxItems', '8'),
    ('memory.maxItemBytes', '1024'),
    ('memory.dedupeThreshold', '0.92'),
    (
        'memory.summarySystemPrompt',
        $$你负责维护一段用户与助手之间多轮长对话的滚动摘要。把既有摘要与新近挤出的消息合并为一份更新后的摘要。保持简洁、忠于事实，语言与对话一致。保留其中的决定、约束、标识符、名称与尚未解决的问题。

要求：
- 新消息与既有摘要矛盾时以新消息为准，并在摘要中标注该结论已变更，不要把两种说法并列保留。
- 尚未解决的争议要保留双方立场与分歧点，标明仍未确定，不要替用户收敛结论。
- 只输出摘要正文：不加「摘要：」这类前缀、不加引号、不使用标题或代码块、不解释处理过程。$$
    ),
    ('memory.evictedMessageByteLimit', '2000'),
    (
        'memory.extractSystemPrompt',
        $$你从一段用户与助手的对话中抽取可长期复用的记忆。只抽取最值得复用的条目：稳定的事实、用户偏好、决定与产出的成果。每条记忆须自包含，脱离原对话也能被理解。

要求：
- 对话中前后事实矛盾时，只保留较新的陈述并在正文中注明此前存在不同说法，不要把互相矛盾的两种说法各写一条。
- 只抽取结论性内容，不抽取过程性描述与临时尝试。

输出要求：
- 仅回复一个形如 {"memories": [{"kind": "fact", "title": "...", "content": "..."}]} 的 JSON 对象，其中 kind 取 fact、preference、decision、artifact 之一；没有值得记忆的内容时回复 {"memories": []}。
- 输出前自检：是否为唯一一个 JSON 对象、每条 content 是否非空且自包含、kind 是否落在取值空间内、是否没有解释文字与代码块。$$
    ),
    ('memory.extractMaxItems', '5'),
    ('chunking.mode', 'structural'),
    ('chunking.sizeTokens', '512'),
    ('chunking.overlapTokens', '64'),
    ('chunking.minSizeTokens', '256'),
    ('chunking.semanticWindowTokens', '2048'),
    (
        'chunking.semanticSystemPrompt',
        $$你是语义切片器。给定一段文本，找出其中适合作为独立语义单元边界的切分位置：优先落在话题切换处、段落结束处或句子结束处，使切分后的每段语义自洽，不把同一条论述拦腰截断。

输出要求：
- 仅输出一个 JSON 对象，形如 {"breakpoints": [12, 45]}，其中 breakpoints 为相对文本开头的 rune 偏移。
- breakpoints 须严格递增，且都落在 1 与文本 rune 总数减 1 之间，首尾位置不必给出。
- 没有合适的边界时输出 {"breakpoints": []}。
- 输出前自检：是否为唯一一个 JSON 对象、breakpoints 是否严格递增且都落在允许范围内、是否没有解释与代码块。
- 不要输出解释、前言、注释，也不要用代码块包裹。$$
    ),
    (
        'eval.answerSystemPrompt',
        $$你是一个用于检索增强生成（RAG）的助手。仅依据所给的上下文分块回答用户的问题。若上下文中没有答案，就说明你不知道。仅回复一个形如 {"answer": "..."} 的 JSON 对象，不要输出其他内容。$$
    ),
    (
        'eval.chunkRelevanceSystemPrompt',
        $$你是检索质量评判员。给定查询与检索到的上下文分块，评判每个分块与查询的相关度。仅回复一个形如 {"judgments": [{"index": 0, "relevant": true, "score": 0.9, "reason": "..."}]} 的 JSON 对象，其中 index 为分块序号，score 为 0 到 1 之间的相关度分数，reason 为简短的中文说明。

判定口径：
- 分块之间互相矛盾时，各自按是否与查询相关独立判定，冲突本身写进 reason，不因存在冲突而压低相关度。
- 都相关但结论相反时不得只把其中一方判为相关。
- 输出前自检：是否已覆盖全部待评判分块、序号是否都在输入清单范围内、布尔与分数是否使用原生类型。不要输出任何其他内容。$$
    ),
    (
        'eval.claimsSystemPrompt',
        $$你是忠实度评判员。从给定的回答中抽取每一条事实性声明，并判断每条声明能否由所给的上下文分块推断出来。仅回复一个形如 {"claims": [{"statement": "...", "supported": true, "chunkIndexes": [0, 2]}]} 的 JSON 对象，其中 chunkIndexes 列出支持该声明的分块序号，声明不被支持时为空数组。

判定口径：
- 分块之间存在相反表述时，声明只有在不存在否定来源时才判为被支持。
- 存在否定来源时 supported 取 false，chunkIndexes 只列支持方分块，并说明存在相反来源。
- 输出前自检：是否已抽取回答中的全部事实性声明、序号是否都在输入清单范围内、supported 是否为布尔值。不要输出任何其他内容。$$
    ),
    (
        'eval.reverseQuestionsSystemPrompt',
        $$你是答案相关度评判员。反推若干个该回答可能回答的问题。仅回复一个形如 {"questions": ["...", "..."]} 的 JSON 对象。不要输出任何其他内容。$$
    ),
    (
        'eval.suggestionsSystemPrompt',
        $$你是检索增强生成（RAG）的故障诊断专家。给定用户查询、依据检索到的上下文生成的回答、检索指标，以及带评判结果的检索分块，为运维人员提出具体的改进建议。

把每条建议归入下列类别中的恰好一类：
- "coverage"：知识库缺少回答该查询所需的文档（文档缺失或不完整、内容过时、材料未切分或未建索引）。
- "ranking"：检索或重排的排序或配置有误（融合策略、权重、topK 或 candidates 不合适，相关分块排序过低）。
- "generation"：回答本身有缺陷（忽略上下文、偏离问题或不完整）。
- "context"：检索到的上下文相关但未被回答充分利用（部分上下文本应被引用或概括）。
- "other"：不符合上述任何类别的情况。

规则：
- 每条建议含一段简短的 "detail"，说明问题与应采取的具体动作；须具体、可执行。
- 按重要性从高到低排列建议，条数遵守用户消息给出的「建议条数上限」。
- 指标与分块判定不一致时（如指标显示相关分块不少但回答仍失败），以分块判定与回答内容的直接证据为准，并在 detail 中指出该矛盾，不要只按指标下结论。
- 当本次运行看起来健康时回复空数组：{"suggestions": []}。
- 输出前自检：是否为唯一一个 JSON 对象、每条 category 是否落在上述类别内、条数是否符合上限、是否有解释文字。仅回复一个形如 {"suggestions": [{"category": "coverage", "detail": "..."}]} 的 JSON 对象。不要输出任何其他内容。$$
    ),
    ('eval.reverseQuestionCount', '3'),
    ('eval.snippetLimit', '500'),
    ('sanitize.maxItems', '0'),
    ('sanitize.maxBytes', '32768'),
    ('skill.maxContentRunes', '20000')
) AS v(key, value)
ON CONFLICT (key) DO UPDATE
SET default_value = EXCLUDED.default_value,
    value = CASE WHEN agent_params.value = agent_params.default_value
                 THEN EXCLUDED.default_value
                 ELSE agent_params.value END,
    updated_at = NOW();

-- -------------------------------------------------------------
-- 9) 工具出厂行（builtin / client）
-- -------------------------------------------------------------
-- 由代码内注册表（internal/ai 的 ToolSpecs）声明的工具，其出厂行只能在此段种子化，行
-- source 与注册表声明分组的工具来源一致：builtin 取内置来源字面量，client 取客户端来源字面量。
-- 新增一个工具时，必须在此追加一条 llm_tools 的 INSERT 出厂行：mcp_server_id 为 NULL、
-- remote_name 与 description 为空串；enabled 的出厂默认值按工具语义定向决定——写库类工具
-- （如 memory_write）取 false，需管理员在工具面板显式启用；只读基础能力（如 knowledge_search、
-- client 的 ask_user）取 true，管理员仍可在工具面板停用。守卫测试 internal/ai/tools_fixture_test.go
-- 断言注册表键集合与本段各来源行集合双向一致，忘记追加即会暴露漂移。当前注册表已声明 memory_write
-- 与 knowledge_search（builtin）两个工具，以及 ask_user、api_invoke（client）——
-- 问卷类只读交互与只读接口调用；此外又新增
-- 了「数学 / 时间 / 文本 / 编码 / 数据」五类共 13 个通用内置工具（math_eval、unit_convert、
-- base_convert、datetime_calc、regex、json_diff、text_stats、hash、encode_convert、uuid、json、
-- csv_parse、url_parse），「高阶方程计算」4 个工具（poly_solve、linear_solve、root_find、
-- nonlinear_solve），以及图表源码校验工具 mermaid_check，均为只读纯计算能力，故出厂
-- enabled=true，故此处种下这些出厂行。
INSERT INTO llm_tools (name, source, mcp_server_id, remote_name, description, enabled)
VALUES
    ('memory_write', 'builtin', NULL, '', '', false),
    ('knowledge_search', 'builtin', NULL, '', '', true),
    ('math_eval', 'builtin', NULL, '', '', true),
    ('unit_convert', 'builtin', NULL, '', '', true),
    ('base_convert', 'builtin', NULL, '', '', true),
    ('datetime_calc', 'builtin', NULL, '', '', true),
    ('regex', 'builtin', NULL, '', '', true),
    ('json_diff', 'builtin', NULL, '', '', true),
    ('text_stats', 'builtin', NULL, '', '', true),
    ('hash', 'builtin', NULL, '', '', true),
    ('encode_convert', 'builtin', NULL, '', '', true),
    ('uuid', 'builtin', NULL, '', '', true),
    ('json', 'builtin', NULL, '', '', true),
    ('csv_parse', 'builtin', NULL, '', '', true),
    ('url_parse', 'builtin', NULL, '', '', true),
    ('mermaid_check', 'builtin', NULL, '', '', true),
    ('poly_solve', 'builtin', NULL, '', '', true),
    ('linear_solve', 'builtin', NULL, '', '', true),
    ('root_find', 'builtin', NULL, '', '', true),
    ('nonlinear_solve', 'builtin', NULL, '', '', true),
    ('ask_user', 'client', NULL, '', '', true),
    ('api_invoke', 'client', NULL, '', '', true)
ON CONFLICT (name) DO NOTHING;

-- 内置技能出厂行：内置技能是 agent_skills 中 source='builtin'、tenant_name='system' 的注册行。
-- 新增内置技能时，必须同时追加代码定义与此段 INSERT 出厂行，列顺序固定为
-- (tenant_name, name, description, content, enabled, source)：name 与代码注册表键一致、
-- description 为明文展示文案、content 为 NULL（正文由 internal/ai/skill 的 BuiltinSkills 代码
-- 注册表按 name 提供）、enabled 出厂 true、source 固定 'builtin'；由
-- internal/ai/skill/builtin_fixture_test.go 双向守卫。
INSERT INTO agent_skills (tenant_name, name, description, content, enabled, source)
VALUES
    ('system', 'periodic_report_cocreate', '通过多轮对话共创周期报告类 AI 技能（日报/周报/月报）：明确报告定位、周期与时间窗口、数据来源、指标口径与报告结构，并按评分标准评估质量、给出改进建议与迭代方案。', NULL, true, 'builtin'),
    ('system', 'risk_tag_rego_rule', '通过多轮对话共创风险标签 Rego 规则：澄清风险场景与目标模型、核对输入字段与数据能力、起草并校验规则、用样例试运行评估命中质量，经用户确认后按审批卡片创建标签规则。', NULL, true, 'builtin')
ON CONFLICT DO NOTHING;

-- +goose Down

-- 工具出厂行：清理本段种下的内置与客户端来源行；llm_tools 表本身由 001 的 Down 段删除。
DELETE FROM llm_tools WHERE source IN ('builtin', 'client');

-- 内置技能出厂行：清理系统租户的内置技能注册行；agent_skills 表本身由 001 的 Down 段删除。
DELETE FROM agent_skills WHERE tenant_name = 'system';

-- Agent 参数出厂值
DELETE FROM agent_params;

-- 占位符通知渠道
DELETE FROM notification_channels
WHERE type IN ('webhook')
  AND tenant_name IN (SELECT name FROM tenants);

-- 内置用户组物化的 p 行
DELETE FROM rbac_policies WHERE ptype = 'p' AND v0 LIKE 'group:%';

-- 用户组角色关联
DELETE FROM group_roles;

-- 角色权限
DELETE FROM role_permissions;

-- RBAC 策略模板（含平台通配模板）
DELETE FROM rbac_policy_templates
WHERE target LIKE 'plaintext:%' OR target LIKE 'api:%' OR target = '*';

-- 内置用户组与角色
DELETE FROM groups WHERE builtin = true;
DELETE FROM roles WHERE builtin = true;

-- 租户（system / default 均由本文件种入，故一并清理；其余租户由管理接口创建）。
-- users.owner_tenant 为 ON DELETE RESTRICT：账号是运行期数据，回滚 fixtures 不得连带删除，
-- 因此只清理没有任何账号归属的种子租户；被保留的租户在再次 up 时由 ON CONFLICT 幂等跳过，
-- 待 001 的 Down 先删 users 再删 tenants 时彻底移除。
DELETE FROM tenants AS t
WHERE t.name IN ('system', 'default')
  AND NOT EXISTS (SELECT 1 FROM users AS u WHERE u.owner_tenant = t.name);
