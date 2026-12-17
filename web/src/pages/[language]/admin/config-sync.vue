<template>
  <main-layout current-nav="admin">
    <template #body>
      <!-- 无读权限：直接通过 URL 进入时只展示说明，既不渲染任何会触发请求的控件
           （刷新控件 / 通道表 / 重同步入口），也不发起通道列表请求 -->
      <v-card v-if="!canList" flat>
        <div class="pa-4">
          <v-alert
            type="info"
            variant="tonal"
            :title="$t('model.hotSync.notice.noListPermissionTitle')"
            :text="$t('model.hotSync.notice.noListPermission')"
          />
        </div>
      </v-card>
      <v-card v-else flat>
        <!-- 概览区：顶部操作行（全部事件 + 统一刷新控件）与四个中性指标块；
             指标块与通道表同处一张卡片，靠分隔线分层，不叠加第二张卡片 -->
        <div class="pa-4 d-flex flex-column ga-3">
          <div class="d-flex flex-wrap align-center ga-2">
            <span class="zk-label-caps">{{ $t("model.hotSync.summary.title") }}</span>
            <v-spacer />
            <v-btn
              v-if="canListEvents"
              variant="text"
              prepend-icon="mdi-timeline-clock-outline"
              @click="openEvents('')"
            >
              {{ $t("model.hotSync.action.viewEvents") }}
            </v-btn>
            <refresh-control
              v-model:interval="refreshInterval"
              :loading="refreshing"
              @refresh="refreshAll(true)"
              @auto-refresh="refreshAll()"
            />
          </div>
          <div class="d-flex ga-3">
            <div
              v-for="metric in metrics"
              :key="metric.key"
              class="zk-panel--subtle pa-3 d-flex flex-column ga-1 metric-block"
            >
              <div class="d-flex align-center ga-2">
                <v-icon :icon="metric.icon" size="x-small" />
                <span class="zk-label-caps">{{ metric.label }}</span>
              </div>
              <span class="text-h6">{{ metric.value }}</span>
            </div>
          </div>
        </div>
        <v-divider />

        <!-- 通道表：一行一个配置域，行点击带入该 scope 打开变更事件时间线 -->
        <div class="pa-4 d-flex flex-column ga-2">
          <span class="zk-section-title">{{ $t("model.hotSync.channel.title") }}</span>
          <v-data-table
            :headers="channelHeaders"
            :items="channels"
            :no-data-text="$t('model.hotSync.channel.empty')"
            item-value="scope"
            hover
            @click:row="onChannelRowClick"
          >
            <template #[`item.scope`]="{ item }">
              <span>{{ scopeLabel(item.scope) }}</span>
            </template>
            <template #[`item.roles`]="{ item }">
              <span>{{ roleTextOf(item) }}</span>
            </template>
            <template #[`item.lastEventAt`]="{ item }">
              <span>{{ formatTime(item.lastEventAt) }}</span>
            </template>
            <template #[`item.lastResyncAt`]="{ item }">
              <span>{{ formatTime(item.lastResyncAt) }}</span>
            </template>
            <template #[`item.maxLag`]="{ item }">
              <span class="font-mono">{{ item.maxLag }}</span>
            </template>
            <template #[`item.instances`]="{ item }">
              <span class="font-mono">
                {{ item.laggingInstances }} / {{ item.degradedInstances }}
              </span>
            </template>
            <template #[`item.status`]="{ item }">
              <v-chip :color="statusColor(item)">
                <template #prepend>
                  <v-icon :icon="statusIcon(item)" size="x-small" />
                </template>
                {{ $t(`model.hotSync.option.status.${statusOf(item)}`) }}
              </v-chip>
            </template>
            <template #[`item.actions`]="{ item }">
              <v-btn
                icon="mdi-sync"
                variant="text"
                color="primary"
                :title="$t('model.hotSync.action.resync')"
                :aria-label="$t('model.hotSync.action.resync')"
                @click.stop="openResync(item)"
              />
            </template>
          </v-data-table>
        </div>
        <v-divider />

        <!-- 实例 × 通道矩阵：行=实例、列=配置域，单元格只呈现 appliedRev 与状态图标，
             与上方通道表不重复统计口径（通道表按通道聚合，矩阵按实例铺开） -->
        <div class="pa-4 d-flex flex-column ga-2">
          <span class="zk-section-title">{{ $t("model.hotSync.matrix.title") }}</span>
          <v-empty-state
            v-if="matrixRows.length === 0"
            icon="mdi-lan-disconnect"
            :title="$t('model.hotSync.matrix.empty')"
          />
          <v-table v-else density="compact">
            <thead>
              <tr>
                <th class="text-start zk-label-caps">{{ $t("model.hotSync.field.instance") }}</th>
                <th class="text-start zk-label-caps">{{ $t("model.hotSync.field.role") }}</th>
                <th
                  v-for="(channel, index) in channels"
                  :key="index"
                  class="text-start zk-label-caps"
                >
                  {{ scopeLabel(channel.scope) }}
                </th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in matrixRows" :key="row.instance">
                <td class="font-mono">{{ row.instance }}</td>
                <td>{{ row.role || INVALID_PLACEHOLDER }}</td>
                <td v-for="(cell, index) in row.cells" :key="index">
                  <div v-if="cell" class="d-flex align-center ga-1">
                    <span class="font-mono">{{ cell.appliedRev }}</span>
                    <v-tooltip :text="$t(`model.hotSync.option.cell.${cell.state}`)" location="top">
                      <template #activator="{ props: activatorProps }">
                        <v-icon
                          v-bind="activatorProps"
                          :icon="CELL_ICONS[cell.state]"
                          :color="CELL_COLORS[cell.state]"
                          size="x-small"
                          :aria-label="$t(`model.hotSync.option.cell.${cell.state}`)"
                        />
                      </template>
                    </v-tooltip>
                  </div>
                  <span v-else class="zk-hint">{{ INVALID_PLACEHOLDER }}</span>
                </td>
              </tr>
            </tbody>
          </v-table>
        </div>
      </v-card>

      <!-- 变更事件时间线：由通道行点击（带入该 scope）或顶部「全部变更事件」打开；
           无事件读权限时不渲染，避免对话框打开即发起无权请求 -->
      <app-dialog
        v-if="canListEvents"
        v-model="eventsOpen"
        :title="$t('model.hotSync.event.title')"
        icon="mdi-timeline-clock-outline"
        size="lg"
      >
        <div class="d-flex flex-column ga-3">
          <v-row density="compact">
            <v-col cols="12" sm="6" md="4">
              <v-select
                v-model="eventsScope"
                :items="scopeOptions"
                :label="$t('model.hotSync.field.scope')"
                @update:model-value="onScopeChange"
              />
            </v-col>
            <!-- 租户筛选：留空表示不限（平台级事件只在未指定租户时出现）；
                 输入值在失焦 / 回车 / 清空时才应用到查询，避免逐字符发起分页请求 -->
            <v-col cols="12" sm="6" md="4">
              <v-text-field
                v-model="eventsTenantInput"
                :label="$t('model.hotSync.event.tenantFilter')"
                clearable
                @change="applyTenantFilter"
                @click:clear="onTenantClear"
              />
            </v-col>
          </v-row>
          <v-data-table-server
            v-model:page="eventsPage"
            :headers="eventHeaders"
            :items="events"
            :items-length="eventsTotal"
            :items-per-page="EVENT_PAGE_SIZE"
            :items-per-page-options="EVENT_PAGE_SIZE_OPTIONS"
            :loading="eventsLoading"
            :no-data-text="$t('model.hotSync.event.empty')"
            item-value="id"
          >
            <template #[`item.occurredAt`]="{ item }">
              <span>{{ formatTime(item.occurredAt) }}</span>
            </template>
            <template #[`item.scope`]="{ item }">
              <span>{{ scopeLabel(item.scope) }}</span>
            </template>
            <template #[`item.tenant`]="{ item }">
              <span>{{ item.tenant || $t("model.hotSync.event.platformTenant") }}</span>
            </template>
            <template #[`item.changeKey`]="{ item }">
              <span class="font-mono">{{
                item.changeKey || $t("model.hotSync.event.fullKey")
              }}</span>
            </template>
            <template #[`item.source`]="{ item }">
              <span class="font-mono">{{ item.source }}</span>
            </template>
            <template #[`item.revision`]="{ item }">
              <span class="font-mono">{{ item.revision }}</span>
            </template>
          </v-data-table-server>
        </div>
      </app-dialog>

      <!-- 手动全量重同步二次确认：确认后发布信号并刷新通道列表 -->
      <confirm-dialog
        ref="confirmDialogRef"
        :title="$t('model.hotSync.action.resync')"
        prepend-icon="mdi-sync-alert"
        @confirm="resyncAction"
      >
        <template #body>
          <confirm-alert
            :action="$t('model.hotSync.action.resync')"
            :text="$t('model.hotSync.notice.resyncConfirm', { scope: resyncScopeLabel })"
          />
        </template>
      </confirm-dialog>
    </template>
  </main-layout>
