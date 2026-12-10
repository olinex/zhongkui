import type { BaseModelOut } from "@/types";

export interface PasswordLoginIn {
  username: string;
  password: string;
}

/** 登录 / 刷新的响应：令牌只写入 HttpOnly Cookie，前端仅拿到过期时间用于安排续期 */
export interface UserSessionOut {
  expiresAt: string;
}

export interface PasswordResetIn {
  oldPassword: string;
  newPassword: string;
}

export interface PasswordForgotIn {
  username: string;
  email: string;
}

export interface PasswordResetByTokenIn {
  token: string;
  newPassword: string;
}

export interface profileChangeIn {
  nickleName: string;
  email: string;
}

/** 自助资料修改入参：只允许改昵称，邮箱变更走 emailChangeIn */
export interface selfProfileChangeIn {
  nickleName: string;
}

/** 登录邮箱变更入参：邮箱是找回密码凭据，变更必须同时提供当前口令再认证 */
export interface emailChangeIn {
  email: string;
  password: string;
}

export interface accessKeyCreateIn {
  enabled: boolean;
  description: string;
  /** 密钥可用领域：web / reporter，由前端显式选择，至少一项 */
  domains: string[];
  /** 密钥生效租户：至少一项，且须在本人成员范围内 */
  tenants: string[];
  expiredAt: Date | null;
}

export interface accessKeyUpdateIn {
  /** 密钥可用领域：web / reporter，至少一项 */
  domains: string[];
  /** 密钥生效租户，整体替换原绑定，至少一项 */
  tenants: string[];
}

export interface accessKeyOut extends BaseModelOut {
  enabled: boolean;
  accessKeyID: string;
  /** 仅创建响应一次性返回明文；列表接口省略该字段 */
  accessKeySecret?: string;
  description: string;
  expiredAt: string;
  lastAccessAt: string;
  /** 密钥可用领域：web / reporter */
  domains?: string[];
  /** 密钥生效租户（密钥权限上限） */
  tenants?: string[];
}

/** 头像上传响应：updatedAt 为该头像行的最后更新时间（RFC3339），作为前端头像缓存版本 */
export interface avatarOut {
  updatedAt: string;
}

export interface FrontendConfigOut {
  syncEnabled: boolean;
  hash: string;
  version: number;
  config: string;
}

export interface FrontendConfigSyncIn {
  prevHash: string;
  prevVersion: number;
  config: string;
}
