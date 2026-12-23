// perms.ts
// 前端权限点清单：与后端 rbac_policy_templates 的登记值逐条对应，是前端声明权限点的
// 单一事实来源。导航可见性、列表页写操作入口等一律引用本清单，不得在组件里就地书写
// 权限点字面量——否则接口路径调整时会出现「导航已按新路径声明、页面仍按旧路径判定」
// 的静默失配。
//
// object 形如 web:/api/v1/admin/user/list；action 为 HTTP 方法，接口层统一 POST，
// 仅重连订阅（events）为 GET；流式回放（render）同样走 POST 以便携带统一分页参数。
// 取值规范见后端 internal/pkg/base/consts.go。

// NavPerm 单个权限点：obj 为资源路径，act 为动作（HTTP 方法）。
export interface NavPerm {
  obj: string;
  act: string;
}

// POST_ACTION / GET_ACTION 接口层动作取值；与后端登记的动作字符串保持一致。
const POST_ACTION: string = "POST";
const GET_ACTION: string = "GET";

// web 构造一个管理端 Web 接口权限点。
const web = (path: string, act: string = POST_ACTION): NavPerm => ({
  obj: `web:/api/v1${path}`,
  act,
});

// Perm 按业务域分组的权限点清单。
export const Perm = {
  admin: {
    // 账号治理
    user: {
      list: web("/admin/user/list"),
      create: web("/admin/user/create"),
      detail: web("/admin/user/:unionID/get"),
      update: web("/admin/user/:unionID/update"),
      resetPassword: web("/admin/user/:unionID/password/reset"),
      resetFrontendConfig: web("/admin/user/:unionID/frontend-config/reset"),
      activate: web("/admin/user/activate"),
      deactivate: web("/admin/user/deactivate"),
      joinGroup: web("/admin/user/:unionID/join-group"),
      leaveGroup: web("/admin/user/:unionID/leave-group"),
    },
    // 用户组
    group: {
      list: web("/admin/group/list"),
      create: web("/admin/group/create"),
      detail: web("/admin/group/:name/get"),
      update: web("/admin/group/:name/update"),
      remove: web("/admin/group/delete"),
      roleAdd: web("/admin/group/:name/role/add"),
      roleRemove: web("/admin/group/:name/role/remove"),
    },
    // 角色（仅写入期生成用户组 p 行，不参与运行时鉴权）
    role: {
      list: web("/admin/role/list"),
      create: web("/admin/role/create"),
      detail: web("/admin/role/:name/get"),
      update: web("/admin/role/:name/update"),
      remove: web("/admin/role/delete"),
      permissionAdd: web("/admin/role/:name/permission/add"),
      permissionRemove: web("/admin/role/:name/permission/remove"),
    },
    // 权限模板目录（角色组合权限点的候选来源）
    template: {
      list: web("/admin/rbac-policy-template/list"),
    },
    // 租户（平台级资源，租户不可见）
    tenant: {
      list: web("/admin/tenant/list"),
      create: web("/admin/tenant/create"),
      detail: web("/admin/tenant/:name/get"),
      update: web("/admin/tenant/:name/update"),
      status: web("/admin/tenant/:name/status"),
      remove: web("/admin/tenant/delete"),
    },
    // 租户邀请（把已有账号拉进本租户的用户组，属账号治理）
    invitation: {
      list: web("/admin/invitation/list"),
      create: web("/admin/invitation/create"),
      revoke: web("/admin/invitation/:id/revoke"),
    },
    // 采集器（平台级资源）
    capturer: {
      list: web("/admin/capturer/list"),
      create: web("/admin/capturer/create"),
      detail: web("/admin/capturer/:id/get"),
      update: web("/admin/capturer/:id/update"),
      remove: web("/admin/capturer/delete"),
      statusList: web("/admin/capturer/status/list"),
    },
    // 平台状态
    service: {
      list: web("/admin/service/list"),
    },
    deps: {
      list: web("/admin/deps/list"),
    },
    // 配置变更总线监控面板：通道状态 / 变更事件时间线 / 手动全量重同步
    configSync: {
      list: web("/admin/configsync/channel/list"),
      events: web("/admin/configsync/event/list"),
      resync: web("/admin/configsync/resync"),
    },
    // 指标序列（系统管理下的指标浏览器）：指标清单 / 概览 / 时间序列（只读）
    metrics: {
      names: web("/admin/metrics/names"),
      summary: web("/admin/metrics/summary"),
      timeseries: web("/admin/metrics/timeseries"),
    },
    // LLM 配置（平台级资源）
    llm: {
      modelList: web("/admin/llm/model/list"),
      modelCreate: web("/admin/llm/model/create"),
      modelDetail: web("/admin/llm/model/:id/get"),
      modelUpdate: web("/admin/llm/model/:id/update"),
      modelRemove: web("/admin/llm/model/delete"),
      modelTest: web("/admin/llm/model/test"),
      bindingList: web("/admin/llm/binding/list"),
      bindingSet: web("/admin/llm/binding/:slot/set"),
      bindingUnbind: web("/admin/llm/binding/:slot/unbind"),
      paramList: web("/admin/llm/param/list"),
      paramSet: web("/admin/llm/param/set"),
      paramReset: web("/admin/llm/param/reset"),
      mcpList: web("/admin/llm/mcp/list"),
      mcpCreate: web("/admin/llm/mcp/create"),
      mcpDetail: web("/admin/llm/mcp/:id/get"),
      mcpUpdate: web("/admin/llm/mcp/:id/update"),
      mcpRemove: web("/admin/llm/mcp/delete"),
      mcpTest: web("/admin/llm/mcp/test"),
      mcpSync: web("/admin/llm/mcp/:id/sync"),
      toolList: web("/admin/llm/tool/list"),
      toolSetEnabled: web("/admin/llm/tool/set-enabled"),
      toolRemove: web("/admin/llm/tool/delete"),
      toolBlacklistSet: web("/admin/llm/tool/:id/blacklist/set"),
    },
  },
  // 标签事件：标签规则 / 样例 / 告警规则 / 事件记录
  tag: {
    rule: {
      list: web("/tag-event/tag-rule/list"),
      create: web("/tag-event/tag-rule/create"),
      detail: web("/tag-event/tag-rule/:id/get"),
      update: web("/tag-event/tag-rule/:id/update"),
      remove: web("/tag-event/tag-rule/delete"),
      enable: web("/tag-event/tag-rule/enable"),
      disable: web("/tag-event/tag-rule/disable"),
      validate: web("/tag-event/tag-rule/validate"),
      singleDryRun: web("/tag-event/tag-rule/single/dry-run"),
      groupDryRun: web("/tag-event/tag-rule/group/dry-run"),
      versionList: web("/tag-event/tag-rule/:id/version/list"),
      versionRollback: web("/tag-event/tag-rule/:id/version/:version/rollback"),
    },
    ruleSample: {
      list: web("/tag-event/tag-rule-sample/list"),
      create: web("/tag-event/tag-rule-sample/create"),
      detail: web("/tag-event/tag-rule-sample/:id/get"),
      update: web("/tag-event/tag-rule-sample/:id/update"),
      remove: web("/tag-event/tag-rule-sample/delete"),
    },
    eventRule: {
      list: web("/tag-event/tag-event-rule/list"),
      create: web("/tag-event/tag-event-rule/create"),
      detail: web("/tag-event/tag-event-rule/:id/get"),
      update: web("/tag-event/tag-event-rule/:id/update"),
      remove: web("/tag-event/tag-event-rule/delete"),
      enable: web("/tag-event/tag-event-rule/enable"),
      disable: web("/tag-event/tag-event-rule/disable"),
      validate: web("/tag-event/tag-event-rule/validate"),
      dryRun: web("/tag-event/tag-event-rule/dry-run"),
      versionList: web("/tag-event/tag-event-rule/:id/version/list"),
      versionRollback: web("/tag-event/tag-event-rule/:id/version/:version/rollback"),
    },
    record: {
      list: web("/tag-event/record/list"),
      detail: web("/tag-event/record/:id/get"),
      close: web("/tag-event/record/close"),
      hitRecords: web("/tag-event/record/hit/records"),
    },
  },
  // 反馈闭环：识别指标目录 / 窗口快照与识别反馈。
  // 路径与后端 views/feedbackloop 的登记值逐条对应，租户范围由后端按请求租户裁决。
  feedbackLoop: {
    // 识别指标：目录口径（L1 → L3 分层、公式、样本门槛）与 L2 / L3 窗口快照（只读）
    metrics: {
      catalog: web("/feedback-loop/metrics/catalog"),
      rollups: web("/feedback-loop/metrics/rollups/list"),
    },
    feedback: {
      list: web("/feedback-loop/feedback/list"),
      create: web("/feedback-loop/feedback/create"),
    },
  },
  // 原始流量审计
  traffic: {
    ipv4Tcp: {
      list: web("/traffic/ipv4-tcp/list"),
      detail: web("/traffic/ipv4-tcp/detail"),
    },
    ipv6Tcp: {
      list: web("/traffic/ipv6-tcp/list"),
      detail: web("/traffic/ipv6-tcp/detail"),
    },
    httpTransport: {
      list: web("/traffic/http-transport/list"),
      detail: web("/traffic/http-transport/detail"),
      stackList: web("/traffic/http-transport/stack/list"),
    },
    // 明文 HTTP/2（h2c）流量：只读列表与行详情（无网络堆栈下钻接口）
    http2Transport: {
      list: web("/traffic/http2-transport/list"),
      detail: web("/traffic/http2-transport/detail"),
    },
    // API 聚合：API 元信息列表、标签统计、页面汇总与 API 树懒加载（均为只读）
    apiAggregation: {
      metaList: web("/traffic/api-meta/list"),
      tagStats: web("/traffic/api-meta/tag-stats"),
      summary: web("/traffic/api-meta/summary"),
      treeChildren: web("/traffic/api-tree/children"),
    },
    // 通用维度聚合：维度列表与维度汇总（只读，指纹及其它维度页复用）
    dimension: {
      list: web("/traffic/dimension/list"),
      summary: web("/traffic/dimension/summary"),
    },
    // 设备指纹：单签名标签统计（只读）
    fingerprint: {
      stats: web("/traffic/fingerprint/tag-stats"),
    },
  },
  // 通知管理
  notification: {
    channel: {
      types: web("/notification/channel/types"),
      list: web("/notification/channel/list"),
      create: web("/notification/channel/create"),
      detail: web("/notification/channel/:id/get"),
      update: web("/notification/channel/:id/update"),
      remove: web("/notification/channel/delete"),
      enable: web("/notification/channel/enable"),
      disable: web("/notification/channel/disable"),
    },
    target: {
      list: web("/notification/target/list"),
      create: web("/notification/target/create"),
      detail: web("/notification/target/:id/get"),
      update: web("/notification/target/:id/update"),
      testSend: web("/notification/target/:id/test-send"),
      send: web("/notification/target/:id/send"),
      remove: web("/notification/target/delete"),
      enable: web("/notification/target/enable"),
      disable: web("/notification/target/disable"),
    },
    group: {
      list: web("/notification/group/list"),
      create: web("/notification/group/create"),
      detail: web("/notification/group/:id/get"),
      update: web("/notification/group/:id/update"),
      setDefault: web("/notification/group/:id/set-default"),
      remove: web("/notification/group/delete"),
    },
    template: {
      list: web("/notification/template/list"),
      eventsMeta: web("/notification/template/events/meta"),
      create: web("/notification/template/create"),
      update: web("/notification/template/update"),
      restoreDefault: web("/notification/template/restore-default"),
      renderTest: web("/notification/template/render-test"),
      validate: web("/notification/template/validate"),
      dryRun: web("/notification/template/dry-run"),
    },
    record: {
      list: web("/notification/record/list"),
      detail: web("/notification/record/:id/get"),
    },
  },
  // 第三方数据源
  datasource: {
    types: web("/datasource/types"),
    list: web("/datasource/list"),
    create: web("/datasource/create"),
    test: web("/datasource/test"),
    introspect: web("/datasource/introspect"),
    detail: web("/datasource/:id/get"),
    update: web("/datasource/:id/update"),
    remove: web("/datasource/delete"),
    enable: web("/datasource/enable"),
    disable: web("/datasource/disable"),
  },
  // AI 助手
  ai: {
    status: web("/ai/status"),
    doc: {
      list: web("/ai/doc/list"),
      create: web("/ai/doc/create"),
      detail: web("/ai/doc/:id/get"),
      update: web("/ai/doc/:id/update"),
      remove: web("/ai/doc/delete"),
      reindex: web("/ai/doc/:id/reindex"),
      upload: web("/ai/doc/upload"),
      download: web("/ai/doc/:id/download"),
      chunks: web("/ai/doc/:id/chunks"),
      // 系统知识库（只读共享）：租户报告读者仅持有该组权限，故知识库入口按「任一命中」声明
      systemList: web("/ai/doc/system/list"),
      systemDetail: web("/ai/doc/system/:id/get"),
      systemChunks: web("/ai/doc/system/:id/chunks"),
    },
    session: {
      list: web("/ai/session/list"),
      create: web("/ai/session/create"),
      detail: web("/ai/session/:id/get"),
      rename: web("/ai/session/:id/rename"),
      removeMany: web("/ai/session/delete"),
      questions: web("/ai/session/:id/questions"),
    },
    agent: {
      chat: web("/ai/agent/:sessionID/chat"),
      stream: web("/ai/agent/:sessionID/stream"),
      render: web("/ai/agent/:sessionID/render"),
      events: web("/ai/agent/:sessionID/events", GET_ACTION),
      abort: web("/ai/agent/:sessionID/abort"),
    },
    memory: {
      list: web("/ai/memory/list"),
      detail: web("/ai/memory/:id/get"),
      remove: web("/ai/memory/delete"),
      status: web("/ai/memory/:id/status"),
    },
    skill: {
      list: web("/ai/skill/list"),
      options: web("/ai/skill/options"),
      create: web("/ai/skill/create"),
      detail: web("/ai/skill/:id/get"),
      update: web("/ai/skill/:id/update"),
      remove: web("/ai/skill/delete"),
      status: web("/ai/skill/:id/status"),
    },
    periodicReport: {
      planList: web("/ai/periodic-report/plan/list"),
      planCreate: web("/ai/periodic-report/plan/create"),
      planUpdate: web("/ai/periodic-report/plan/:id/update"),
      planToggle: web("/ai/periodic-report/plan/:id/toggle"),
      planRun: web("/ai/periodic-report/plan/:id/run"),
      planRemove: web("/ai/periodic-report/plan/:id/delete"),
      runList: web("/ai/periodic-report/run/list"),
      runDetail: web("/ai/periodic-report/run/:id/get"),
      runRemove: web("/ai/periodic-report/run/:id/delete"),
      feedList: web("/ai/periodic-report/feed/list"),
      watchList: web("/ai/periodic-report/watch/list"),
      watchSet: web("/ai/periodic-report/watch/set"),
      skillOptions: web("/ai/periodic-report/skill/options"),
    },
    prompt: {
      optimize: web("/ai/prompt/optimize"),
    },
    retrieval: {
      dryRun: web("/ai/retrieval/dry-run"),
      options: web("/ai/retrieval/options"),
    },
  },
  // 数据处理（全局资源，仅平台角色持有）
  etl: {
    inspector: {
      serverList: web("/etl/inspector/server/list"),
      schedulerList: web("/etl/inspector/scheduler/list"),
      queueList: web("/etl/inspector/queue/list"),
      queuePause: web("/etl/inspector/queue/:name/pause"),
      queueUnpause: web("/etl/inspector/queue/:name/unpause"),
      queueDailyStatList: web("/etl/inspector/queue/daily-stat/list"),
      taskList: web("/etl/inspector/task/list"),
      taskStateRemove: web("/etl/inspector/task/state/delete"),
      taskStateArchive: web("/etl/inspector/task/state/archive"),
      taskStateRun: web("/etl/inspector/task/state/run"),
      taskRemove: web("/etl/inspector/task/:id/delete"),
      taskArchive: web("/etl/inspector/task/:id/archive"),
      taskRun: web("/etl/inspector/task/:id/run"),
      taskCancelProcessing: web("/etl/inspector/task/:id/cancel-processing"),
    },
    scheduler: {
      create: web("/etl/scheduler/task/create"),
      update: web("/etl/scheduler/task/update"),
      toggle: web("/etl/scheduler/task/toggle"),
      remove: web("/etl/scheduler/task/delete"),
      run: web("/etl/scheduler/task/run"),
    },
  },
};