</template>

<route lang="yaml">
name: Admin Config Sync
meta:
  title: title.configSync
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts" name="config-sync">
// 第三方
import { DateTime } from "luxon";
import numeral from "numeral";

// 插件 / 工具
import { getResponse, getSimpleResponse } from "@/apis/base";
import {
  configSyncChannelListGet,
  configSyncEventListGet,
  configSyncResync,
} from "@/apis/configSync";
import { Perm } from "@/perms";
import { permAllowed } from "@/navigation";
import { useAppStore } from "@/stores/app";
import { useUserStore } from "@/stores/user";
import { INVALID_PLACEHOLDER } from "@/utils/base";
import { EnumClass, enumLabelOf, ensureEnum } from "@/utils/enums";
import i18n, { localeDatetimeFormat } from "@/utils/i18n";

// 类型
import type {
  ConfigSyncChannelListOut,
  ConfigSyncChannelOut,
  ConfigSyncChannelSummaryOut,
  ConfigSyncEventListOut,
  ConfigSyncEventOut,
} from "@/apis/configSync";
import type { NavPerm } from "@/navigation";

// EVENT_PAGE_SIZE 变更事件每页条数与后端默认值一致；条数选项只保留该档，翻页口径固定
const EVENT_PAGE_SIZE = 20;
const EVENT_PAGE_SIZE_OPTIONS = [{ value: EVENT_PAGE_SIZE, title: String(EVENT_PAGE_SIZE) }];

