import * as yup from "yup";

import i18n from "@/utils/i18n";

// 用户字段
const username = yup
  .string()
  // 单行文本统一去除首尾空白，避免用户误输入不可见空白字符导致登录失败
  .trim()
  .nonNullable()
  .required()
  .min(6)
  .max(32)
  .label("model.user.field.username");
const password = yup
  .string()
  // 密码不做 trim：首尾空白是密码的合法字符，trim 会改变凭据本身
  .nonNullable()
  .required()
  .min(8)
  .max(64)
  .label("model.user.field.password");
const nickleName = yup
  .string()
  .trim()
  .nonNullable()
  .required()
  .min(6)
  .max(32)
  .label("model.user.field.nickleName");
// 昵称不得与登录用户名相同：message 用函数形式，校验时按当前语言渲染字段名
const nickleNameNotUsername = nickleName.notOneOf(
  [yup.ref("username")],
  ({ path }: { path: string }) =>
    i18n.global.t("validation.nickleNameEqualsUsername", {
      path: i18n.global.t(path),
    }),
);
const email = yup
  .string()
  .trim()
  .nonNullable()
  .required()
  .min(10)
  .max(128)
  .email()
  .label("model.user.field.email");
// 重置令牌，由邮件链接携带，必填且满足长度下限
const token = yup.string().trim().nonNullable().required().min(16).label("model.user.field.token");

// 访问密钥字段
const enabled = yup.bool().nonNullable().required().label("model.accessKey.field.enabled");
const description = yup
  .string()
  .nonNullable()
  .required()
  .min(6)
  .max(256)
  .label("model.accessKey.field.description");
// 可用领域由用户显式选择，至少一项；取值与后端领域清单保持一致（web / reporter）
const domains = yup
  .array()
  .of(yup.string().oneOf(["web", "reporter"]))
  .min(1)
  .required()
  .label("model.accessKey.field.domains");
// 生效租户同样由用户显式选择，至少一项；取值是否合法（存在 + 本人有成员关系）由后端二次校验
const tenants = yup
  .array()
  .of(yup.string())
  .min(1)
  .required()
  .label("model.accessKey.field.tenants");
const expiredAt = yup.date().default(null).nullable().label("model.accessKey.field.description");

// loginSchema 登录表单校验 schema。
export const loginSchema = yup.object({
  username,
  password,
});

// forgotPasswordSchema 忘记密码（申请重置）表单校验 schema。
export const forgotPasswordSchema = yup.object({
  username,
  email,
});

// forgotResetPasswordSchema 经邮件链接重置密码表单校验 schema。
export const forgotResetPasswordSchema = yup.object({
  newPassword: password,
  newPasswordAgain: password.equals([yup.ref("newPassword")]),
});

// resetPasswordByTokenSchema 凭令牌重置密码表单校验 schema。
export const resetPasswordByTokenSchema = yup.object({
  token,
  newPassword: password,
  newPasswordAgain: password.equals([yup.ref("newPassword")]),
});

// resetPasswordSchema 已登录用户修改密码表单校验 schema。
export const resetPasswordSchema = yup.object({
  oldPassword: password,
  newPassword: password,
  newPasswordAgain: password.equals([yup.ref("newPassword")]),
});

// changeProfileSchema 修改个人资料表单校验 schema（管理端复用，允许改昵称与邮箱）。
// username 为只读上下文，仅用于「昵称不得等于用户名」的跨字段校验，不提交修改。
export const changeProfileSchema = yup.object({
  username: yup.string().trim().label("model.user.field.username"),
  nickleName: nickleNameNotUsername,
  email,
});

// selfProfileSchema 用户自助资料修改校验 schema：自助接口只允许改昵称，
// 邮箱变更走独立接口并要求口令再认证，故此处不包含邮箱字段。
export const selfProfileSchema = yup.object({
  nickleName,
});

// emailChangeSchema 登录邮箱变更校验 schema：邮箱与当前口令都必须提供。
export const emailChangeSchema = yup.object({
  email,
  password: yup.string().label("password").required().min(8).max(64),
});

// createUserSchema 创建用户表单校验 schema。
export const createUserSchema = yup.object({
  username,
  password,
  passwordAgain: password.equals([yup.ref("password")]),
  nickleName: nickleNameNotUsername,
  email,
});

// adminResetPasswordSchema 管理员重置指定用户密码表单校验 schema。
export const adminResetPasswordSchema = yup.object({
  newPassword: password,
  newPasswordAgain: password.equals([yup.ref("newPassword")]),
});

// accessKeySchema 访问密钥表单校验 schema。
export const accessKeySchema = yup.object({
  enabled,
  description,
  domains,
  tenants,
  expiredAt,
});

// invitationCreateSchema 租户邀请签发表单校验 schema：只需选择兑换后加入的用户组；
// 受邀账号与过期时间均可选，留空分别表示「持码即可兑换」与「永不过期」。
export const invitationCreateSchema = yup.object({
  groupName: yup.string().nonNullable().required().label("model.group.name"),
  invitedUnionID: yup.string().trim().label("model.tenant.field.invitedUnionID"),
});
