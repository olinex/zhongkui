import { Enforcer, newEnforcer, newModelFromString, StringAdapter } from "casbin";
import consola from "consola";
import { DateTime, Duration } from "luxon";
import { defineStore } from "pinia";

import { getResponse } from "@/apis/base";
import {
  authorizationInfoGet,
  avatarGet,
  jwtRefresh,
  signOut as signOutRequest,
  tenantSet,
} from "@/apis/user";
import { arrayToCsv } from "@/utils/base";

import { useAppStore } from "./app";
import { localManager, DEFAULT_TENANT } from "./local";

import type { Emitter } from "mitt";
import type { UserSessionOut } from "@/apis/@types/user";
// USER_REFRESH_EVENT 令牌刷新事件的名称，用于跨组件通知重新拉取令牌。
const USER_REFRESH_EVENT: string = "base:jwt-token-refresh";
// ZERO_DATETIME 零值时间，作为未加载令牌时的初始过期时间。
const ZERO_DATETIME: DateTime = DateTime.fromSeconds(0);

// AuthorizationInfo 后端下发的授权信息：RBAC 模型、策略集合、可见租户与当前用户信息。
// 令牌只存在于 HttpOnly Cookie，脚本无法解析，故用户信息与过期时间一并由接口下发。
interface AuthorizationInfo {
  model: string;
  policies: string[][];
  tenants: string[];
  // currentTenant 服务端记录的用户最近选择的租户，空串表示尚未选择
  currentTenant: string;
  user: {
    unionID: string;
    nickleName: string;
    email: string;
    // avatarUpdatedAt 自定义头像行的最后更新时间；无头像时后端不下发该字段
    avatarUpdatedAt?: string;
  };
  // expiresAt / issuedAt 服务端令牌声明；Access Key 调用等无 JWT 场景下可缺省
  expiresAt?: string;
  issuedAt?: string;
}