// ChannelStatus 通道状态：无实例必须单列，后端 healthy 只在「有实例且无落后无降级」时为真
type ChannelStatus = "healthy" | "lagging" | "degraded" | "none";
// CellState 矩阵单元格状态：正常 / 落后 / 降级
type CellState = "ok" | "lagging" | "degraded";

// STATUS_ICONS / STATUS_COLORS 状态图标与语义色：状态一律「图标 + 文案」表达，不只靠颜色
const STATUS_ICONS: Record<ChannelStatus, string> = {
  healthy: "mdi-check-circle",
  lagging: "mdi-timer-alert",
  degraded: "mdi-alert-octagon",
  none: "mdi-lan-disconnect",
};
const STATUS_COLORS: Record<ChannelStatus, string | undefined> = {
  healthy: "success",
  lagging: "warning",
  degraded: "error",
  none: undefined,
};

// CELL_ICONS / CELL_COLORS 矩阵单元格状态图标与语义色，文案见 option.cell.*
const CELL_ICONS: Record<CellState, string> = {
  ok: "mdi-check-circle",
  lagging: "mdi-timer-alert",
  degraded: "mdi-alert-octagon",
};
const CELL_COLORS: Record<CellState, string> = {
  ok: "success",
  lagging: "warning",
  degraded: "error",
};

// SyncTableHeader 本页表格列定义：只声明用到的字段，不引用 Vuetify 内部类型路径
interface SyncTableHeader {
  key: string;
  title: string;
  sortable: boolean;
  align?: "start" | "center" | "end";
}

// MatrixCellView 矩阵单元格：实例在该配置域已应用的 revision 与其状态
interface MatrixCellView {
  appliedRev: number;
  state: CellState;
}

// MatrixRow 矩阵行：一个实例在各配置域上的状态，cells 与通道列表（列顺序）按下标对齐
interface MatrixRow {
  instance: string;
  role: string;
  cells: Array<MatrixCellView | undefined>;
}

const appStore = useAppStore();
const userStore = useUserStore();

const confirmDialogRef = useTemplateRef("confirmDialogRef");

// summary 顶部指标；未加载成功时为 null，指标位回退占位符
const summary = ref<ConfigSyncChannelSummaryOut | null>(null);
// channels 各配置通道明细，顺序即后端固定的配置域顺序（同时决定矩阵列顺序）
const channels = ref<ConfigSyncChannelOut[]>([]);

