import type { AxiosPromise } from "axios";
import { request } from "./base";

import type {
  accessKeyCreateIn,
  accessKeyUpdateIn,
  FrontendConfigSyncIn,
  PasswordForgotIn,
  PasswordLoginIn,
  PasswordResetByTokenIn,
  PasswordResetIn,
  selfProfileChangeIn,
  emailChangeIn,
} from "./@types/user";

export function passwordLogin(data: PasswordLoginIn): AxiosPromise {
  return request.post("/user/password/login", data);
}

export function passwordForgot(data: PasswordForgotIn): AxiosPromise {
  return request.post("/user/password/forgot", data);
}

export function passwordResetByToken(data: PasswordResetByTokenIn): AxiosPromise {
  return request.post("/user/password/reset", data);
}

export function passwordReset(data: PasswordResetIn): AxiosPromise {
  return request.post("/user/self/password/reset", data);
}

export function jwtRefresh(): AxiosPromise {
  return request.post("/user/jwt/refresh", {});
}

/** 退出登录：清除 HttpOnly Cookie 中的令牌（令牌可能已失效，故不做认证） */
export function signOut(): AxiosPromise {
  return request.post("/user/sign-out", {});
}

export function profileChange(data: selfProfileChangeIn): AxiosPromise {
  return request.post("/user/self/profile/change", data);
}

/** 变更登录邮箱：需携带当前口令做再认证，后端校验通过后轮换令牌 */
export function emailChange(data: emailChangeIn): AxiosPromise {
  return request.post("/user/self/email/change", data);
}

export function authorizationInfoGet(): AxiosPromise {
  return request.post("/user/self/authorization-info/get", null);
}

// avatarUpload 上传自定义头像：字段名固定为 file，且必须为最后一个 part（后端契约）。
// 不手写 Content-Type：请求拦截器会清除实例默认的 JSON 类型，由浏览器补全 multipart 边界。
export function avatarUpload(file: Blob): AxiosPromise {
  const form = new FormData();
  form.append("file", file, "avatar.jpg");
  return request.post("/user/self/avatar/upload", form);
}

export function avatarRemove(): AxiosPromise {
  return request.post("/user/self/avatar/remove", null);
}

// avatarGet 取当前用户头像的原始字节：响应体是图片而非 JSON，
// 故指定 arraybuffer，避免 axios 按 JSON 解析成乱码。
export function avatarGet(): AxiosPromise {
  return request.post("/user/self/avatar/get", null, {
    responseType: "arraybuffer",
    headers: { Accept: "image/*" },
  });
}

// tenantSet 记录当前用户选择的租户（登录后落地页的服务端权威来源）。
export function tenantSet(tenant: string): AxiosPromise {
  return request.post("/user/self/tenant/set", { tenant });
}

// invitationRedeem 凭邀请码把当前账号加入邀请所属租户与用户组。
export function invitationRedeem(code: string): AxiosPromise {
  return request.post("/user/self/invitation/redeem", { code });
}

export function accessKeyListGet(): AxiosPromise {
  return request.post("/user/self/access-key/list", null);
}

export function accessKeyCreate(data: accessKeyCreateIn): AxiosPromise {
  return request.post("/user/self/access-key/create", data);
}

export function accessKeyRemove(id: number): AxiosPromise {
  return request.post(`/user/self/access-key/${id}/remove`, null);
}

export function accessKeyUpdate(id: number, data: accessKeyUpdateIn): AxiosPromise {
  return request.post(`/user/self/access-key/${id}/update`, data);
}

export function accessKeyEnabled(id: number, enabled: boolean): AxiosPromise {
  return request.post(`/user/self/access-key/${id}/${enabled ? "activate" : "deactivate"}`, null);
}

export function frontendConfigGet(): AxiosPromise {
  return request.post("/user/self/frontend-config/get", {});
}

export function frontendConfigSync(data: FrontendConfigSyncIn): AxiosPromise {
  return request.post("/user/self/frontend-config/sync", data);
}

export function frontendConfigSyncEnabledSet(enabled: boolean): AxiosPromise {
  return request.post("/user/self/frontend-config/sync-enabled/set", { enabled });
}
