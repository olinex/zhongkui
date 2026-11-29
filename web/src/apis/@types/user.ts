import type { BaseModelOut } from "@/types";

export interface PasswordLoginIn {
  username: string;
  password: string;
}

export interface UserTokenOut {
  token: string;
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
  expiredAt: Date | null;
}

export interface accessKeyOut extends BaseModelOut {
  enabled: boolean;
  accessKeyID: string;
  accessKeySecret: string;
  description: string;
  expiredAt: string;
  lastAccessAt: string;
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