const refreshInterval = ref(15000);
// refreshing 仅用于手动刷新按钮的 loading 态，定时刷新不触发
const refreshing = ref(false);

// ---- 变更事件时间线（对话框）----
const eventsOpen = ref(false);
// eventsScope 空串表示全部配置域
const eventsScope = ref("");
// eventsTenant 租户筛选（已生效值），空串表示不限；平台级事件只在未指定租户时出现
const eventsTenant = ref("");
// eventsTenantInput 租户筛选输入框的编辑值：仅在失焦 / 回车 / 清空时写回 eventsTenant，
// 避免逐字符触发分页请求；clearable 清空时 Vuetify 会把值置为 null，故类型允许空值
const eventsTenantInput = ref<string | null>("");
const eventsPage = ref(1);
const events = ref<ConfigSyncEventOut[]>([]);
const eventsTotal = ref(0);
const eventsLoading = ref(false);

// resyncTarget 待重同步的通道；null 表示确认框未与具体通道绑定
const resyncTarget = ref<ConfigSyncChannelOut | null>(null);

// can 单点权限判定：与侧边栏导航共用同一 can(obj, act) 口径与 Perm 清单，页面内不书写权限点字面量
const can = (perm: NavPerm): boolean => userStore.can(perm.obj, perm.act);

// canList 读权限（通道列表 + 指标）：为 false 时不发起任何通道列表请求，页面只展示无权限说明；
// 授权快照未加载时 can() 恒为 false，故同样落到说明态而非发起无权请求
const canList = computed<boolean>(() => permAllowed(Perm.admin.configSync.list, can));

// canResync 写权限：授权快照未加载时 can() 恒为 false，无权限即不展示重同步入口
const canResync = computed<boolean>(() => permAllowed(Perm.admin.configSync.resync, can));

// canListEvents 事件时间线读取权限：为 false 时不渲染对话框，也不加载事件
const canListEvents = computed<boolean>(() => permAllowed(Perm.admin.configSync.events, can));

// scopeLabel 配置域展示名：经统一枚举注册表（hotSyncScope）解析，未命中回退原始取值
const scopeLabel = (scope: string): string => enumLabelOf(EnumClass.hotSyncScope, scope);

// scopeOptions 事件过滤下拉选项：首项为空串（全部配置域），其余按通道顺序展开
const scopeOptions = computed<Array<{ title: string; value: string }>>(() => [
  { title: i18n.global.t("model.hotSync.event.allScope"), value: "" },
  ...channels.value.map((channel) => ({
    title: scopeLabel(channel.scope),
    value: channel.scope,
  })),
]);

// formatTime 时间展示：零值时间（从未发生）按无效值占位，避免渲染出公元 1 年或 Invalid Date
const formatTime = (value: string): string => {
  const dt = DateTime.fromISO(value);
  return dt.isValid && dt.year > 1 ? localeDatetimeFormat(dt) : INVALID_PLACEHOLDER;
};

// formatCount 计数展示：千分位，24h 变更数可能达到万级
const formatCount = (value: number | undefined): string =>
  value === undefined ? INVALID_PLACEHOLDER : numeral(value).format("0,0");

// metrics 四个指标：通道数 / 健康通道 / 落后实例 / 24h 变更，均为中性指标块
const metrics = computed(() => {
  const t = i18n.global.t;
  const data = summary.value;
  return [
    {
      key: "channelCount",
      icon: "mdi-transit-connection-variant",
      label: t("model.hotSync.summary.channelCount"),
      value: formatCount(data?.channelCount),
    },
    {
      key: "healthyChannels",
      icon: "mdi-check-circle-outline",
      label: t("model.hotSync.summary.healthyChannels"),
      value: formatCount(data?.healthyChannels),
    },
    {
      key: "laggingInstances",
      icon: "mdi-timer-sand",
      label: t("model.hotSync.summary.laggingInstances"),
      value: formatCount(data?.laggingInstances),
    },
    {
      key: "events24h",
      icon: "mdi-history",
      label: t("model.hotSync.summary.events24h"),
      value: formatCount(data?.events24h),
    },
  ];
});

