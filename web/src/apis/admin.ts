import type { AxiosPromise } from "axios";
import { getJwtHeader, request } from "./base";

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
  return request.post("/admin/user/list", data, { headers: getJwtHeader() });
}

export function userListOptions(): AxiosPromise {
  return request.options("/admin/user/list", { headers: getJwtHeader() });
}

export function userCreate(data: UserCreateIn): AxiosPromise {
  return request.post("/admin/user/create", data, { headers: getJwtHeader() });
}

export function userDetailGet(unionID: string): AxiosPromise {
  return request.post(`/admin/user/${unionID}/get`, {}, { headers: getJwtHeader() });
}

export function userUpdate(unionID: string, data: profileChangeIn): AxiosPromise {
  return request.post(`/admin/user/${unionID}/update`, data, {
    headers: getJwtHeader(),
  });
}

export function userSetActive(unionIDs: FlexUnionIds, active: boolean): AxiosPromise {
  return request.post(
    `/admin/user/${active ? "activate" : "deactivate"}`,
    { unionIDs },
    {
      headers: getJwtHeader(),
    },
  );
}

export function userPasswordReset(unionID: string, data: UserPasswordResetIn): AxiosPromise {
  return request.post(`/admin/user/${unionID}/password/reset`, data, {
    headers: getJwtHeader(),
  });
}

export function userGroupJoin(unionID: string, data: UserGroupIn): AxiosPromise {
  return request.post(`/admin/user/${unionID}/join-group`, data, {
    headers: getJwtHeader(),
  });
}

export function userGroupLeave(unionID: string, data: UserGroupIn): AxiosPromise {
  return request.post(`/admin/user/${unionID}/leave-group`, data, {
    headers: getJwtHeader(),
  });
}

export function userFrontendConfigReset(unionID: string): AxiosPromise {
  return request.post(
    `/admin/user/${unionID}/frontend-config/reset`,
    {},
    {
      headers: getJwtHeader(),
    },
  );
}

// 分组
export function groupListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/group/list", data, { headers: getJwtHeader() });
}

export function groupListOptions(): AxiosPromise {
  return request.options("/admin/group/list", { headers: getJwtHeader() });
}

export function groupDetailGet(name: string): AxiosPromise {
  return request.post(`/admin/group/${name}/get`, {}, { headers: getJwtHeader() });
}

export function groupUpdate(name: string, data: GroupUpdateIn): AxiosPromise {
  return request.post(`/admin/group/${name}/update`, data, {
    headers: getJwtHeader(),
  });
}

export function groupCreate(data: GroupCreateIn): AxiosPromise {
  return request.post(`/admin/group/create`, data, {
    headers: getJwtHeader(),
  });
}

export function groupDelete(names: FlexNames): AxiosPromise {
  return request.post(
    "/admin/group/delete",
    { names },
    {
      headers: getJwtHeader(),
    },
  );
}

export function groupRoleAdd(groupName: string, data: GroupRoleIn): AxiosPromise {
  return request.post(`/admin/group/${groupName}/role/add`, data, {
    headers: getJwtHeader(),
  });
}

export function groupRoleRemove(groupName: string, data: GroupRoleIn): AxiosPromise {
  return request.post(`/admin/group/${groupName}/role/remove`, data, {
    headers: getJwtHeader(),
  });
}

// 角色
export function roleListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/role/list", data, { headers: getJwtHeader() });
}

export function roleListOptions(): AxiosPromise {
  return request.options("/admin/role/list", { headers: getJwtHeader() });
}

export function roleCreate(data: RoleCreateIn): AxiosPromise {
  return request.post("/admin/role/create", data, { headers: getJwtHeader() });
}

export function roleDetailGet(name: string): AxiosPromise {
  return request.post(`/admin/role/${name}/get`, {}, { headers: getJwtHeader() });
}

export function roleUpdate(name: string, data: RoleUpdateIn): AxiosPromise {
  return request.post(`/admin/role/${name}/update`, data, {
    headers: getJwtHeader(),
  });
}