export const useUserStore = defineStore("user", {
  state: () => ({
    // 元数据字段
    initial: false,
    expiresAt: ZERO_DATETIME,
    issuedAt: ZERO_DATETIME,
    // 自定义字段
    exists: false,
    unionID: "",
    nickleName: "",
    email: "",
    tenants: [] as string[],
    // currentTenant 服务端记录的用户最近选择的租户（登录后落地页的权威来源）
    currentTenant: "",
    // avatarUpdatedAt 自定义头像的版本（来自授权快照）；空串表示没有自定义头像
    avatarUpdatedAt: "",
    // avatarSrc 自定义头像的 ObjectURL；空串表示没有自定义头像，展示层回退 Identicon
    avatarSrc: "",
    // avatarLoadedVersion 已拉取头像对应的版本，用于避免令牌续期时重复下载同一张图
    avatarLoadedVersion: "",
    enforcer: null as Enforcer | null,
    // signingOut 是否正在退出登录：期间禁止重新拉取授权信息，避免旧 Cookie
    // 尚未失效时把会话重新载入（表现为退出后又提示已登录）。
    signingOut: false,
  }),
  getters: {
    timeout(): number {
      const dur: Duration = this.expiresAt.diff(DateTime.local(), "milliseconds");
      return dur.milliseconds * 0.9;
    },
    valid(): boolean {
      return this.exists && this.expiresAt.diff(DateTime.local(), "milliseconds").milliseconds > 0;
    },
  },
  actions: {
    // clear 重置会话状态为未登录的初始值。
    clear() {
      this.initial = false;
      this.expiresAt = ZERO_DATETIME;
      this.issuedAt = ZERO_DATETIME;
      this.exists = false;
      this.unionID = "";
      this.nickleName = "";
      this.email = "";
      this.tenants = [];
      this.currentTenant = "";
      this.releaseAvatar();
      this.avatarUpdatedAt = "";
      this.enforcer = null;
    },
    // releaseAvatar 释放当前头像的 ObjectURL 并清空缓存版本，避免内存泄漏。
    releaseAvatar() {
      if (this.avatarSrc) {
        URL.revokeObjectURL(this.avatarSrc);
      }
      this.avatarSrc = "";
      this.avatarLoadedVersion = "";
    },
    // loadAvatar 按授权快照中的头像版本拉取头像字节并转换为 ObjectURL。
    //
    // 版本未变且已有 ObjectURL 时直接返回：令牌续期会周期性触发 load()，
    // 每次都重新下载图片既浪费带宽，也会让头像在切换瞬间闪动。
    // 拉取失败（含无头像的 404）一律告警并清空：展示层据此回退 Identicon。
    async loadAvatar() {
      if (!this.avatarUpdatedAt) {
        this.releaseAvatar();
        return;
      }
      if (this.avatarLoadedVersion === this.avatarUpdatedAt && this.avatarSrc) {
        return;
      }
      try {
        // 直接取原始响应：响应体是图片字节而非统一 JSON 包装，不能用 getResponse
        const rsp = await avatarGet();
        const contentType = (rsp.headers["content-type"] as string) || "image/png";
        const src = URL.createObjectURL(new Blob([rsp.data as ArrayBuffer], { type: contentType }));
        this.releaseAvatar();
        this.avatarSrc = src;
        this.avatarLoadedVersion = this.avatarUpdatedAt;
      } catch (err: unknown) {
        consola.warn("avatar load failed", err);
        this.releaseAvatar();
      }
    },
    // load 拉取授权信息与当前用户信息并构建 RBAC 执行器。
    // 认证凭据只存在于 HttpOnly Cookie，脚本无法读取令牌，用户信息与过期时间均由接口下发。
    async load() {
      // 退出登录进行中：服务端 Cookie 可能尚未失效，此时拉取会把会话重新载入，
      // 使登录页守卫误判为已登录。退出流程结束前一律视为未登录。
      if (this.signingOut) {
        this.clear();
        return;
      }
      await getResponse<AuthorizationInfo>(
        authorizationInfoGet(),
        async (rsp) => {
          const info = rsp.data;
          this.exists = true;
          this.unionID = info.user?.unionID || "";
          this.nickleName = info.user?.nickleName || "";
          this.email = info.user?.email || "";
          this.avatarUpdatedAt = info.user?.avatarUpdatedAt || "";
          this.expiresAt = info.expiresAt ? DateTime.fromISO(info.expiresAt) : ZERO_DATETIME;
          this.issuedAt = info.issuedAt ? DateTime.fromISO(info.issuedAt) : ZERO_DATETIME;
          this.initial = true;
          this.tenants = info.tenants;
          this.currentTenant = info.currentTenant;
          const model = newModelFromString(info.model);
          const adapter = new StringAdapter(arrayToCsv(info.policies));
          this.enforcer = await newEnforcer(model, adapter);
          consola.info("user loaded");
          // 头像单独拉取：版本未变时 loadAvatar 直接复用已有 ObjectURL
          await this.loadAvatar();
        },
        async (rsp) => {
          consola.warn(`code: ${rsp.code} - ${rsp.summary}`);
          this.clear();
        },
      );
    },
    // refresh 刷新 JWT 令牌并重新加载用户信息；auto 为真时按过期时间自动续期。
    // 刷新接口只返回新的过期时间，令牌本身由服务端写入 HttpOnly Cookie。
    async refresh(auto: boolean) {
      await getResponse<UserSessionOut>(
        jwtRefresh(),
        async (rsp) => {
          this.expiresAt = DateTime.fromISO(rsp.data.expiresAt);
          await this.load();
          if (!this.valid || !auto) {
            return;
          }
          const timeout = this.timeout;
          setTimeout(() => this.refresh(true), timeout);
          consola.info(`refresh after ${timeout} ms`);
        },
        async (rsp) => {
          consola.warn(`code: ${rsp.code} - ${rsp.summary}`);
        },
      );
    },
    // ensureValid 确保当前会话有效，供路由守卫在切换页面时调用。
    // 过期后先尝试刷新恢复（滑动过期）；刷新失败仅返回 false，不主动清除会话状态，
    // 避免瞬时网络异常导致用户被强制登出。
    async ensureValid(): Promise<boolean> {
      if (this.valid) {
        return true;
      }
      await this.refresh(false);
      return this.valid;
    },
    // 重新拉取授权信息并重建 RBAC 执行器，
    // 用于租户/用户组等授权相关数据变更后刷新前端权限快照；
    // 失败时仅告警不清空会话，避免瞬时接口异常导致用户掉线
    async refreshAuthorization() {
      await getResponse<AuthorizationInfo>(
        authorizationInfoGet(),
        async (rsp) => {
          this.tenants = rsp.data.tenants;
          this.currentTenant = rsp.data.currentTenant;
          const model = newModelFromString(rsp.data.model);
          const adapter = new StringAdapter(arrayToCsv(rsp.data.policies));
          this.enforcer = await newEnforcer(model, adapter);
          consola.info("authorization refreshed");
        },
        async (rsp) => {
          consola.warn(`code: ${rsp.code} - ${rsp.summary}`);
        },
      );
    },
    // signOut 退出登录：请求服务端清除 HttpOnly Cookie，并复位本地会话。
    // 令牌不在脚本可读位置，必须由服务端下发过期 Cookie 才能删除。
    //
    // 调用方必须等待本方法完成后再跳转登录页：守卫的 init→load 若发生在服务端
    // 清除 Cookie 之前，会把仍有效的会话重新载入，登录页随即被判定为「已登录」，
    // 跳去已登录中转页，表现为退出失败。
    async signOut(): Promise<void> {
      if (this.signingOut) {
        return;
      }
      this.signingOut = true;
      // 立即复位本地会话：exists=false 使守卫放行登录页，也避免退出请求本身
      // 收到 401 时再次触发全局退出逻辑。
      this.clear();
      try {
        await getResponse(
          signOutRequest(),
          async () => {},
          async (rsp) => {
            consola.warn(`code: ${rsp.code} - ${rsp.summary}`);
          },
        );
      } finally {
        this.signingOut = false;
      }
    },
    // init 初始化会话：已加载则直接返回，否则加载并按需安排自动续期。
    async init() {
      if (this.exists) {
        return;
      }
      await this.load();
      if (!this.exists) {
        return;
      }
      const timeout = this.timeout;
      setTimeout(() => this.refresh(true), timeout);
    },
    // 订阅令牌刷新事件并触发会话初始化；mitt 事件在本项目中未做类型定义。
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    refreshEventOn(mitter: Emitter<any>) {
      mitter.on(USER_REFRESH_EVENT, () => this.refresh(false));
      this.init();
    },
    // 取消订阅令牌刷新事件并重置会话状态。
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    refreshEventOff(mitter: Emitter<any>) {
      mitter.off(USER_REFRESH_EVENT);
      this.clear();
    },
    // checkPermission 异步校验一组权限点是否全部通过。
    async checkPermission(...rvals: string[]): Promise<boolean> {
      if (this.enforcer === null) {
        return false;
      } else {
        return await this.enforcer?.enforce(rvals);
      }
    },
    // can 同步校验单个权限点：参数顺序 (sub, obj, act, nsp) 与后端鉴权中间件一致，
    // 租户取自本地存储，与 X-Tenant 请求头同源；
    // 授权信息尚未加载时返回 false。
    can(obj: string, act: string): boolean {
      if (this.enforcer === null) {
        return false;
      }
      return this.enforcer.enforceSync(this.unionID, obj, act, localManager.getTenant());
    },
    // getAvailableTenants 返回当前用户可见的租户列表。
    async getAvailableTenants(): Promise<string[]> {
      if (this.enforcer === null) {
        return [];
      }
      const policeTenants = (await this.enforcer.getFilteredNamedGroupingPolicy("g", 0)).map(
        (item) => item[2],
      );
      if (policeTenants.some((name) => name === "*")) {
        return this.tenants;
      }
      // 以服务端下发的可见集合为准取交集：租户暂停后不再出现在 tenants 中，
      // 只看成员关系 g 行会把已暂停的租户继续列在切换器里
      return policeTenants.filter((name) => this.tenants.includes(name));
    },
    // ensureTenantVisible 把本地当前租户校正到用户可见集合内。
    //
    // 为什么需要：本地租户缺省为 default，而后端按租户鉴权——只被授予其它租户的
    // 账号首次登录时会逐个接口 403，用户必须先手动切换一次才能使用。
    // 优先级：本地值（仍可见时保持不变）→ 服务端记录的 currentTenant → default → 首个可见项。
    // 服务端值排在本地之后，是因为本地值代表「这台浏览器最近的选择」，而服务端值用于新设备
    // 首次登录时继承上次选择。
    // 写入经 appStore.asTenant，使 X-Tenant 请求头与本地偏好同源。
    // 可见集合为空（账号尚未加入任何用户组）时不处理：此时无任何可用租户，切换无意义。
    ensureTenantVisible() {
      if (this.tenants.length === 0) {
        return;
      }
      const current = localManager.getTenant();
      if (this.tenants.includes(current)) {
        return;
      }
      const server = this.currentTenant;
      const fallback = this.tenants.includes(server)
        ? server
        : this.tenants.includes(DEFAULT_TENANT)
          ? DEFAULT_TENANT
          : this.tenants[0];
      consola.info(`tenant ${current} is not visible, fallback to ${fallback}`);
      useAppStore().asTenant(fallback);
    },
    // persistCurrentTenant 把当前租户同步到服务端，作为下次登录的落地页依据。
    // 失败仅告警：它只是偏好同步，不应阻断用户切换租户。
    async persistCurrentTenant(tenant: string) {
      await getResponse(
        tenantSet(tenant),
        async () => {
          this.currentTenant = tenant;
        },
        async (rsp) => {
          consola.warn(`code: ${rsp.code} - ${rsp.summary}`);
        },
      );
    },
  },
});