// statusOf 通道状态判定：无实例 → 落后 → 降级 → 健康（降级优先于落后，异常更重者先呈现）
const statusOf = (item: ConfigSyncChannelOut): ChannelStatus => {
  if (item.instances.length === 0) {
    return "none";
  }
  if (item.degradedInstances > 0) {
    return "degraded";
  }
  if (item.laggingInstances > 0) {
    return "lagging";
  }
  return "healthy";
};

const statusIcon = (item: ConfigSyncChannelOut): string => STATUS_ICONS[statusOf(item)];
const statusColor = (item: ConfigSyncChannelOut): string | undefined =>
  STATUS_COLORS[statusOf(item)];

// roleTextOf 订阅角色：去重后以「/」拼接，无实例时回退占位符
const roleTextOf = (item: ConfigSyncChannelOut): string => {
  const roles = [...new Set(item.instances.map((instance) => instance.role).filter(Boolean))];
  return roles.length > 0 ? roles.join(" / ") : INVALID_PLACEHOLDER;
};

// channelHeaders 通道表列：写权限决定是否附带行操作列
const channelHeaders = computed<SyncTableHeader[]>(() => {
  const t = i18n.global.t;
  const headers: SyncTableHeader[] = [
    { key: "scope", title: t("model.hotSync.field.scope"), sortable: false },
    { key: "roles", title: t("model.hotSync.field.role"), sortable: false },
    { key: "lastEventAt", title: t("model.hotSync.field.lastEventAt"), sortable: false },
    { key: "lastResyncAt", title: t("model.hotSync.field.lastResyncAt"), sortable: false },
    { key: "maxLag", title: t("model.hotSync.field.maxLag"), sortable: false },
    { key: "instances", title: t("model.hotSync.field.laggingDegraded"), sortable: false },
    { key: "status", title: t("model.hotSync.field.status"), sortable: false },
  ];
  if (canResync.value) {
    headers.push({
      key: "actions",
      title: t("model.hotSync.field.action"),
      sortable: false,
      align: "end",
    });
  }
  return headers;
});

// eventHeaders 事件时间线列：按发生时间倒序（排序由后端固定，前端不再提供排序）
const eventHeaders = computed<SyncTableHeader[]>(() => {
  const t = i18n.global.t;
  return [
    { key: "occurredAt", title: t("model.hotSync.field.occurredAt"), sortable: false },
    { key: "scope", title: t("model.hotSync.field.scope"), sortable: false },
    { key: "tenant", title: t("model.hotSync.field.tenant"), sortable: false },
    { key: "changeKey", title: t("model.hotSync.field.changeKey"), sortable: false },
    { key: "reason", title: t("model.hotSync.field.reason"), sortable: false },
    { key: "source", title: t("model.hotSync.field.source"), sortable: false },
    { key: "revision", title: t("model.hotSync.field.revision"), sortable: false },
  ];
});

// matrixRows 把通道 × 实例的嵌套结构反转成「行=实例、列=配置域」；
// 每行的 cells 与 channels 下标一一对齐，实例在某个配置域无状态时留空
const matrixRows = computed<MatrixRow[]>(() => {
  const rows = new Map<string, MatrixRow>();
  channels.value.forEach((channel, index) => {
    for (const instance of channel.instances) {
      let row = rows.get(instance.instance);
      if (!row) {
        row = {
          instance: instance.instance,
          role: instance.role,
          cells: new Array<MatrixCellView | undefined>(channels.value.length),
        };
        rows.set(instance.instance, row);
      }
      if (!row.role) {
        row.role = instance.role;
      }
      // 落后量以通道最新 revision 为准（与服务端同口径），负值按 0 处理
      const lag = Math.max(0, channel.latestRevision - instance.appliedRev);
      row.cells[index] = {
        appliedRev: instance.appliedRev,
        state: instance.degraded ? "degraded" : lag > 0 ? "lagging" : "ok",
      };
    }
  });
  return [...rows.values()].sort((left, right) => left.instance.localeCompare(right.instance));
});

// resyncScopeLabel 确认框中的目标配置域名
const resyncScopeLabel = computed<string>(() =>
  resyncTarget.value ? scopeLabel(resyncTarget.value.scope) : "",
);