export function roleDelete(names: FlexNames): AxiosPromise {
  return request.post(
    "/admin/role/delete",
    { names },
    {
      headers: getJwtHeader(),
    },
  );
}

export function rolePermissionAdd(name: string, data: RolePermissionIn): AxiosPromise {
  return request.post(`/admin/role/${name}/permission/add`, data, {
    headers: getJwtHeader(),
  });
}

export function rolePermissionRemove(name: string, data: RolePermissionIn): AxiosPromise {
  return request.post(`/admin/role/${name}/permission/remove`, data, {
    headers: getJwtHeader(),
  });
}

// 租户
export function tenantListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/tenant/list", data, {
    headers: getJwtHeader(),
  });
}

export function tenantListOptions(): AxiosPromise {
  return request.options("/admin/tenant/list", { headers: getJwtHeader() });
}

export function tenantDetailGet(name: string): AxiosPromise {
  return request.post(`/admin/tenant/${name}/get`, null, {
    headers: getJwtHeader(),
  });
}

export function tenantDelete(names: FlexNames): AxiosPromise {
  return request.post(
    "/admin/tenant/delete",
    { names },
    {
      headers: getJwtHeader(),
    },
  );
}

export function tenantCreate(data: TenantCreateIn): AxiosPromise {
  return request.post("/admin/tenant/create", data, {
    headers: getJwtHeader(),
  });
}

export function tenantUpdate(name: string, data: TenantUpdateIn): AxiosPromise {
  return request.post(`/admin/tenant/${name}/update`, data, {
    headers: getJwtHeader(),
  });
}

// tenantStatusSet 设置租户生命周期状态（active 恢复 / suspended 暂停）。
export function tenantStatusSet(name: string, status: string): AxiosPromise {
  return request.post(
    `/admin/tenant/${name}/status`,
    { status },
    {
      headers: getJwtHeader(),
    },
  );
}

// RBAC 策略模板
export function rbacPolicyTemplateListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/rbac-policy-template/list", data, {
    headers: getJwtHeader(),
  });
}

export function rbacPolicyTemplateListOptions(): AxiosPromise {
  return request.options("/admin/rbac-policy-template/list", {
    headers: getJwtHeader(),
  });
}

// 采集器
export function capturerListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/capturer/list", data, {
    headers: getJwtHeader(),
  });
}

export function capturerListOptions(): AxiosPromise {
  return request.options("/admin/capturer/list", {
    headers: getJwtHeader(),
  });
}

export function capturerCreate(data: CapturerCreateIn): AxiosPromise {
  return request.post("/admin/capturer/create", data, {
    headers: getJwtHeader(),
  });
}

export function capturerDetailGet(id: number): AxiosPromise {
  return request.post(`/admin/capturer/${id}/get`, null, {
    headers: getJwtHeader(),
  });
}

export function capturerUpdate(id: number, data: CapturerConfigIn): AxiosPromise {
  return request.post(`/admin/capturer/${id}/update`, data, {
    headers: getJwtHeader(),
  });
}

export function capturerDelete(ids: FlexIDs): AxiosPromise {
  return request.post(
    "/admin/capturer/delete",
    { ids },
    {
      headers: getJwtHeader(),
    },
  );
}

// 租户邀请
export function invitationListGet(data: SearchIn): AxiosPromise {
  return request.post("/admin/invitation/list", data, { headers: getJwtHeader() });
}

export function invitationListOptions(): AxiosPromise {
  return request.options("/admin/invitation/list", { headers: getJwtHeader() });
}

export function invitationCreate(data: InvitationCreateIn): AxiosPromise {
  return request.post("/admin/invitation/create", data, { headers: getJwtHeader() });
}

export function invitationRevoke(id: number): AxiosPromise {
  return request.post(`/admin/invitation/${id}/revoke`, null, { headers: getJwtHeader() });
}

export function capturerStatusListGet(): AxiosPromise {
  return request.post("/admin/capturer/status/list", {}, { headers: getJwtHeader() });
}

// 复导出类型，方便消费方按需 import。
export type { CapturerStatusItemOut, CapturerStatusListOut } from "./@types/admin";
