import type { AxiosPromise } from "axios";
import { request } from "./base";

import type { SearchIn } from "@/components/@types/table";
import type {
  CapturerConfigIn,
  CapturerCreateIn,
  FlexIDs,
  FlexNames,
  FlexUnionIds,
  GroupCreateIn,
  GroupRoleIn,
  GroupUpdateIn,
  InvitationCreateIn,
  TenantCreateIn,
  TenantUpdateIn,
  RoleCreateIn,
  RolePermissionIn,
  RoleUpdateIn,
  UserCreateIn,
  UserGroupIn,
  UserPasswordResetIn,
} from "./@types/admin";
import type { profileChangeIn } from "./@types/user";

// 用户
export function userListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/user/list", data);
}

export function userListOptions(): AxiosPromise {
  return request.options("/admin/user/list");
}

export function userCreate(data: UserCreateIn): AxiosPromise {
  return request.post("/admin/user/create", data);
}

export function userDetailGet(unionID: string): AxiosPromise {
  return request.post(`/admin/user/${unionID}/get`, {});
}

export function userUpdate(unionID: string, data: profileChangeIn): AxiosPromise {
  return request.post(`/admin/user/${unionID}/update`, data);
}

export function userSetActive(unionIDs: FlexUnionIds, active: boolean): AxiosPromise {
  return request.post(`/admin/user/${active ? "activate" : "deactivate"}`, { unionIDs });
}

export function userPasswordReset(unionID: string, data: UserPasswordResetIn): AxiosPromise {
  return request.post(`/admin/user/${unionID}/password/reset`, data);
}

export function userGroupJoin(unionID: string, data: UserGroupIn): AxiosPromise {
  return request.post(`/admin/user/${unionID}/join-group`, data);
}

export function userGroupLeave(unionID: string, data: UserGroupIn): AxiosPromise {
  return request.post(`/admin/user/${unionID}/leave-group`, data);
}

export function userFrontendConfigReset(unionID: string): AxiosPromise {
  return request.post(`/admin/user/${unionID}/frontend-config/reset`, {});
}

// 分组
export function groupListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/group/list", data);
}

export function groupListOptions(): AxiosPromise {
  return request.options("/admin/group/list");
}

export function groupDetailGet(name: string): AxiosPromise {
  return request.post(`/admin/group/${name}/get`, {});
}

export function groupUpdate(name: string, data: GroupUpdateIn): AxiosPromise {
  return request.post(`/admin/group/${name}/update`, data);
}

export function groupCreate(data: GroupCreateIn): AxiosPromise {
  return request.post(`/admin/group/create`, data);
}

export function groupDelete(names: FlexNames): AxiosPromise {
  return request.post("/admin/group/delete", { names });
}

export function groupRoleAdd(groupName: string, data: GroupRoleIn): AxiosPromise {
  return request.post(`/admin/group/${groupName}/role/add`, data);
}

export function groupRoleRemove(groupName: string, data: GroupRoleIn): AxiosPromise {
  return request.post(`/admin/group/${groupName}/role/remove`, data);
}

// 角色
export function roleListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/role/list", data);
}

export function roleListOptions(): AxiosPromise {
  return request.options("/admin/role/list");
}

export function roleCreate(data: RoleCreateIn): AxiosPromise {
  return request.post("/admin/role/create", data);
}

export function roleDetailGet(name: string): AxiosPromise {
  return request.post(`/admin/role/${name}/get`, {});
}

export function roleUpdate(name: string, data: RoleUpdateIn): AxiosPromise {
  return request.post(`/admin/role/${name}/update`, data);
}

export function roleDelete(names: FlexNames): AxiosPromise {
  return request.post("/admin/role/delete", { names });
}

export function rolePermissionAdd(name: string, data: RolePermissionIn): AxiosPromise {
  return request.post(`/admin/role/${name}/permission/add`, data);
}

export function rolePermissionRemove(name: string, data: RolePermissionIn): AxiosPromise {
  return request.post(`/admin/role/${name}/permission/remove`, data);
}

// 租户
export function tenantListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/tenant/list", data);
}

export function tenantListOptions(): AxiosPromise {
  return request.options("/admin/tenant/list");
}

export function tenantDetailGet(name: string): AxiosPromise {
  return request.post(`/admin/tenant/${name}/get`, null);
}

export function tenantDelete(names: FlexNames): AxiosPromise {
  return request.post("/admin/tenant/delete", { names });
}

export function tenantCreate(data: TenantCreateIn): AxiosPromise {
  return request.post("/admin/tenant/create", data);
}

export function tenantUpdate(name: string, data: TenantUpdateIn): AxiosPromise {
  return request.post(`/admin/tenant/${name}/update`, data);
}

// tenantStatusSet 设置租户生命周期状态（active 恢复 / suspended 暂停）。
export function tenantStatusSet(name: string, status: string): AxiosPromise {
  return request.post(`/admin/tenant/${name}/status`, { status });
}

// RBAC 策略模板
export function rbacPolicyTemplateListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/rbac-policy-template/list", data);
}

export function rbacPolicyTemplateListOptions(): AxiosPromise {
  return request.options("/admin/rbac-policy-template/list");
}

// 采集器
export function capturerListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/capturer/list", data);
}

export function capturerListOptions(): AxiosPromise {
  return request.options("/admin/capturer/list");
}

export function capturerCreate(data: CapturerCreateIn): AxiosPromise {
  return request.post("/admin/capturer/create", data);
}

export function capturerDetailGet(id: number): AxiosPromise {
  return request.post(`/admin/capturer/${id}/get`, null);
}

export function capturerUpdate(id: number, data: CapturerConfigIn): AxiosPromise {
  return request.post(`/admin/capturer/${id}/update`, data);
}

export function capturerDelete(ids: FlexIDs): AxiosPromise {
  return request.post("/admin/capturer/delete", { ids });
}

// 租户邀请
export function invitationListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/invitation/list", data);
}

export function invitationListOptions(): AxiosPromise {
  return request.options("/admin/invitation/list");
}

export function invitationCreate(data: InvitationCreateIn): AxiosPromise {
  return request.post("/admin/invitation/create", data);
}

export function invitationRevoke(id: number): AxiosPromise {
  return request.post(`/admin/invitation/${id}/revoke`, null);
}

export function capturerStatusListGet(): AxiosPromise {
  return request.post("/admin/capturer/status/list", {});
}

// 复导出类型，方便消费方按需 import。
export type { CapturerStatusItemOut, CapturerStatusListOut } from "./@types/admin";
