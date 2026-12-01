import type { NormalModelOut } from "@/types";
import type { GroupRole, Role, RolePermission } from "@/apis/@types/admin";

// RoleDetailOut 角色详情：基础字段与权限模板。
export type RoleDetailOut = Role;

// RolePermissionDetailOut 角色关联的权限模板条目。
export type RolePermissionDetailOut = RolePermission;

// GroupRoleDetailOut 用户组关联的角色条目。
export type GroupRoleDetailOut = GroupRole;

export interface UserRbacPolicyDetailOut extends NormalModelOut {
  namespace: string;
  name: string;
}

export interface UserBaseDetailOut extends NormalModelOut {
  unionID: string;
  ownerNamespace: string;
  nickleName: string;
  username: string;
  email: string;
  active: boolean;
  frontendConfigSyncEnabled: boolean;
}

export interface UserDetailOut extends UserBaseDetailOut {
  groups: UserRbacPolicyDetailOut[];
}

export interface GroupBaseDetailOut extends NormalModelOut {
  ownerNamespace: string;
  name: string;
  description: string;
  builtin: boolean;
}

export interface GroupDetailOut extends GroupBaseDetailOut {
  roles: GroupRoleDetailOut[];
}

export interface NamespaceDetailOut extends NormalModelOut {
  name: string;
  description: string;
  // status 生命周期状态：active（正常可用）/ suspended（已暂停，请求被拒绝）
  status: string;
}

export interface CapturerConfigOut {
  device: string;
  snapLen: number;
  promisc: boolean;
  timeout: number;
  bpfExpr: string;
  enabled: boolean;
}

export interface CapturerDetailOut extends NormalModelOut {
  namespace: string;
  name: string;
  version: string;
  config: CapturerConfigOut;
}