// ---- 数据加载 ----
// loadChannels 拉取通道列表（顶部指标 + 每通道明细）
const loadChannels = async (): Promise<void> => {
  await getResponse<ConfigSyncChannelListOut>(
    configSyncChannelListGet(),
    async (rsp) => {
      summary.value = rsp.data.summary;
      channels.value = rsp.data.items;
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
  );
};

// loadEvents 拉取当前页变更事件；失败仅提示，不清空已展示的数据
const loadEvents = async (): Promise<void> => {
  eventsLoading.value = true;
  await getResponse<ConfigSyncEventListOut>(
    configSyncEventListGet({
      page: eventsPage.value,
      pageSize: EVENT_PAGE_SIZE,
      orderBy: [{ name: "occurredAt", order: -1 }],
      filterBy: {
        ...(eventsScope.value
          ? { scope: { action: "eq", value: eventsScope.value } }
          : {}),
        ...(eventsTenant.value
          ? { tenant: { action: "eq", value: eventsTenant.value } }
          : {}),
      },
    }),
    async (rsp) => {
      events.value = rsp.data.items;
      eventsTotal.value = rsp.data.total;
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
    undefined,
    undefined,
    async () => {
      eventsLoading.value = false;
    },
  );
};

// refreshAll 立即刷新：通道列表必刷，事件时间线仅在对话框打开时跟随刷新。
// 无读权限时直接返回，手动刷新与自动刷新都不会发出不带授权的请求。
const refreshAll = async (showLoading = false): Promise<void> => {
  if (!canList.value) {
    return;
  }
  if (showLoading) {
    refreshing.value = true;
  }
  try {
    await loadChannels();
    if (eventsOpen.value && canListEvents.value) {
      await loadEvents();
    }
  } finally {
    refreshing.value = false;
  }
};

// ---- 交互 ----
// openEvents 打开事件时间线：空串表示全部配置域，翻页复位到第一页
const openEvents = (scope: string): void => {
  if (!canListEvents.value) {
    return;
  }
  eventsScope.value = scope;
  eventsPage.value = 1;
  eventsOpen.value = true;
};

// onChannelRowClick 通道行点击：带入该行 scope 打开事件时间线
const onChannelRowClick = (_event: Event, data: { item: ConfigSyncChannelOut }): void => {
  openEvents(data.item.scope);
};

// onScopeChange 配置域过滤变化：回到第一页，由下方查询条件 watcher 统一触发加载
const onScopeChange = (): void => {
  eventsPage.value = 1;
};

// applyTenantFilter 把输入框内容（去首尾空白）应用到租户筛选并回到第一页，
// 由下方查询条件 watcher 统一触发加载
const applyTenantFilter = (): void => {
  eventsTenant.value = (eventsTenantInput.value ?? "").trim();
  eventsPage.value = 1;
};

// onTenantClear 点击清空按钮：显式复位输入值（Vuetify 清空会置 null），再应用筛选
const onTenantClear = (): void => {
  eventsTenantInput.value = "";
  applyTenantFilter();
};

// openResync 打开二次确认对话框
const openResync = (item: ConfigSyncChannelOut): void => {
  resyncTarget.value = item;
  confirmDialogRef.value?.open({});
};

// resyncAction 发布全量重同步信号，成功后刷新通道列表（事件时间线随 refreshAll 一并刷新）
const resyncAction = async (): Promise<void> => {
  const target = resyncTarget.value;
  if (!target) {
    return;
  }
  await getSimpleResponse(
    configSyncResync({ scope: target.scope }),
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "success",
      });
      await refreshAll();
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
  );
};

// 查询条件（打开 / 配置域 / 租户 / 页码）变化即重新拉取：它们常在同一次用户操作内一起变化，
// Vue 的批量刷新保证只触发一次，不会为一次点击发出多次请求
watch([eventsOpen, eventsScope, eventsTenant, eventsPage], () => {
  if (eventsOpen.value && canListEvents.value) {
    void loadEvents();
  }
});

// 配置域名经统一枚举注册表解析，页面挂载时预取；有读权限时才做一次初始加载，
// 后续定时刷新由 RefreshControl 自持倒计时并触发 auto-refresh。
// 无读权限时页面只展示说明，故不发起通道列表请求（避免直接经 URL 进入时出现 403）。
onMounted(async () => {
  await ensureEnum(EnumClass.hotSyncScope);
  await refreshAll();
});
</script>

<style scoped>
/* 指标块等分一行：flex-basis 0 + min-width 0，窄容器下等比收缩而不换行 */
.metric-block {
  flex: 1 1 0;
  min-width: 0;
}
</style>
