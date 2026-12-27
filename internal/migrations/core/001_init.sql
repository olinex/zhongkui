-- +goose Up
-- 租户基表：users / groups / roles 与各租户隔离的业务表都以 name 作为归属标识。
-- system / default 两个内置租户由 002_fixtures.sql 种入，其余租户由管理接口创建。
CREATE TABLE IF NOT EXISTS tenants (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    name VARCHAR(32) NOT NULL UNIQUE CHECK (name <> ''),
    description VARCHAR(256),
    -- 生命周期状态：active（正常可用）/ suspended（已暂停，请求在鉴权前被拒绝）。
    -- 停用是可逆的租户级停用：数据保留，恢复后立即可用。只登记这两态——归档与保留期
    -- 属运营策略（需先定回收规则），不预置空状态。
    status VARCHAR(16) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended')),
    -- created_by 是创建者账号，创建后不变，用于追溯租户开通来源；必填，无归属方的内置行
    -- 约定写全零 UUID（见 002_fixtures.sql 的内置租户种子），以「非空」表达「一定有来源」。
    -- 与 users.owner_tenant 方向相反：前者是「谁开通了这个租户」，后者是「账号归属哪个租户」。
    created_by UUID NOT NULL
);

COMMENT ON COLUMN tenants.id IS 'the primary key of the tenant';
COMMENT ON COLUMN tenants.created_at IS 'the creation time of the tenant';
COMMENT ON COLUMN tenants.updated_at IS 'the last update time of the tenant';
COMMENT ON COLUMN tenants.name IS 'the unique name of the tenant';
COMMENT ON COLUMN tenants.description IS 'the optional description of the tenant';
COMMENT ON COLUMN tenants.status IS 'lifecycle status: active | suspended';
COMMENT ON COLUMN tenants.created_by IS 'the union id of the account that created this tenant';

-- users.owner_tenant 只取真实租户（system 或租户），内联外键引用 tenants(name)；
-- groups / roles 的 owner_tenant 额外允许 "*"（共享内置用户组 / 共享角色），"*" 不是 tenants 行，
-- 无法用普通外键表达，由应用层（TenantResolveMiddleware 与管理员接口守卫）校验。
CREATE TABLE IF NOT EXISTS users (
    union_id UUID PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    owner_tenant VARCHAR(64) NOT NULL DEFAULT 'system' REFERENCES tenants (name) ON DELETE RESTRICT,
    nickle_name VARCHAR(64) NOT NULL,
    username VARCHAR(64) NOT NULL UNIQUE,
    password BYTEA NOT NULL,
    email VARCHAR(128) NOT NULL UNIQUE,
    active BOOLEAN NOT NULL DEFAULT true,
    frontend_config TEXT NOT NULL DEFAULT '',
    frontend_config_hash CHAR(64) NOT NULL DEFAULT '',
    frontend_config_version BIGINT NOT NULL DEFAULT 0,
    frontend_config_sync_enabled BOOLEAN NOT NULL DEFAULT true,
    -- 当前租户：登录后默认落到哪个租户的权威来源（NULL 表示尚未选择）。
    -- 外键引用 tenants(name)：该值会被直接当作租户标识用于后续请求，必须指向真实存在的行；
    -- 租户被删除时由 ON DELETE SET NULL 自动清空，避免账号残留一个已不存在的偏好。
    -- 用 SET NULL 而非 RESTRICT：偏好不应阻止租户删除；用 SET NULL 而非 CASCADE：
    -- 级联删除会连带删掉账号。
    current_tenant VARCHAR(32) REFERENCES tenants (name) ON DELETE SET NULL CHECK (current_tenant IS NULL OR current_tenant <> ''),
    -- 头像版本：与 user_avatars.updated_at 同值，供授权信息随整行用户直接下发，
    -- 避免为拿一个时间戳再查头像表；NULL 表示没有自定义头像。
    avatar_updated_at TIMESTAMPTZ
);

COMMENT ON COLUMN users.created_at IS 'the creation time of the user';
COMMENT ON COLUMN users.updated_at IS 'the last update time of the user';
COMMENT ON COLUMN users.deleted_at IS 'the soft delete time of the user, null means not deleted';
COMMENT ON COLUMN users.union_id IS 'the primary key of the user, also the single global account identifier';
COMMENT ON COLUMN users.owner_tenant IS 'the owning tenant of the account, system means a platform account';
COMMENT ON COLUMN users.nickle_name IS 'the nickle name of the user';
COMMENT ON COLUMN users.username IS 'the username of the user';
COMMENT ON COLUMN users.password IS 'the encrypted password of the user';
COMMENT ON COLUMN users.email IS 'the email address of the user';
COMMENT ON COLUMN users.active IS 'is the user active';
COMMENT ON COLUMN users.frontend_config IS 'the user frontend page config, JSON text uploaded by the browser';
COMMENT ON COLUMN users.frontend_config_hash IS 'the sha256 hex digest of the frontend config, used for optimistic lock';
COMMENT ON COLUMN users.frontend_config_version IS 'the version of the frontend config, incremented on each successful sync';
COMMENT ON COLUMN users.frontend_config_sync_enabled IS 'whether the frontend config sync is enabled by the user';
COMMENT ON COLUMN users.current_tenant IS 'the last tenant the user selected, null means not chosen yet';
COMMENT ON COLUMN users.avatar_updated_at IS 'the last update time of the custom avatar, mirrored from user_avatars.updated_at, null means no avatar';

CREATE INDEX IF NOT EXISTS idx_users_owner_tenant ON users (owner_tenant);

-- 外键的 SET NULL 动作需要按 current_tenant 反查引用行，索引避免删除租户时全表扫描
CREATE INDEX IF NOT EXISTS idx_users_current_tenant ON users (current_tenant);

-- 用户自定义头像：按 user_union_id 1:1 旁表保存二进制内容。
-- 不把 BYTEA 列加到 users 上：认证中间件在每个受保护请求上都会读取整行 users，
-- 头像字节会随每一次请求被读入内存；旁表让认证热路径保持轻量。
-- 重复上传按主键冲突覆盖同一行，故 user_union_id 既是主键也是外键。
CREATE TABLE IF NOT EXISTS user_avatars (
    user_union_id UUID PRIMARY KEY REFERENCES users (union_id) ON DELETE CASCADE,
    content BYTEA NOT NULL,
    content_type VARCHAR(64) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (octet_length(content) BETWEEN 1 AND 262144)
);

COMMENT ON COLUMN user_avatars.user_union_id IS 'the user owning the avatar, primary key and cascade delete with the user';
COMMENT ON COLUMN user_avatars.content IS 'the raw avatar bytes, at most 256 KiB';
COMMENT ON COLUMN user_avatars.content_type IS 'the content type sniffed at upload time (image/png, image/jpeg, image/webp)';
COMMENT ON COLUMN user_avatars.created_at IS 'the creation time of the avatar';
COMMENT ON COLUMN user_avatars.updated_at IS 'the last update time of the avatar, used as the version of the avatar bytes';

-- 租户邀请：把「已有账号」拉进某个租户指定用户组的凭据。
-- 与「创建用户即绑定归属」互补——账号保持自己的 owner_tenant，跨租户协作通过成员关系完成，
-- 因此不放开 username / email 的全局唯一约束。
--   code              兑换码，一次性使用；库内只存随机串本身（不落哈希：凭据短、用量小，
--                     且需要支持列表回显给管理员转达，落哈希会失去可转达性）
--   group_name        兑换后加入的用户组名（按邀请所属租户解析：本租户优先、其次共享内置组，
--                     与 UserGroupJoin 的解析规则一致；不在兑换时快照 group 主键，避免组被改归属后错绑）
--   invited_union_id  指定受邀账号；为空表示「持码即可兑换」
--   used_at/used_by   兑换痕迹，用于审计与防重用
CREATE TABLE IF NOT EXISTS tenant_invitations (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants (name) ON DELETE CASCADE,
    code VARCHAR(64) NOT NULL UNIQUE CHECK (code <> ''),
    group_name VARCHAR(32) NOT NULL CHECK (group_name <> ''),
    invited_union_id UUID,
    expires_at TIMESTAMPTZ,
    used_at TIMESTAMPTZ,
    used_by_union_id UUID,
    revoked_at TIMESTAMPTZ,
    created_by UUID NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tenant_invitations_tenant_name ON tenant_invitations (tenant_name);

COMMENT ON COLUMN tenant_invitations.tenant_name IS 'the tenant the invitee joins, cascade delete with the tenant';
COMMENT ON COLUMN tenant_invitations.code IS 'the one-time redemption code, shown to administrators for handover';
COMMENT ON COLUMN tenant_invitations.group_name IS 'the group the invitee joins after redeeming, resolved within tenant_name';
COMMENT ON COLUMN tenant_invitations.invited_union_id IS 'the designated invitee, null means anyone holding the code may redeem';
COMMENT ON COLUMN tenant_invitations.expires_at IS 'the expiry time, null means never expires';
COMMENT ON COLUMN tenant_invitations.used_at IS 'the redemption time, null means not redeemed yet';
COMMENT ON COLUMN tenant_invitations.used_by_union_id IS 'the account that redeemed the invitation';
COMMENT ON COLUMN tenant_invitations.revoked_at IS 'the revoke time set by an administrator, null means not revoked; revoked rows are kept for audit';
COMMENT ON COLUMN tenant_invitations.created_by IS 'the account that created the invitation';

CREATE TABLE IF NOT EXISTS user_password_resets (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    user_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE CASCADE,
    email VARCHAR(128) NOT NULL,
    token_hash CHAR(64) NOT NULL UNIQUE,
    expired_at TIMESTAMPTZ NOT NULL,
    used BOOLEAN NOT NULL DEFAULT false
);

CREATE INDEX idx_user_password_resets_user_union_id ON user_password_resets(user_union_id);

COMMENT ON COLUMN user_password_resets.id IS 'the primary key of the password reset record';
COMMENT ON COLUMN user_password_resets.created_at IS 'the creation time of the reset record';
COMMENT ON COLUMN user_password_resets.updated_at IS 'the last update time of the reset record';
COMMENT ON COLUMN user_password_resets.deleted_at IS 'the soft delete time of the reset record, null means not deleted';
COMMENT ON COLUMN user_password_resets.user_union_id IS 'the user requesting the password reset, cascade delete with the user';
COMMENT ON COLUMN user_password_resets.email IS 'the email requesting the password reset';
COMMENT ON COLUMN user_password_resets.token_hash IS 'the sha256 hex digest of the reset token, unique';
COMMENT ON COLUMN user_password_resets.expired_at IS 'the expiry time of the reset token';
COMMENT ON COLUMN user_password_resets.used IS 'whether the reset token has been used';

CREATE TABLE IF NOT EXISTS groups (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    owner_tenant VARCHAR(64) NOT NULL DEFAULT 'system' CHECK (owner_tenant <> ''),
    name VARCHAR(32) NOT NULL CHECK (name <> ''),
    description VARCHAR(256),
    builtin BOOLEAN NOT NULL DEFAULT false
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_groups_owner_tenant_name
    ON groups (owner_tenant, name);

CREATE INDEX IF NOT EXISTS idx_groups_owner_tenant
    ON groups (owner_tenant);

COMMENT ON COLUMN groups.id IS 'the primary key of the group';
COMMENT ON COLUMN groups.created_at IS 'the creation time of the group';
COMMENT ON COLUMN groups.updated_at IS 'the last update time of the group';
COMMENT ON COLUMN groups.owner_tenant IS 'the owning tenant of the group: system, a tenant, or * for shared builtin groups';
COMMENT ON COLUMN groups.name IS 'the name of the group, unique within its owning tenant';
COMMENT ON COLUMN groups.description IS 'the optional description of the group';
COMMENT ON COLUMN groups.builtin IS 'whether the group is builtin, builtin groups cannot be deleted, renamed or have their roles changed';

CREATE TABLE IF NOT EXISTS capturers (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    name VARCHAR(32) NOT NULL,
    version VARCHAR(32) NOT NULL
);

COMMENT ON COLUMN capturers.id IS 'the primary key of the capturer';
COMMENT ON COLUMN capturers.created_at IS 'the creation time of the capturer';
COMMENT ON COLUMN capturers.updated_at IS 'the last update time of the capturer';
COMMENT ON COLUMN capturers.tenant_name IS 'the tenant capturer belongs to';
COMMENT ON COLUMN capturers.name IS 'the name of the capturer';
COMMENT ON COLUMN capturers.version IS 'the version of the capturer';

CREATE UNIQUE INDEX IF NOT EXISTS uq_capturers_tenant_name_name_version
    ON capturers (tenant_name, name, version);

CREATE TABLE IF NOT EXISTS access_keys (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    user_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE CASCADE,
    enabled BOOLEAN NOT NULL DEFAULT true,
    access_key_id VARCHAR(32) NOT NULL UNIQUE,
    access_key_secret BYTEA NOT NULL,
    description VARCHAR(256),
    domains JSONB NOT NULL DEFAULT '["web"]'::jsonb,
    expired_at TIMESTAMPTZ,
    last_access_at TIMESTAMPTZ
);

COMMENT ON COLUMN access_keys.id IS 'the primary key of the access key';
COMMENT ON COLUMN access_keys.created_at IS 'the creation time of the access key';
COMMENT ON COLUMN access_keys.updated_at IS 'the last update time of the access key';
COMMENT ON COLUMN access_keys.user_union_id IS 'the owner user of the access key';
COMMENT ON COLUMN access_keys.enabled IS 'enable status of the access key';
COMMENT ON COLUMN access_keys.access_key_id IS 'the id of the access key';
COMMENT ON COLUMN access_keys.access_key_secret IS 'the secret key of the access key';
COMMENT ON COLUMN access_keys.description IS 'the optional description of the access key';
COMMENT ON COLUMN access_keys.domains IS 'the available domains of the access key: web for management API, reporter for capturer reporting';
COMMENT ON COLUMN access_keys.expired_at IS 'time to live of the access key, nil means no expired';
COMMENT ON COLUMN access_keys.last_access_at IS 'the time any user last use this access key to access service';

-- 访问密钥与租户的多对多绑定：密钥只在其绑定的租户内生效（web 与 reporter 两个领域共用）。
-- 以租户名称而非 id 关联：请求期直接按名称比较，且 tenants.name 已是唯一键。
CREATE TABLE IF NOT EXISTS access_key_tenants (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    access_key_id INT NOT NULL REFERENCES access_keys(id) ON DELETE CASCADE,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON UPDATE CASCADE ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_access_key_tenants_access_key_id_tenant_name
    ON access_key_tenants (access_key_id, tenant_name);

-- 支撑「某租户下有哪些密钥」的反向查询
CREATE INDEX IF NOT EXISTS idx_access_key_tenants_tenant_name
    ON access_key_tenants (tenant_name);

COMMENT ON COLUMN access_key_tenants.id IS 'the primary key of the access key tenant binding';
COMMENT ON COLUMN access_key_tenants.created_at IS 'the creation time of the binding';
COMMENT ON COLUMN access_key_tenants.updated_at IS 'the last update time of the binding';
COMMENT ON COLUMN access_key_tenants.access_key_id IS 'the bound access key, cascade delete with the access key';
COMMENT ON COLUMN access_key_tenants.tenant_name IS 'the only tenant where the access key takes effect';


-- 配置变更审计事件（config_change_events）：tenant_name 为空字符串表示平台级变更，
-- 非空表示该变更影响的租户（租户仅是事件的归属元数据，事件键仍为每 scope 单键）。
-- 每次配置变更总线成功广播后 best-effort 写入一行，供「配置同步」面板展示事件时间线
-- 与 24 小时变更计数；保留 30 天，由写入路径以低频惰性方式清理（不新增调度任务）。
CREATE TABLE IF NOT EXISTS config_change_events (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    scope VARCHAR(64) NOT NULL,
    tenant_name VARCHAR(32) NOT NULL DEFAULT '',
    change_key VARCHAR(256) NOT NULL DEFAULT '',
    revision BIGINT NOT NULL,
    source VARCHAR(128) NOT NULL,
    role VARCHAR(32) NOT NULL,
    reason VARCHAR(128) NOT NULL DEFAULT '',
    occurred_at TIMESTAMPTZ NOT NULL
);

-- 面板按「scope 等值 + 时间范围」倒序分页查询事件，故以 (scope, occurred_at DESC) 建索引；
-- 不带 scope 的全量时间线查询走 occurred_at 前缀列即可，无需额外索引。
CREATE INDEX IF NOT EXISTS idx_config_change_events_scope_time ON config_change_events (scope, occurred_at DESC);

-- 按租户筛选时间线：面板以 tenant_name 等值过滤后倒序分页，缺索引会退化为全表扫描。
CREATE INDEX IF NOT EXISTS idx_config_change_events_tenant_time ON config_change_events (tenant_name, occurred_at DESC);

COMMENT ON COLUMN config_change_events.id IS 'the primary key of the config change event';
COMMENT ON COLUMN config_change_events.created_at IS 'the creation time of the audit row';
COMMENT ON COLUMN config_change_events.updated_at IS 'the last update time of the audit row, reserved for gorm base model';
COMMENT ON COLUMN config_change_events.scope IS 'the config sync scope of the change: datasource, tagrule, rbac, apitree or ai';
COMMENT ON COLUMN config_change_events.tenant_name IS 'the affected tenant of the change, blank means a platform level change';
COMMENT ON COLUMN config_change_events.change_key IS 'the precise reconcile key of the change, empty means a full signal';
COMMENT ON COLUMN config_change_events.revision IS 'the etcd revision of the change event key after the put succeeded';
COMMENT ON COLUMN config_change_events.source IS 'the instance that published the change, in host-process form';
COMMENT ON COLUMN config_change_events.role IS 'the process role of the publisher, such as web or worker';
COMMENT ON COLUMN config_change_events.reason IS 'the reason of the change, used for audit and troubleshooting';
COMMENT ON COLUMN config_change_events.occurred_at IS 'the time the change was published to etcd';

CREATE TABLE IF NOT EXISTS rbac_policies (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ptype CHAR(1) NOT NULL,
    v0 VARCHAR(128) NOT NULL,
    v1 VARCHAR(512) NOT NULL,
    v2 VARCHAR(64) NOT NULL,
    v3 VARCHAR(64) NOT NULL DEFAULT '',
    v4 VARCHAR(16) NOT NULL DEFAULT '',
    v5 VARCHAR(64) NOT NULL DEFAULT ''
);

COMMENT ON COLUMN rbac_policies.id IS 'the primary key of the policy';
COMMENT ON COLUMN rbac_policies.created_at IS 'the creation time of the policy';
COMMENT ON COLUMN rbac_policies.updated_at IS 'the last update time of the policy';
COMMENT ON COLUMN rbac_policies.ptype IS 'the type of the policy, only ''p''(policy) and ''g''(group)';
COMMENT ON COLUMN rbac_policies.v0 IS 'p(group node group:<owner_tenant>/<name>) OR g(user union id)';
COMMENT ON COLUMN rbac_policies.v1 IS 'p(target object name) OR g(group node)';
COMMENT ON COLUMN rbac_policies.v2 IS 'p(action name) OR g(tenant)';
COMMENT ON COLUMN rbac_policies.v3 IS 'p(tenant) OR g(blank)';
COMMENT ON COLUMN rbac_policies.v4 IS 'reserved column for gorm-adapter, blank';
COMMENT ON COLUMN rbac_policies.v5 IS 'reserved column for gorm-adapter, blank';

CREATE UNIQUE INDEX IF NOT EXISTS uq_rbac_policies_ptype_v0_v1_v2_v3
    ON rbac_policies (ptype, v0, v1, v2, v3);

-- 支撑「某租户的成员」查询与用户可见性过滤
CREATE INDEX IF NOT EXISTS idx_rbac_policies_ptype_v2
    ON rbac_policies (ptype, v2);

CREATE TABLE IF NOT EXISTS rbac_policy_templates (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    target VARCHAR(512) NOT NULL,
    action VARCHAR(64) NOT NULL,
    scope VARCHAR(16) NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_rbac_policy_templates_target_action
    ON rbac_policy_templates (target, action);

COMMENT ON COLUMN rbac_policy_templates.id IS 'the primary key of the policy template';
COMMENT ON COLUMN rbac_policy_templates.created_at IS 'the creation time of the policy template';
COMMENT ON COLUMN rbac_policy_templates.updated_at IS 'the last update time of the policy template';
COMMENT ON COLUMN rbac_policy_templates.target IS 'the target object name of the policy template';
COMMENT ON COLUMN rbac_policy_templates.action IS 'the action name of the policy template';
COMMENT ON COLUMN rbac_policy_templates.scope IS 'the applicable scope of the policy template: system or tenant';

-- 角色（roles）：一组权限模板的集合，只用于写入期生成用户组的 p 行，不参与运行时鉴权。
CREATE TABLE IF NOT EXISTS roles (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    owner_tenant VARCHAR(64) NOT NULL DEFAULT 'system' CHECK (owner_tenant <> ''),
    name VARCHAR(32) NOT NULL CHECK (name <> ''),
    description VARCHAR(256) NOT NULL DEFAULT '',
    builtin BOOLEAN NOT NULL DEFAULT false
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_roles_owner_tenant_name
    ON roles (owner_tenant, name);

COMMENT ON COLUMN roles.id IS 'the primary key of the role';
COMMENT ON COLUMN roles.created_at IS 'the creation time of the role';
COMMENT ON COLUMN roles.updated_at IS 'the last update time of the role';
COMMENT ON COLUMN roles.owner_tenant IS 'the owning tenant of the role: system, a tenant, or * for shared roles';
COMMENT ON COLUMN roles.name IS 'the name of the role, unique within its owning tenant';
COMMENT ON COLUMN roles.description IS 'the optional description of the role';
COMMENT ON COLUMN roles.builtin IS 'whether the role is builtin, builtin roles cannot be modified through management APIs';

-- 角色权限（role_permissions）：角色到权限模板的关联，随角色或模板删除级联清理。
CREATE TABLE IF NOT EXISTS role_permissions (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    role_id INT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    template_id INT NOT NULL REFERENCES rbac_policy_templates(id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_role_permissions_role_id_template_id
    ON role_permissions (role_id, template_id);

COMMENT ON COLUMN role_permissions.id IS 'the primary key of the role permission';
COMMENT ON COLUMN role_permissions.created_at IS 'the creation time of the role permission';
COMMENT ON COLUMN role_permissions.updated_at IS 'the last update time of the role permission';
COMMENT ON COLUMN role_permissions.role_id IS 'the role id of the association, cascade delete with the role';
COMMENT ON COLUMN role_permissions.template_id IS 'the policy template id of the association, cascade delete with the template';

-- 用户组角色（group_roles）：用户组到角色的关联，随用户组或角色删除级联清理。
CREATE TABLE IF NOT EXISTS group_roles (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    group_id INT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    role_id INT NOT NULL REFERENCES roles(id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_group_roles_group_id_role_id
    ON group_roles (group_id, role_id);

COMMENT ON COLUMN group_roles.id IS 'the primary key of the group role association';
COMMENT ON COLUMN group_roles.created_at IS 'the creation time of the group role association';
COMMENT ON COLUMN group_roles.updated_at IS 'the last update time of the group role association';
COMMENT ON COLUMN group_roles.group_id IS 'the group id of the association, cascade delete with the group';
COMMENT ON COLUMN group_roles.role_id IS 'the role id of the association, cascade delete with the role';

CREATE TABLE IF NOT EXISTS notification_channels (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    name VARCHAR(128) NOT NULL,
    type VARCHAR(32) NOT NULL CHECK (type <> ''),
    enabled BOOLEAN NOT NULL DEFAULT true,
    config BYTEA,
    description VARCHAR(256) NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_notification_channels_tenant_name
    ON notification_channels (tenant_name, name);

CREATE INDEX IF NOT EXISTS idx_notification_channels_tenant
    ON notification_channels (tenant_name);

COMMENT ON COLUMN notification_channels.id IS 'the primary key of the notification channel';
COMMENT ON COLUMN notification_channels.created_at IS 'the creation time of the notification channel';
COMMENT ON COLUMN notification_channels.updated_at IS 'the last update time of the notification channel';
COMMENT ON COLUMN notification_channels.tenant_name IS 'the tenant the notification channel belongs to';
COMMENT ON COLUMN notification_channels.name IS 'the unique name of the notification channel within its tenant';
COMMENT ON COLUMN notification_channels.type IS 'the channel type key, e.g. email or webhook';
COMMENT ON COLUMN notification_channels.enabled IS 'is the notification channel enabled';
COMMENT ON COLUMN notification_channels.config IS 'the channel configuration (JSON text, may contain credentials), encrypted at rest as BYTEA';
COMMENT ON COLUMN notification_channels.description IS 'the optional description of the notification channel';

CREATE TABLE IF NOT EXISTS notification_targets (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    name VARCHAR(128) NOT NULL,
    channel_id INT NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
    type VARCHAR(32) NOT NULL CHECK (type <> ''),
    enabled BOOLEAN NOT NULL DEFAULT true,
    config BYTEA,
    language VARCHAR(32) NOT NULL DEFAULT '',
    description VARCHAR(256) NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_notification_targets_tenant_name
    ON notification_targets (tenant_name, name);

CREATE INDEX IF NOT EXISTS idx_notification_targets_tenant
    ON notification_targets (tenant_name);

CREATE INDEX IF NOT EXISTS idx_notification_targets_channel_id
    ON notification_targets (channel_id);

COMMENT ON COLUMN notification_targets.id IS 'the primary key of the notification target';
COMMENT ON COLUMN notification_targets.created_at IS 'the creation time of the notification target';
COMMENT ON COLUMN notification_targets.updated_at IS 'the last update time of the notification target';
COMMENT ON COLUMN notification_targets.tenant_name IS 'the tenant the notification target belongs to';
COMMENT ON COLUMN notification_targets.name IS 'the unique name of the notification target within its tenant';
COMMENT ON COLUMN notification_targets.channel_id IS 'the notification channel id the target belongs to';
COMMENT ON COLUMN notification_targets.type IS 'the snapshot of the channel type key, e.g. email or webhook';
COMMENT ON COLUMN notification_targets.enabled IS 'is the notification target enabled';
COMMENT ON COLUMN notification_targets.config IS 'the target configuration in JSON text, e.g. the recipient email or webhook url, encrypted at rest as BYTEA';
COMMENT ON COLUMN notification_targets.language IS 'the target-preferred message language, empty means the platform default';
COMMENT ON COLUMN notification_targets.description IS 'the optional description of the notification target';

CREATE TABLE IF NOT EXISTS notification_groups (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    name VARCHAR(128) NOT NULL,
    is_default BOOLEAN NOT NULL DEFAULT false,
    description VARCHAR(256) NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_notification_groups_tenant_name
    ON notification_groups (tenant_name, name);

CREATE UNIQUE INDEX IF NOT EXISTS uq_notification_groups_tenant_default
    ON notification_groups (tenant_name) WHERE is_default;

COMMENT ON COLUMN notification_groups.id IS 'the primary key of the notification group';
COMMENT ON COLUMN notification_groups.created_at IS 'the creation time of the notification group';
COMMENT ON COLUMN notification_groups.updated_at IS 'the last update time of the notification group';
COMMENT ON COLUMN notification_groups.tenant_name IS 'the tenant the notification group belongs to';
COMMENT ON COLUMN notification_groups.name IS 'the unique name of the notification group within its tenant';
COMMENT ON COLUMN notification_groups.is_default IS 'whether the group is the default group of the tenant, at most one default group per tenant';
COMMENT ON COLUMN notification_groups.description IS 'the optional description of the notification group';

CREATE TABLE IF NOT EXISTS notification_group_targets (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    group_id INT NOT NULL REFERENCES notification_groups(id) ON DELETE CASCADE,
    target_id INT NOT NULL REFERENCES notification_targets(id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_notification_group_targets_group_target
    ON notification_group_targets (group_id, target_id);

CREATE INDEX IF NOT EXISTS idx_notification_group_targets_target_id
    ON notification_group_targets (target_id);

COMMENT ON COLUMN notification_group_targets.id IS 'the primary key of the group target association';
COMMENT ON COLUMN notification_group_targets.created_at IS 'the creation time of the group target association';
COMMENT ON COLUMN notification_group_targets.updated_at IS 'the last update time of the group target association';
COMMENT ON COLUMN notification_group_targets.group_id IS 'the notification group id of the association';
COMMENT ON COLUMN notification_group_targets.target_id IS 'the notification target id of the association';

CREATE TABLE IF NOT EXISTS notification_records (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    event_type VARCHAR(32) NOT NULL CHECK (event_type <> ''),
    event_id BIGINT NOT NULL,
    group_id INT NOT NULL DEFAULT 0,
    target_id INT NOT NULL,
    channel_id INT NOT NULL DEFAULT 0,
    channel_type VARCHAR(32) NOT NULL CHECK (channel_type <> ''),
    status VARCHAR(16) NOT NULL CHECK (status <> ''),
    error TEXT NOT NULL DEFAULT '',
    message_id VARCHAR(128) NOT NULL DEFAULT '',
    payload TEXT NOT NULL DEFAULT '',
    notified_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_notification_records_event_target
    ON notification_records (event_type, event_id, target_id);

CREATE INDEX IF NOT EXISTS idx_notification_records_tenant_created_at
    ON notification_records (tenant_name, created_at);

CREATE INDEX IF NOT EXISTS idx_notification_records_channel_id
    ON notification_records (channel_id);

COMMENT ON COLUMN notification_records.id IS 'the primary key of the notification record';
COMMENT ON COLUMN notification_records.created_at IS 'the creation time of the notification record';
COMMENT ON COLUMN notification_records.updated_at IS 'the last update time of the notification record';
COMMENT ON COLUMN notification_records.tenant_name IS 'the tenant the notification record belongs to';
COMMENT ON COLUMN notification_records.event_type IS 'the event type identifying what event the notification record''s event id refers to, e.g. tag event';
COMMENT ON COLUMN notification_records.event_id IS 'the tag event id that triggered the notification';
COMMENT ON COLUMN notification_records.group_id IS 'the notification group id at the sending time, 0 means not bound';
COMMENT ON COLUMN notification_records.target_id IS 'the notification target id, unique together with event_id';
COMMENT ON COLUMN notification_records.channel_id IS 'the channel id that sent the notification';
COMMENT ON COLUMN notification_records.channel_type IS 'the snapshot of the channel type key at the sending time';
COMMENT ON COLUMN notification_records.status IS 'the delivery status of the notification: pending/success/failed';
COMMENT ON COLUMN notification_records.error IS 'the error message when the delivery failed, empty on success';
COMMENT ON COLUMN notification_records.message_id IS 'the message id returned by the channel';
COMMENT ON COLUMN notification_records.payload IS 'the snapshot of the notification payload in JSON text';
COMMENT ON COLUMN notification_records.notified_at IS 'the actual delivery time of the notification, null means not delivered yet';

CREATE TABLE IF NOT EXISTS notification_templates (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    event VARCHAR(64) NOT NULL CHECK (event <> ''),
    channel_type VARCHAR(32) NOT NULL CHECK (channel_type <> ''),
    language VARCHAR(32) NOT NULL,
    title TEXT NOT NULL,
    content TEXT NOT NULL,
    source VARCHAR(16) NOT NULL DEFAULT 'default' CHECK (source <> ''),
    description VARCHAR(256) NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_notification_templates_tenant_event_channel_language
    ON notification_templates (tenant_name, event, channel_type, language);

CREATE INDEX IF NOT EXISTS idx_notification_templates_tenant
    ON notification_templates (tenant_name);

COMMENT ON COLUMN notification_templates.id IS 'the primary key of the notification template';
COMMENT ON COLUMN notification_templates.created_at IS 'the creation time of the notification template';
COMMENT ON COLUMN notification_templates.updated_at IS 'the last update time of the notification template';
COMMENT ON COLUMN notification_templates.deleted_at IS 'the soft delete time of the notification template, null means not deleted';
COMMENT ON COLUMN notification_templates.tenant_name IS 'the tenant the notification template belongs to';
COMMENT ON COLUMN notification_templates.event IS 'the event type key the template renders for, e.g. tag event record';
COMMENT ON COLUMN notification_templates.channel_type IS 'the channel type key the template applies to, * means all channels';
COMMENT ON COLUMN notification_templates.language IS 'the language the template is written in, * means all languages';
COMMENT ON COLUMN notification_templates.title IS 'the go text/template title template rendered against the event payload';
COMMENT ON COLUMN notification_templates.content IS 'the go text/template content template rendered against the event payload';
COMMENT ON COLUMN notification_templates.source IS 'the source of the template: default (built-in) or override (user-customized)';
COMMENT ON COLUMN notification_templates.description IS 'the optional description of the notification template';

CREATE TABLE IF NOT EXISTS tag_event_rules (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    -- 规则主体：规则即主体，一个规则只绑定一个（模型, 维度, 维度值, 细分开关）组合，
    -- 主体创建后不可变；item 为空表示该维度值不限，事件按实际维度值分实例。
    model VARCHAR(255) NOT NULL CHECK (model <> ''),
    dimension VARCHAR(128) NOT NULL CHECK (dimension <> ''),
    item VARCHAR(255) NOT NULL DEFAULT '',
    subdivide_client_id BOOLEAN NOT NULL DEFAULT false,
    subdivide_user_id BOOLEAN NOT NULL DEFAULT false,
    name VARCHAR(255) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT true,
    notification_group_id INT REFERENCES notification_groups(id) ON DELETE SET NULL,
    notification_target_id INT REFERENCES notification_targets(id) ON DELETE SET NULL,
    match_all BOOLEAN NOT NULL DEFAULT false,
    description VARCHAR(256) NOT NULL,
    suppress_window BIGINT NOT NULL DEFAULT 3600000000000
);

-- 同租户同主体唯一：模型 / 维度 / 维度值 / 两个细分开关完全相同即视为同一主体，
-- 需要更换主体时只能新建规则（接口层据此返回冲突，此处为库侧兜底）。
CREATE UNIQUE INDEX IF NOT EXISTS uq_tag_event_rules_tenant_subject
    ON tag_event_rules (tenant_name, model, dimension, item, subdivide_client_id, subdivide_user_id);

COMMENT ON COLUMN tag_event_rules.id IS 'the primary key of the tag event rule';
COMMENT ON COLUMN tag_event_rules.created_at IS 'the creation time of the tag event rule';
COMMENT ON COLUMN tag_event_rules.updated_at IS 'the last update time of the tag event rule';
COMMENT ON COLUMN tag_event_rules.tenant_name IS 'the tenant the tag event rule belongs to';
COMMENT ON COLUMN tag_event_rules.model IS 'the target model type key of the rule subject, required and immutable after creation, e.g. zhongkuisec.com/zhongkui/internal/models/network.HttpTransport';
COMMENT ON COLUMN tag_event_rules.dimension IS 'the tag dimension type of the rule subject, required and immutable after creation: tag_summings expands one request across dimensions, e.g. fpTcpClientSig';
COMMENT ON COLUMN tag_event_rules.item IS 'the concrete value of the rule subject dimension, empty means every value of that dimension so events are split by the actual value; immutable after creation';
COMMENT ON COLUMN tag_event_rules.subdivide_client_id IS 'whether the event instances of the rule are subdivided by the client identity axis; false means no grouping on that axis; immutable after creation';
COMMENT ON COLUMN tag_event_rules.subdivide_user_id IS 'whether the event instances of the rule are subdivided by the user identity axis; false means no grouping on that axis; immutable after creation';
COMMENT ON COLUMN tag_event_rules.name IS 'the unique name of the tag event rule';
COMMENT ON COLUMN tag_event_rules.enabled IS 'enable status of the tag event rule';
COMMENT ON COLUMN tag_event_rules.notification_group_id IS 'the bound notification group id, null means not bound and the default group of the tenant is used';
COMMENT ON COLUMN tag_event_rules.notification_target_id IS 'the directly-bound notification target id, null means not bound; used to notify a single target without a group';
COMMENT ON COLUMN tag_event_rules.match_all IS 'whether all conditions must match to trigger the event; false (default) means any condition matches';
COMMENT ON COLUMN tag_event_rules.suppress_window IS 'the suppression window in nanoseconds of the rule, one alert per subject instance within the window, 0 means no suppression';
COMMENT ON COLUMN tag_event_rules.description IS 'the optional description of the tag event rule';

CREATE TABLE IF NOT EXISTS tag_event_conditions (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tag_event_rule_id INT NOT NULL REFERENCES tag_event_rules(id) ON DELETE CASCADE,
    name VARCHAR(255) NOT NULL,
    "window" BIGINT NOT NULL,
    threshold INT NOT NULL,
    expression VARCHAR(1024) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT true,
    description VARCHAR(256) NOT NULL
);

COMMENT ON COLUMN tag_event_conditions.id IS 'the primary key of the tag event condition';
COMMENT ON COLUMN tag_event_conditions.created_at IS 'the creation time of the tag event condition';
COMMENT ON COLUMN tag_event_conditions.updated_at IS 'the last update time of the tag event condition';
COMMENT ON COLUMN tag_event_conditions.tag_event_rule_id IS 'the tag event rule this condition belongs to; the rule subject (model / dimension / item / subdivision switches) lives on that rule';
COMMENT ON COLUMN tag_event_conditions.name IS 'the unique name of the tag event condition';
COMMENT ON COLUMN tag_event_conditions."window" IS 'the time window of the condition';
COMMENT ON COLUMN tag_event_conditions.threshold IS 'the threshold of the condition';
COMMENT ON COLUMN tag_event_conditions.expression IS 'the boolean expression of tag names in the condition';
COMMENT ON COLUMN tag_event_conditions.enabled IS 'enable status of the condition';
COMMENT ON COLUMN tag_event_conditions.description IS 'the optional description of the tag event condition';

-- 规则版本快照：只快照规则头与条件集合。规则主体（model / dimension / item / 两个细分开关）
-- 创建后不可变，故不进入版本快照；回滚只恢复规则头与条件集合。
CREATE TABLE IF NOT EXISTS tag_event_rule_versions (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    rule_id INT NOT NULL REFERENCES tag_event_rules(id) ON DELETE CASCADE,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    version INT NOT NULL,
    name VARCHAR(255) NOT NULL,
    match_all BOOLEAN NOT NULL DEFAULT false,
    description VARCHAR(256) NOT NULL DEFAULT '',
    conditions TEXT NOT NULL,
    suppress_window BIGINT NOT NULL DEFAULT 3600000000000
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_tag_event_rule_versions_rule_id_version
    ON tag_event_rule_versions (rule_id, version);

CREATE INDEX IF NOT EXISTS idx_tag_event_rule_versions_rule_id
    ON tag_event_rule_versions (rule_id);

COMMENT ON COLUMN tag_event_rule_versions.id IS 'the primary key of the tag event rule version';
COMMENT ON COLUMN tag_event_rule_versions.created_at IS 'the creation time of the tag event rule version';
COMMENT ON COLUMN tag_event_rule_versions.updated_at IS 'the last update time of the tag event rule version';
COMMENT ON COLUMN tag_event_rule_versions.rule_id IS 'the tag event rule this version belongs to';
COMMENT ON COLUMN tag_event_rule_versions.tenant_name IS 'the tenant of the tag event rule at the snapshot time';
COMMENT ON COLUMN tag_event_rule_versions.version IS 'the incremental version number of the tag event rule, starting from 1';
COMMENT ON COLUMN tag_event_rule_versions.name IS 'the name of the tag event rule at the snapshot time';
COMMENT ON COLUMN tag_event_rule_versions.match_all IS 'whether all conditions must match to trigger the event at the snapshot time; false (default) means any condition matches';
COMMENT ON COLUMN tag_event_rule_versions.description IS 'the description of the tag event rule at the snapshot time';
COMMENT ON COLUMN tag_event_rule_versions.conditions IS 'the JSON text snapshot of all condition business fields at the snapshot time; the immutable rule subject is not part of the snapshot';
COMMENT ON COLUMN tag_event_rule_versions.suppress_window IS 'the suppression window in nanoseconds of the rule at the snapshot time, 0 means no suppression';

CREATE TABLE IF NOT EXISTS tag_event_records (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    rule_id INT NOT NULL REFERENCES tag_event_rules(id) ON DELETE CASCADE,
    rule_name VARCHAR(255) NOT NULL,
    match_all BOOLEAN NOT NULL DEFAULT false,
    dedup_key CHAR(64) NOT NULL,
    status VARCHAR(16) NOT NULL CHECK (status <> ''),
    detected_at TIMESTAMPTZ NOT NULL
);

COMMENT ON COLUMN tag_event_records.id IS 'the primary key of the tag event record';
COMMENT ON COLUMN tag_event_records.created_at IS 'the creation time of the tag event record';
COMMENT ON COLUMN tag_event_records.updated_at IS 'the last update time of the tag event record';
COMMENT ON COLUMN tag_event_records.tenant_name IS 'the tenant the tag event record belongs to';
COMMENT ON COLUMN tag_event_records.rule_id IS 'the tag event rule that triggered the tag event record';
COMMENT ON COLUMN tag_event_records.rule_name IS 'the name of the tag event rule at the trigger time';
COMMENT ON COLUMN tag_event_records.match_all IS 'whether all conditions must match to trigger the event';
COMMENT ON COLUMN tag_event_records.dedup_key IS 'the sha256 hex suppression fingerprint of the event, tenant + rule id + sorted hit group keys';
COMMENT ON COLUMN tag_event_records.status IS 'the status of the tag event record: pending/alerting/suppressed/closed';
COMMENT ON COLUMN tag_event_records.detected_at IS 'the detection time of the tag event record';

CREATE INDEX IF NOT EXISTS idx_tag_event_records_dedup_key_created_at
    ON tag_event_records (dedup_key, created_at);

CREATE INDEX IF NOT EXISTS idx_tag_event_records_rule_id
    ON tag_event_records (rule_id);

CREATE INDEX IF NOT EXISTS idx_tag_event_records_status_created_at
    ON tag_event_records (status, created_at);

CREATE TABLE IF NOT EXISTS tag_event_record_hits (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tag_event_record_id BIGINT NOT NULL REFERENCES tag_event_records(id) ON DELETE CASCADE,
    condition_id INT NOT NULL,
    condition_name VARCHAR(255) NOT NULL,
    model VARCHAR(255) NOT NULL CHECK (model <> ''),
    dimension VARCHAR(128) NOT NULL CHECK (dimension <> ''),
    item VARCHAR(255) NOT NULL DEFAULT '',
    -- 命中分组的标识值：恒非空，未提取到标识或该条件未按对应轴细分时写 anonymous。
    client_id VARCHAR(255) NOT NULL DEFAULT 'anonymous' CHECK (client_id <> ''),
    user_id VARCHAR(255) NOT NULL DEFAULT 'anonymous' CHECK (user_id <> ''),
    count BIGINT NOT NULL,
    threshold INT NOT NULL,
    "window" BIGINT NOT NULL,
    ids JSONB DEFAULT '[]'
);

COMMENT ON COLUMN tag_event_record_hits.id IS 'the primary key of the tag event record hit';
COMMENT ON COLUMN tag_event_record_hits.created_at IS 'the creation time of the tag event record hit';
COMMENT ON COLUMN tag_event_record_hits.updated_at IS 'the last update time of the tag event record hit';
COMMENT ON COLUMN tag_event_record_hits.tag_event_record_id IS 'the tag event record this hit belongs to';
COMMENT ON COLUMN tag_event_record_hits.condition_id IS 'the id of the tag event condition that produced the hit';
COMMENT ON COLUMN tag_event_record_hits.condition_name IS 'the name of the tag event condition at the trigger time';
COMMENT ON COLUMN tag_event_record_hits.model IS 'the target model type key of the hit condition, always filled from the condition';
COMMENT ON COLUMN tag_event_record_hits.dimension IS 'the tag dimension type of the hit condition, always filled from the condition';
COMMENT ON COLUMN tag_event_record_hits.item IS 'the concrete value of the triggered hit group; empty when the condition does not narrow the dimension value';
COMMENT ON COLUMN tag_event_record_hits.client_id IS 'the client identity of the hit group; always non-empty, anonymous when the identity was not extracted or the condition is not subdivided by the client identity axis';
COMMENT ON COLUMN tag_event_record_hits.user_id IS 'the user identity of the hit group; always non-empty, anonymous when the identity was not extracted or the condition is not subdivided by the user identity axis';
COMMENT ON COLUMN tag_event_record_hits.count IS 'the hit count of the condition within the window';
COMMENT ON COLUMN tag_event_record_hits.threshold IS 'the threshold of the condition';
COMMENT ON COLUMN tag_event_record_hits."window" IS 'the time window of the condition in nanoseconds';
COMMENT ON COLUMN tag_event_record_hits.ids IS 'the JSONB array of the original record ids of the hit group, aggregated and deduplicated by the detection query';

CREATE INDEX IF NOT EXISTS idx_tag_event_record_hits_tag_event_record_id
    ON tag_event_record_hits (tag_event_record_id);

CREATE TABLE IF NOT EXISTS tag_rules (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    name VARCHAR(128) NOT NULL,
    description VARCHAR(512) NOT NULL DEFAULT '',
    model VARCHAR(255) NOT NULL CHECK (model <> ''),
    -- 规则类别：tag 普通标签规则，client_identity / user_identity 两类身份提取规则。
    -- kind 创建后不可变；身份规则在同一（租户, 模型, kind）内至多一条，见部分唯一索引
    -- uq_tag_rules_tenant_name_model_kind。
    kind VARCHAR(32) NOT NULL DEFAULT 'tag' CHECK (kind <> ''),
    rego TEXT NOT NULL,
    reveal_fields JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled BOOLEAN NOT NULL DEFAULT true,
    CONSTRAINT uq_tag_rules_tenant_name_model_name UNIQUE (tenant_name, model, name)
);

-- 身份规则唯一性：同一租户在同一模型下，每类身份规则至多一条。标签规则仍按
-- (tenant_name, model, name) 唯一（同一模型可有多条不同名的标签规则），故部分唯一索引排除 kind = 'tag'。
CREATE UNIQUE INDEX IF NOT EXISTS uq_tag_rules_tenant_name_model_kind
    ON tag_rules (tenant_name, model, kind)
    WHERE kind <> 'tag';

COMMENT ON COLUMN tag_rules.id IS 'the primary key of the tag rule';
COMMENT ON COLUMN tag_rules.created_at IS 'the creation time of the tag rule';
COMMENT ON COLUMN tag_rules.updated_at IS 'the last update time of the tag rule';
COMMENT ON COLUMN tag_rules.tenant_name IS 'the tenant the tag rule belongs to';
COMMENT ON COLUMN tag_rules.name IS 'the unique name of the rule within its group';
COMMENT ON COLUMN tag_rules.description IS 'the description of the rule';
COMMENT ON COLUMN tag_rules.model IS 'the target model type key, e.g. zhongkuisec.com/zhongkui/internal/models/network.HttpTransport';
COMMENT ON COLUMN tag_rules.kind IS 'the rule kind: tag for tag rules, client_identity / user_identity for identity extraction rules; immutable after creation';
COMMENT ON COLUMN tag_rules.rego IS 'the rego rule source, contract: package zk producing tags set';
COMMENT ON COLUMN tag_rules.reveal_fields IS 'the field names the rule may read via crypto.reveal, authorized per operator plaintext permission at write time';
COMMENT ON COLUMN tag_rules.enabled IS 'is the rule enabled';

CREATE TABLE IF NOT EXISTS tag_rule_versions (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    rule_id INT NOT NULL REFERENCES tag_rules(id) ON DELETE CASCADE,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    version INT NOT NULL,
    name VARCHAR(128) NOT NULL,
    description VARCHAR(512) NOT NULL DEFAULT '',
    model VARCHAR(255) NOT NULL CHECK (model <> ''),
    rego TEXT NOT NULL,
    CONSTRAINT uq_tag_rule_versions_rule_id_version UNIQUE (rule_id, version)
);

CREATE INDEX IF NOT EXISTS idx_tag_rule_versions_rule_id
    ON tag_rule_versions (rule_id);

COMMENT ON COLUMN tag_rule_versions.id IS 'the primary key of the tag rule version';
COMMENT ON COLUMN tag_rule_versions.created_at IS 'the creation time of the tag rule version';
COMMENT ON COLUMN tag_rule_versions.updated_at IS 'the last update time of the tag rule version';
COMMENT ON COLUMN tag_rule_versions.rule_id IS 'the tag rule this version belongs to';
COMMENT ON COLUMN tag_rule_versions.tenant_name IS 'the tenant of the tag rule at the snapshot time';
COMMENT ON COLUMN tag_rule_versions.version IS 'the incremental version number of the rule, starting from 1';
COMMENT ON COLUMN tag_rule_versions.name IS 'the name of the rule at the snapshot time';
COMMENT ON COLUMN tag_rule_versions.description IS 'the description of the rule at the snapshot time';
COMMENT ON COLUMN tag_rule_versions.model IS 'the target model type key at the snapshot time';
COMMENT ON COLUMN tag_rule_versions.rego IS 'the rego rule source at the snapshot time';

CREATE TABLE IF NOT EXISTS tag_rule_samples (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    model VARCHAR(255) NOT NULL CHECK (model <> ''),
    name VARCHAR(128) NOT NULL,
    input JSONB NOT NULL,
    description VARCHAR(512) NOT NULL DEFAULT '',
    CONSTRAINT uq_tag_rule_samples_tenant_name_model_name UNIQUE (tenant_name, model, name)
);

COMMENT ON COLUMN tag_rule_samples.id IS 'the primary key of the tag rule sample';
COMMENT ON COLUMN tag_rule_samples.created_at IS 'the creation time of the tag rule sample';
COMMENT ON COLUMN tag_rule_samples.updated_at IS 'the last update time of the tag rule sample';
COMMENT ON COLUMN tag_rule_samples.tenant_name IS 'the tenant the tag rule sample belongs to';
COMMENT ON COLUMN tag_rule_samples.model IS 'the target model type key, e.g. zhongkuisec.com/zhongkui/internal/models/network.HttpTransport';
COMMENT ON COLUMN tag_rule_samples.name IS 'the unique name of the sample within the tenant and the model';
COMMENT ON COLUMN tag_rule_samples.input IS 'the sample input document, a JSON serialization of the target model instance';
COMMENT ON COLUMN tag_rule_samples.description IS 'the description of the sample';

CREATE TABLE IF NOT EXISTS datasources (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    name VARCHAR(128) NOT NULL,
    type VARCHAR(16) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT true,
    config BYTEA,
    description VARCHAR(256) NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_datasources_tenant_name ON datasources (tenant_name, name);
CREATE INDEX IF NOT EXISTS idx_datasources_tenant ON datasources (tenant_name);

COMMENT ON COLUMN datasources.id IS 'the primary key of the datasource';
COMMENT ON COLUMN datasources.created_at IS 'the creation time of the datasource';
COMMENT ON COLUMN datasources.updated_at IS 'the last update time of the datasource';
COMMENT ON COLUMN datasources.tenant_name IS 'the tenant the datasource belongs to';
COMMENT ON COLUMN datasources.name IS 'the unique name of the datasource within its tenant, used as the bare-name vtable';
COMMENT ON COLUMN datasources.type IS 'the datasource type key, e.g. redis or mysql';
COMMENT ON COLUMN datasources.enabled IS 'is the datasource enabled';
COMMENT ON COLUMN datasources.config IS 'the connection config (JSON text, may contain credentials), encrypted at rest as BYTEA';
COMMENT ON COLUMN datasources.description IS 'the optional description of the datasource';

CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS knowledge_documents (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    title VARCHAR(256) NOT NULL,
    content BYTEA,
    chunk_count INT NOT NULL DEFAULT 0,
    hash CHAR(64) NOT NULL DEFAULT '',
    format VARCHAR(16) NOT NULL DEFAULT 'markdown',
    original_name VARCHAR(256) NOT NULL DEFAULT '',
    object_key VARCHAR(512) NOT NULL DEFAULT '',
    size_bytes BIGINT NOT NULL DEFAULT 0,
    status VARCHAR(16) NOT NULL DEFAULT 'ready' CHECK (status <> ''),
    parse_error TEXT NOT NULL DEFAULT '',
    use_count INT NOT NULL DEFAULT 0,
    last_used_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_knowledge_documents_tenant
    ON knowledge_documents (tenant_name);

COMMENT ON COLUMN knowledge_documents.id IS 'the primary key of the knowledge document';
COMMENT ON COLUMN knowledge_documents.created_at IS 'the creation time of the knowledge document';
COMMENT ON COLUMN knowledge_documents.updated_at IS 'the last update time of the knowledge document';
COMMENT ON COLUMN knowledge_documents.deleted_at IS 'the soft delete time of the knowledge document, null means not deleted';
COMMENT ON COLUMN knowledge_documents.tenant_name IS 'the tenant the knowledge document belongs to';
COMMENT ON COLUMN knowledge_documents.title IS 'the title of the knowledge document';
COMMENT ON COLUMN knowledge_documents.content IS 'the full content of the knowledge document, stored encrypted with the crypto serializer, null when empty';
COMMENT ON COLUMN knowledge_documents.chunk_count IS 'the number of chunks the document is split into';
COMMENT ON COLUMN knowledge_documents.hash IS 'the keyed HMAC-SHA256 hex digest of the document content, used to detect stale chunk indexes';
COMMENT ON COLUMN knowledge_documents.format IS 'the source format of the document, its values come from the enum class documentFormat';
COMMENT ON COLUMN knowledge_documents.original_name IS 'the original file name of an imported document, empty for manually entered documents';
COMMENT ON COLUMN knowledge_documents.object_key IS 'the S3 object key of the source file, empty for manually entered documents';
COMMENT ON COLUMN knowledge_documents.size_bytes IS 'the byte size of the source file, 0 for manually entered documents';
COMMENT ON COLUMN knowledge_documents.status IS 'the processing status of the document, its values come from the enum class knowledgeDocStatus';
COMMENT ON COLUMN knowledge_documents.parse_error IS 'the reason of a parse failure, empty on success or for manually entered documents';
COMMENT ON COLUMN knowledge_documents.use_count IS 'the number of times the document has been recalled by retrieval, one increment per retrieval hitting any of its chunks, default 0';
COMMENT ON COLUMN knowledge_documents.last_used_at IS 'the last time the document was recalled by retrieval, null when never used';

CREATE TABLE IF NOT EXISTS knowledge_chunks (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    document_id INT NOT NULL REFERENCES knowledge_documents(id) ON DELETE CASCADE,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    chunk_index INT NOT NULL,
    heading_path BYTEA,
    content BYTEA,
    embedding vector(1536) NOT NULL,
    search tsvector NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_knowledge_chunks_tenant_document
    ON knowledge_chunks (tenant_name, document_id);

CREATE INDEX IF NOT EXISTS idx_knowledge_chunks_embedding
    ON knowledge_chunks USING hnsw (embedding vector_cosine_ops);

CREATE INDEX IF NOT EXISTS idx_knowledge_chunks_search
    ON knowledge_chunks USING gin (search);

COMMENT ON COLUMN knowledge_chunks.id IS 'the primary key of the knowledge chunk';
COMMENT ON COLUMN knowledge_chunks.created_at IS 'the creation time of the knowledge chunk';
COMMENT ON COLUMN knowledge_chunks.updated_at IS 'the last update time of the knowledge chunk';
COMMENT ON COLUMN knowledge_chunks.document_id IS 'the owning knowledge document id, cascade delete with the document';
COMMENT ON COLUMN knowledge_chunks.tenant_name IS 'the tenant the knowledge chunk belongs to';
COMMENT ON COLUMN knowledge_chunks.chunk_index IS 'the index of the chunk within the document, starting from 0';
COMMENT ON COLUMN knowledge_chunks.heading_path IS 'the heading path of the chunk within the document, used for citation traceability, stored encrypted with the crypto serializer, null when empty';
COMMENT ON COLUMN knowledge_chunks.content IS 'the content of the chunk, stored encrypted with the crypto serializer';
COMMENT ON COLUMN knowledge_chunks.embedding IS 'the vectorized representation of the chunk content for similarity retrieval';
COMMENT ON COLUMN knowledge_chunks.search IS 'the full-text search representation of the chunk content';

CREATE TABLE IF NOT EXISTS agent_sessions (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    user_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE CASCADE,
    title VARCHAR(256) NOT NULL DEFAULT '',
    target_model VARCHAR(255) NOT NULL DEFAULT 'none' CHECK (target_model <> ''),
    status VARCHAR(16) NOT NULL DEFAULT 'active' CHECK (status <> ''),
    agent_kind VARCHAR(32) NOT NULL DEFAULT 'knowledge' CHECK (agent_kind <> ''),
    origin VARCHAR(16) NOT NULL DEFAULT 'chat' CHECK (origin <> ''),
    review_valve VARCHAR(16) NOT NULL DEFAULT 'each' CHECK (review_valve <> ''),
    summary BYTEA,
    message_seq BIGINT NOT NULL DEFAULT 0,
    summary_upto_seq BIGINT NOT NULL DEFAULT 0,
    pending_interrupt_id VARCHAR(256) NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_agent_sessions_list
    ON agent_sessions (tenant_name, user_union_id, updated_at DESC) WHERE deleted_at IS NULL AND status = 'active';

COMMENT ON COLUMN agent_sessions.id IS 'the primary key of the agent session';
COMMENT ON COLUMN agent_sessions.created_at IS 'the creation time of the agent session';
COMMENT ON COLUMN agent_sessions.updated_at IS 'the last update time of the agent session';
COMMENT ON COLUMN agent_sessions.deleted_at IS 'the soft delete time of the agent session, null means not deleted';
COMMENT ON COLUMN agent_sessions.tenant_name IS 'the tenant the agent session belongs to';
COMMENT ON COLUMN agent_sessions.user_union_id IS 'the owning user union id for cross-user isolation, a foreign key cascade deleted with the user';
COMMENT ON COLUMN agent_sessions.title IS 'the title of the agent session, defaulting to a summary of the first user message';
COMMENT ON COLUMN agent_sessions.target_model IS 'the default slot of the session (flash/standard/advanced), empty means resolving through the agent.defaultSlot parameter';
COMMENT ON COLUMN agent_sessions.status IS 'the status of the agent session, default active';
COMMENT ON COLUMN agent_sessions.agent_kind IS 'the agent kind the session belongs to, e.g. knowledge or rego';
COMMENT ON COLUMN agent_sessions.origin IS 'the origin of the session, chat for assistant conversations or periodic_report for internal periodic report runs';
COMMENT ON COLUMN agent_sessions.review_valve IS 'the review valve of the session (each/auto/none), composed with the evaluated audit level to decide whether a client tool call needs manual approval';
COMMENT ON COLUMN agent_sessions.summary IS 'the rolling summary of the session, compressing the messages already folded into it, stored encrypted with the crypto serializer, null when none';
COMMENT ON COLUMN agent_sessions.summary_upto_seq IS 'the session-local seq of the last message covered by the rolling summary, 0 means nothing is summarized yet';
COMMENT ON COLUMN agent_sessions.message_seq IS 'the maximum message seq allocated within the session, used for atomic seq allocation';
COMMENT ON COLUMN agent_sessions.pending_interrupt_id IS 'the root interrupt id currently pending on the session (the ADK resume key), empty when nothing is pending';

-- Agent 技能（agent_skills）：须先于 agent_messages 建表，使后者的 skill_id 可直接内联外键。
CREATE TABLE IF NOT EXISTS agent_skills (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    source VARCHAR(16) NOT NULL DEFAULT 'custom' CHECK (source <> ''),
    name VARCHAR(64) NOT NULL,
    description VARCHAR(256) NOT NULL DEFAULT '',
    content BYTEA,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    periodic_capable BOOLEAN NOT NULL DEFAULT false,
    input_fields JSONB NOT NULL DEFAULT '[]',
    fixed_fields JSONB NOT NULL DEFAULT '{}'
);

CREATE INDEX IF NOT EXISTS idx_agent_skills_tenant
    ON agent_skills (tenant_name);

CREATE INDEX IF NOT EXISTS idx_agent_skills_source
    ON agent_skills (source);

CREATE UNIQUE INDEX IF NOT EXISTS uq_agent_skills_tenant_name
    ON agent_skills (tenant_name, name) WHERE deleted_at IS NULL;

COMMENT ON COLUMN agent_skills.id IS 'the primary key of the agent skill';
COMMENT ON COLUMN agent_skills.created_at IS 'the creation time of the agent skill';
COMMENT ON COLUMN agent_skills.updated_at IS 'the last update time of the agent skill';
COMMENT ON COLUMN agent_skills.deleted_at IS 'the soft delete time of the agent skill, null means not deleted';
COMMENT ON COLUMN agent_skills.tenant_name IS 'the tenant the agent skill belongs to, cascade delete with the tenant';
COMMENT ON COLUMN agent_skills.source IS 'the source of the agent skill, custom or builtin; builtin rows live in the system tenant and are read-only';
COMMENT ON COLUMN agent_skills.name IS 'the name of the agent skill, unique among the not deleted skills of the same tenant';
COMMENT ON COLUMN agent_skills.description IS 'the plaintext description of the agent skill';
COMMENT ON COLUMN agent_skills.content IS 'the content of the agent skill, stored encrypted with the crypto serializer; null for builtin skills whose content comes from the code registry';
COMMENT ON COLUMN agent_skills.enabled IS 'whether the agent skill is enabled';
COMMENT ON COLUMN agent_skills.periodic_capable IS 'whether the agent skill can run periodically and produce scheduled reports, provided by the user';
COMMENT ON COLUMN agent_skills.input_fields IS 'the structured input fields JSON provided by the user, an empty array when the skill needs no input';
COMMENT ON COLUMN agent_skills.fixed_fields IS 'the free-form fixed parameter JSON object provided by the user, keys mapped to arbitrary JSON values preserving their original types, an empty object when the skill has no fixed parameters';

CREATE TABLE IF NOT EXISTS agent_messages (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    session_id BIGINT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    user_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE CASCADE,
    seq BIGINT NOT NULL,
    role VARCHAR(16) NOT NULL CHECK (role <> ''),
    message_kind VARCHAR(16) NOT NULL DEFAULT 'chat' CHECK (message_kind <> ''),
    payload BYTEA,
    content BYTEA,
    draft_json BYTEA,
    citations_json BYTEA,
    prompt_tokens INT NOT NULL DEFAULT 0,
    completion_tokens INT NOT NULL DEFAULT 0,
    total_tokens INT NOT NULL DEFAULT 0,
    elapsed_ms BIGINT NOT NULL DEFAULT 0,
    phase VARCHAR(16) NOT NULL DEFAULT 'none' CHECK (phase <> ''),
    skill_id BIGINT REFERENCES agent_skills(id) ON DELETE SET NULL,
    skill_name VARCHAR(64) NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_agent_messages_session_seq
    ON agent_messages (session_id, user_union_id, seq);

COMMENT ON COLUMN agent_messages.id IS 'the primary key of the agent message';
COMMENT ON COLUMN agent_messages.created_at IS 'the creation time of the agent message';
COMMENT ON COLUMN agent_messages.updated_at IS 'the last update time of the agent message';
COMMENT ON COLUMN agent_messages.session_id IS 'the owning agent session id, cascade delete with the session';
COMMENT ON COLUMN agent_messages.tenant_name IS 'the tenant the agent message belongs to';
COMMENT ON COLUMN agent_messages.user_union_id IS 'the owning user union id for cross-user isolation, a foreign key cascade deleted with the user';
COMMENT ON COLUMN agent_messages.seq IS 'the monotonically increasing seq of the message within its session (starting from 1), unique together with session_id and user_union_id, used as the consistent ordering key for reads, cursors and summarization';
COMMENT ON COLUMN agent_messages.role IS 'the role of the message, e.g. user, assistant or system';
COMMENT ON COLUMN agent_messages.message_kind IS 'the eino message representation carried by payload: chat (*schema.Message) or responses (*schema.AgenticMessage), default chat';
COMMENT ON COLUMN agent_messages.payload IS 'the eino native message JSON (chat or responses representation), stored encrypted with the crypto serializer, null for legacy rows';
COMMENT ON COLUMN agent_messages.content IS 'the content of the message, stored encrypted with the crypto serializer';
COMMENT ON COLUMN agent_messages.draft_json IS 'the draft payload of the assistant reply, e.g. intermediate tool-call states, stored encrypted with the crypto serializer, null when not applicable';
COMMENT ON COLUMN agent_messages.citations_json IS 'the citation source list of the assistant reply, stored encrypted with the crypto serializer, null when not applicable';
COMMENT ON COLUMN agent_messages.prompt_tokens IS 'the sum of prompt tokens over all model calls of this assistant reply, 0 for user messages or when the provider returns no usage';
COMMENT ON COLUMN agent_messages.completion_tokens IS 'the sum of completion tokens over all model calls of this assistant reply, 0 for user messages or when the provider returns no usage';
COMMENT ON COLUMN agent_messages.total_tokens IS 'the sum of total tokens over all model calls of this assistant reply, 0 for user messages or when the provider returns no usage';
COMMENT ON COLUMN agent_messages.elapsed_ms IS 'the total elapsed time in milliseconds of this assistant reply (from the run start to the done item), 0 for user messages';
COMMENT ON COLUMN agent_messages.phase IS 'the terminal lifecycle phase of the run that produced this assistant message (done/failed/cancelled) or suspended while an ask_user questionnaire is awaiting the answers, none while the run is still in flight or for user/tool messages; the column is always a member of the agentRunPhase enum class (not null with default none), and the render layer derives the interrupted/cancelled notice from it rather than keeping such text in the content';
COMMENT ON COLUMN agent_messages.skill_id IS 'the agent skill id selected for this turn (agent_skills.id, restricted by a foreign key with ON DELETE SET NULL), null when no skill was selected; the skill is anchored per turn rather than per session, so different turns of the same session may select different skills; only set on user messages';
COMMENT ON COLUMN agent_messages.skill_name IS 'the skill name snapshot captured when this turn was created, empty when no skill was selected; stored as a snapshot (not a live join) so historical bubbles still show the skill that was actually used after the skill is renamed, disabled or deleted; only set on user messages';

-- Agent 会话交互（agent_interactions）：审批 / 问卷 / 下一步等业务交互各落一行，供刷新后重建
-- 交互卡片与续跑映射；与助手消息（agent_messages）通过 message_id 关联，交互随会话级联删除。
CREATE TABLE IF NOT EXISTS agent_interactions (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    user_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE CASCADE,
    session_id BIGINT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    message_id BIGINT NOT NULL DEFAULT 0,
    seq BIGINT NOT NULL,
    kind VARCHAR(16) NOT NULL CHECK (kind <> ''),
    status VARCHAR(16) NOT NULL DEFAULT 'pending' CHECK (status <> ''),
    payload BYTEA
);

CREATE INDEX IF NOT EXISTS idx_agent_interactions_session_seq
    ON agent_interactions (session_id, seq);
CREATE INDEX IF NOT EXISTS idx_agent_interactions_message_id
    ON agent_interactions (message_id);

COMMENT ON COLUMN agent_interactions.id IS 'the primary key of the agent interaction';
COMMENT ON COLUMN agent_interactions.created_at IS 'the creation time of the agent interaction';
COMMENT ON COLUMN agent_interactions.updated_at IS 'the last update time of the agent interaction';
COMMENT ON COLUMN agent_interactions.tenant_name IS 'the tenant the agent interaction belongs to';
COMMENT ON COLUMN agent_interactions.user_union_id IS 'the owning user union id for cross-user isolation, a foreign key cascade deleted with the user';
COMMENT ON COLUMN agent_interactions.session_id IS 'the owning agent session id, cascade delete with the session';
COMMENT ON COLUMN agent_interactions.message_id IS 'the assistant message id (agent_messages.id) the interaction is attached to, 0 means not bound';
COMMENT ON COLUMN agent_interactions.seq IS 'the monotonically increasing seq of the interaction within its session (starting from 1), defining the real generation order';
COMMENT ON COLUMN agent_interactions.kind IS 'the interaction kind: approval, questionnaire or next_steps';
COMMENT ON COLUMN agent_interactions.status IS 'the interaction lifecycle status: pending, answered or cancelled';
COMMENT ON COLUMN agent_interactions.payload IS 'the interaction business payload JSON (approval calls and decisions / questionnaire questions and answers / next steps), stored encrypted with the crypto serializer';

CREATE TABLE IF NOT EXISTS agent_session_compactions (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    session_id BIGINT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    user_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE CASCADE,
    upto_seq BIGINT NOT NULL DEFAULT 0,
    summary BYTEA,
    reason VARCHAR(16) NOT NULL DEFAULT '',
    tokens_before INT NOT NULL DEFAULT 0,
    tokens_before_estimated BOOLEAN NOT NULL DEFAULT FALSE,
    budget_tokens INT NOT NULL DEFAULT 0,
    folded_count INT NOT NULL DEFAULT 0,
    tokens_after INT NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_agent_session_compactions_session
    ON agent_session_compactions (session_id, user_union_id, upto_seq);

COMMENT ON COLUMN agent_session_compactions.id IS 'the primary key of the compaction checkpoint';
COMMENT ON COLUMN agent_session_compactions.created_at IS 'the creation time of the compaction checkpoint';
COMMENT ON COLUMN agent_session_compactions.updated_at IS 'the last update time of the compaction checkpoint';
COMMENT ON COLUMN agent_session_compactions.tenant_name IS 'the tenant the compaction checkpoint belongs to';
COMMENT ON COLUMN agent_session_compactions.session_id IS 'the owning agent session id, cascade delete with the session';
COMMENT ON COLUMN agent_session_compactions.user_union_id IS 'the owning user union id for cross-user isolation, a foreign key cascade deleted with the user';
COMMENT ON COLUMN agent_session_compactions.upto_seq IS 'the context start bound (summary_upto_seq snapshot) after this advance, monotonically increasing within a session';
COMMENT ON COLUMN agent_session_compactions.summary IS 'the full rolling summary after this advance, stored encrypted with the crypto serializer, used to restore an earlier start bound on rollback';
COMMENT ON COLUMN agent_session_compactions.reason IS 'the reason that advanced the summary: rolling, auto or manual';
COMMENT ON COLUMN agent_session_compactions.tokens_before IS 'the context token usage right before this advance: the last real measurement when available, otherwise the estimated usage of the window messages; whether it is rendered is decided by the read path, independently of its value';
COMMENT ON COLUMN agent_session_compactions.tokens_before_estimated IS 'whether tokens_before is an estimate (window message estimation used when the session never received a usage frame), so the read path can label it as estimated instead of measured';
COMMENT ON COLUMN agent_session_compactions.budget_tokens IS 'the context budget in effect when this advance happened (capacity x budget ratio minus overhead and reserves), so the panel can compare tokens_before against the budget that triggered it; 0 means the advance was not budget-planned (manual compaction)';
COMMENT ON COLUMN agent_session_compactions.folded_count IS 'the number of messages folded into the rolling summary by this advance, always the real count for all reasons (rolling/auto/manual)';
COMMENT ON COLUMN agent_session_compactions.tokens_after IS 'the estimated context token usage right after this advance (before minus the folded content plus the new summary); filled for auto/manual compactions, 0 means no estimate (rolling advances and failed estimations)';

CREATE TABLE IF NOT EXISTS agent_memories (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    user_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE CASCADE,
    agent_kind VARCHAR(32) NOT NULL CHECK (agent_kind <> ''),
    session_id BIGINT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    kind VARCHAR(16) NOT NULL DEFAULT 'fact' CHECK (kind <> ''),
    title VARCHAR(256) NOT NULL DEFAULT '',
    content BYTEA NOT NULL,
    embedding vector(1536) NOT NULL,
    search tsvector NOT NULL DEFAULT '',
    hash CHAR(64) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'active' CHECK (status <> ''),
    use_count INT NOT NULL DEFAULT 0,
    last_used_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_agent_memories_tenant_kind
    ON agent_memories (tenant_name, user_union_id, agent_kind, session_id);

CREATE INDEX IF NOT EXISTS idx_agent_memories_embedding
    ON agent_memories USING hnsw (embedding vector_cosine_ops);

CREATE INDEX IF NOT EXISTS idx_agent_memories_search
    ON agent_memories USING gin (search);

CREATE UNIQUE INDEX IF NOT EXISTS uq_agent_memories_scope_hash
    ON agent_memories (tenant_name, user_union_id, agent_kind, session_id, hash);

COMMENT ON COLUMN agent_memories.id IS 'the primary key of the agent memory';
COMMENT ON COLUMN agent_memories.created_at IS 'the creation time of the agent memory';
COMMENT ON COLUMN agent_memories.updated_at IS 'the last update time of the agent memory';
COMMENT ON COLUMN agent_memories.deleted_at IS 'the soft delete time of the agent memory, null means not deleted';
COMMENT ON COLUMN agent_memories.tenant_name IS 'the tenant the agent memory belongs to';
COMMENT ON COLUMN agent_memories.user_union_id IS 'the owning user union id for cross-user isolation, a foreign key cascade deleted with the user';
COMMENT ON COLUMN agent_memories.agent_kind IS 'the agent kind the memory belongs to, e.g. knowledge or rego';
COMMENT ON COLUMN agent_memories.session_id IS 'the originating agent session id (a real foreign key, cascade delete with the session, no sentinel), the isolation dimension for retrieval and uniqueness (visible only within its originating session)';
COMMENT ON COLUMN agent_memories.kind IS 'the category of the memory, e.g. fact, preference, decision or artifact';
COMMENT ON COLUMN agent_memories.title IS 'the one-line title of the memory';
COMMENT ON COLUMN agent_memories.content IS 'the body of the memory, stored encrypted with the crypto serializer';
COMMENT ON COLUMN agent_memories.embedding IS 'the vectorized representation of the memory content for similarity retrieval';
COMMENT ON COLUMN agent_memories.search IS 'the full-text search representation of the memory content';
COMMENT ON COLUMN agent_memories.hash IS 'the keyed HMAC-SHA256 hex digest of the normalized memory content, used for exact deduplication';
COMMENT ON COLUMN agent_memories.status IS 'the status of the memory, e.g. active or archived';
COMMENT ON COLUMN agent_memories.use_count IS 'the number of times the memory has been recalled by retrieval, default 0';
COMMENT ON COLUMN agent_memories.last_used_at IS 'the last time the memory was recalled by retrieval, null when never used';

CREATE TABLE IF NOT EXISTS agent_runs (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    user_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE CASCADE,
    session_id BIGINT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    status VARCHAR(16) NOT NULL DEFAULT 'pending' CHECK (status <> ''),
    pending_calls BYTEA,
    citations BYTEA,
    slot VARCHAR(255) NOT NULL CHECK (slot <> ''),
    anchor_message_id BIGINT NOT NULL DEFAULT 0,
    checkpoint_id VARCHAR(64) NOT NULL DEFAULT '',
    block_watermark INT NOT NULL DEFAULT 0,
    reopened_from_id BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_agent_runs_claim
    ON agent_runs (session_id, tenant_name, user_union_id, id DESC);

COMMENT ON COLUMN agent_runs.id IS 'the primary key of the agent run';
COMMENT ON COLUMN agent_runs.created_at IS 'the creation time of the agent run';
COMMENT ON COLUMN agent_runs.updated_at IS 'the last update time of the agent run';
COMMENT ON COLUMN agent_runs.deleted_at IS 'the soft delete time of the agent run, null means not deleted';
COMMENT ON COLUMN agent_runs.tenant_name IS 'the tenant the agent run belongs to';
COMMENT ON COLUMN agent_runs.user_union_id IS 'the owning user union id for cross-user isolation, a foreign key cascade deleted with the user';
COMMENT ON COLUMN agent_runs.session_id IS 'the owning agent session id of the run (a real foreign key, cascade delete with the session, no sentinel)';
COMMENT ON COLUMN agent_runs.status IS 'the status of the run, its values come from the enum class agentRunStatus';
COMMENT ON COLUMN agent_runs.pending_calls IS 'the pending tool call list JSON (callID, api id, arguments and the synthesized request descriptor), stored encrypted with the crypto serializer, null when not applicable';
COMMENT ON COLUMN agent_runs.citations IS 'the retrieval citation list JSON at the moment of suspension, stored encrypted with the crypto serializer, null when not applicable';
COMMENT ON COLUMN agent_runs.slot IS 'the model slot of the run (flash/standard/advanced)';
COMMENT ON COLUMN agent_runs.anchor_message_id IS 'the questionnaire anchor assistant message id of the run (agent_messages.id), which carries the questionnaire payload and the final answer of that turn, 0 when the suspension is not questionnaire-driven';
COMMENT ON COLUMN agent_runs.checkpoint_id IS 'the eino checkpoint key of the suspended run, empty when checkpoints are disabled or for legacy runs';
COMMENT ON COLUMN agent_runs.block_watermark IS 'the highest output block sequence number already assigned to this run, so blocks continue from it after a process restart instead of being renumbered';
COMMENT ON COLUMN agent_runs.reopened_from_id IS 'the id of the already consumed agent run this row was reopened from, used for auditing only, 0 when the row is not a reopened run';

CREATE TABLE IF NOT EXISTS agent_checkpoints (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    checkpoint_id VARCHAR(64) NOT NULL,
    payload BYTEA
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_agent_checkpoints_checkpoint_id
    ON agent_checkpoints (checkpoint_id);

COMMENT ON COLUMN agent_checkpoints.id IS 'the primary key of the agent checkpoint';
COMMENT ON COLUMN agent_checkpoints.created_at IS 'the creation time of the agent checkpoint';
COMMENT ON COLUMN agent_checkpoints.updated_at IS 'the last update time of the agent checkpoint';
COMMENT ON COLUMN agent_checkpoints.checkpoint_id IS 'the eino checkpoint key (a UUID assigned per run), referenced by agent_runs.checkpoint_id';
COMMENT ON COLUMN agent_checkpoints.payload IS 'the engine-side serialized graph run snapshot (preferred on resume), stored encrypted with the crypto serializer';

CREATE TABLE IF NOT EXISTS llm_models (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    name VARCHAR(64) NOT NULL,
    kind VARCHAR(16) NOT NULL CHECK (kind <> ''),
    api_mode VARCHAR(16) NOT NULL DEFAULT 'chat' CHECK (api_mode <> ''),
    base_url VARCHAR(512) NOT NULL DEFAULT '',
    api_key BYTEA,
    model VARCHAR(128) NOT NULL DEFAULT '',
    timeout_seconds INT NOT NULL DEFAULT 0,
    temperature DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_tokens INT NOT NULL DEFAULT 0,
    context_tokens INT NOT NULL DEFAULT 0,
    dimensions INT NOT NULL DEFAULT 0,
    enabled BOOLEAN NOT NULL DEFAULT true,
    description VARCHAR(512) NOT NULL DEFAULT '',
    extra_body TEXT,
    thinking_field VARCHAR(64),
    thinking_on_value VARCHAR(256),
    thinking_off_value VARCHAR(256)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_llm_models_name ON llm_models (name);
CREATE INDEX IF NOT EXISTS idx_llm_models_kind ON llm_models (kind);

COMMENT ON COLUMN llm_models.id IS 'the primary key of the llm model';
COMMENT ON COLUMN llm_models.created_at IS 'the creation time of the llm model';
COMMENT ON COLUMN llm_models.updated_at IS 'the last update time of the llm model';
COMMENT ON COLUMN llm_models.deleted_at IS 'the soft delete time of the llm model, null means not deleted';
COMMENT ON COLUMN llm_models.name IS 'the globally unique local name of the llm model';
COMMENT ON COLUMN llm_models.kind IS 'the kind of the llm model, chat or embedding';
COMMENT ON COLUMN llm_models.api_mode IS 'the API mode of the model endpoint: chat (Chat Completions, default) or responses (Response API); responses is only valid for chat models';
COMMENT ON COLUMN llm_models.base_url IS 'the base address of the model endpoint (OpenAI compatible API)';
COMMENT ON COLUMN llm_models.api_key IS 'the credential of the model endpoint, encrypted at rest as BYTEA';
COMMENT ON COLUMN llm_models.model IS 'the vendor-side model name, e.g. gpt-4o-mini';
COMMENT ON COLUMN llm_models.timeout_seconds IS 'the timeout in seconds of a single request, 0 means the caller default';
COMMENT ON COLUMN llm_models.temperature IS 'the sampling temperature within [0, 2], only meaningful for chat models';
COMMENT ON COLUMN llm_models.max_tokens IS 'the maximum number of tokens per generation, only meaningful for chat models';
COMMENT ON COLUMN llm_models.context_tokens IS 'the context window capacity in tokens, only meaningful for chat models; the agent reads it to compute the context usage ratio and decide auto-compaction, 0 means unconfigured';
COMMENT ON COLUMN llm_models.dimensions IS 'the vector dimensions, only meaningful for embedding models';
COMMENT ON COLUMN llm_models.enabled IS 'is the llm model enabled, disabled models cannot be bound to a slot';
COMMENT ON COLUMN llm_models.description IS 'the optional description of the llm model';
COMMENT ON COLUMN llm_models.extra_body IS 'the extra request body merged into every chat request of this model, a JSON object string acting as the generic escape hatch for vendor-specific fields';
COMMENT ON COLUMN llm_models.thinking_field IS 'the request field name of the thinking toggle, e.g. enable_thinking, only meaningful for chat models';
COMMENT ON COLUMN llm_models.thinking_on_value IS 'the JSON value written to thinking_field when thinking is on, e.g. true';
COMMENT ON COLUMN llm_models.thinking_off_value IS 'the JSON value written to thinking_field when thinking is off, e.g. false; the model supports the thinking toggle when thinking_field, thinking_on_value and thinking_off_value are all set';

CREATE TABLE IF NOT EXISTS llm_bindings (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    slot VARCHAR(16) NOT NULL CHECK (slot <> ''),
    model_id BIGINT NOT NULL REFERENCES llm_models(id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_llm_bindings_slot ON llm_bindings (slot);
CREATE INDEX IF NOT EXISTS idx_llm_bindings_model_id ON llm_bindings (model_id);

COMMENT ON COLUMN llm_bindings.id IS 'the primary key of the llm slot binding';
COMMENT ON COLUMN llm_bindings.created_at IS 'the creation time of the llm slot binding';
COMMENT ON COLUMN llm_bindings.updated_at IS 'the last update time of the llm slot binding';
COMMENT ON COLUMN llm_bindings.slot IS 'the bound slot, one of flash, standard, advanced or embedding, unique';
COMMENT ON COLUMN llm_bindings.model_id IS 'the bound llm model id, deletion of a bound model is restricted';

CREATE TABLE IF NOT EXISTS agent_params (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    key VARCHAR(128) NOT NULL,
    value TEXT NOT NULL DEFAULT '',
    default_value TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_agent_params_key ON agent_params (key);

COMMENT ON COLUMN agent_params.id IS 'the primary key of the agent parameter';
COMMENT ON COLUMN agent_params.created_at IS 'the creation time of the agent parameter';
COMMENT ON COLUMN agent_params.updated_at IS 'the last update time of the agent parameter';
COMMENT ON COLUMN agent_params.key IS 'the parameter key, dot-separated, e.g. agent.systemPrompt, declared by the in-code parameter registry';
COMMENT ON COLUMN agent_params.value IS 'the effective value of the parameter, interpreted by the kind declared in the in-code registry';
COMMENT ON COLUMN agent_params.default_value IS 'the factory value of the parameter, seeded by the migrate fixtures and never written through any API path';

CREATE TABLE IF NOT EXISTS mcp_servers (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    name VARCHAR(64) NOT NULL,
    transport VARCHAR(32) NOT NULL CHECK (transport <> ''),
    url VARCHAR(512) NOT NULL DEFAULT '',
    headers BYTEA,
    timeout_seconds INT NOT NULL DEFAULT 0,
    enabled BOOLEAN NOT NULL DEFAULT true,
    description VARCHAR(512) NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_mcp_servers_name ON mcp_servers (name);
CREATE INDEX IF NOT EXISTS idx_mcp_servers_transport ON mcp_servers (transport);

COMMENT ON COLUMN mcp_servers.id IS 'the primary key of the mcp server';
COMMENT ON COLUMN mcp_servers.created_at IS 'the creation time of the mcp server';
COMMENT ON COLUMN mcp_servers.updated_at IS 'the last update time of the mcp server';
COMMENT ON COLUMN mcp_servers.deleted_at IS 'the soft delete time of the mcp server, null means not deleted';
COMMENT ON COLUMN mcp_servers.name IS 'the globally unique local name of the mcp server';
COMMENT ON COLUMN mcp_servers.transport IS 'the remote transport of the mcp server, streamable_http or sse';
COMMENT ON COLUMN mcp_servers.url IS 'the address of the mcp endpoint (http/https)';
COMMENT ON COLUMN mcp_servers.headers IS 'the request headers as a JSON object string, encrypted at rest as BYTEA';
COMMENT ON COLUMN mcp_servers.timeout_seconds IS 'the timeout in seconds of a single request, 0 means the caller default';
COMMENT ON COLUMN mcp_servers.enabled IS 'is the mcp server enabled, a disabled server and all its tools are not assembled';
COMMENT ON COLUMN mcp_servers.description IS 'the optional description of the mcp server';

CREATE TABLE IF NOT EXISTS llm_tools (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    name VARCHAR(128) NOT NULL,
    source VARCHAR(16) NOT NULL CHECK (source <> ''),
    mcp_server_id BIGINT REFERENCES mcp_servers(id) ON DELETE CASCADE,
    remote_name VARCHAR(128) NOT NULL DEFAULT '',
    description VARCHAR(512) NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT false
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_llm_tools_name ON llm_tools (name);
CREATE INDEX IF NOT EXISTS idx_llm_tools_source ON llm_tools (source);
CREATE INDEX IF NOT EXISTS idx_llm_tools_mcp_server_id ON llm_tools (mcp_server_id);

COMMENT ON COLUMN llm_tools.id IS 'the primary key of the llm tool';
COMMENT ON COLUMN llm_tools.created_at IS 'the creation time of the llm tool';
COMMENT ON COLUMN llm_tools.updated_at IS 'the last update time of the llm tool';
COMMENT ON COLUMN llm_tools.deleted_at IS 'the soft delete time of the llm tool, null means not deleted';
COMMENT ON COLUMN llm_tools.name IS 'the globally unique agent-facing name of the llm tool';
COMMENT ON COLUMN llm_tools.source IS 'the source of the llm tool, builtin or mcp';
COMMENT ON COLUMN llm_tools.mcp_server_id IS 'the owning mcp server id, non-null when source is mcp and null when builtin';
COMMENT ON COLUMN llm_tools.remote_name IS 'the tool name on the mcp server side, empty for builtin tools';
COMMENT ON COLUMN llm_tools.description IS 'the description cache for listing, empty for builtin tools whose text comes from i18n';
COMMENT ON COLUMN llm_tools.enabled IS 'is the llm tool enabled, default false and a disabled tool is not assembled';

CREATE TABLE IF NOT EXISTS llm_tool_tenant_blacklists (
    id SERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tool_id INT NOT NULL REFERENCES llm_tools(id) ON DELETE CASCADE,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_llm_tool_tenant_blacklists_tool_tenant
    ON llm_tool_tenant_blacklists (tool_id, tenant_name);
CREATE INDEX IF NOT EXISTS idx_llm_tool_tenant_blacklists_tenant_name
    ON llm_tool_tenant_blacklists (tenant_name);

COMMENT ON COLUMN llm_tool_tenant_blacklists.id IS 'the primary key of the tool tenant blacklist entry';
COMMENT ON COLUMN llm_tool_tenant_blacklists.created_at IS 'the creation time of the tool tenant blacklist entry';
COMMENT ON COLUMN llm_tool_tenant_blacklists.updated_at IS 'the last update time of the tool tenant blacklist entry';
COMMENT ON COLUMN llm_tool_tenant_blacklists.tool_id IS 'the restricted llm tool id, unique together with tenant_name';
COMMENT ON COLUMN llm_tool_tenant_blacklists.tenant_name IS 'the blacklisted tenant name, unique together with tool_id';

CREATE TABLE IF NOT EXISTS periodic_report_plans (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    name VARCHAR(128) NOT NULL,
    description VARCHAR(512) NOT NULL DEFAULT '',
    skill_id BIGINT NOT NULL REFERENCES agent_skills(id) ON DELETE RESTRICT,
    cron_spec VARCHAR(64) NOT NULL,
    input_values JSONB NOT NULL DEFAULT '{}',
    enabled BOOLEAN DEFAULT true,
    user_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE CASCADE,
    retention_days INT NOT NULL DEFAULT 90,
    expires_at TIMESTAMPTZ,
    next_run_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_periodic_report_plans_tenant_name
    ON periodic_report_plans (tenant_name);

CREATE INDEX IF NOT EXISTS idx_periodic_report_plans_skill_id
    ON periodic_report_plans (skill_id);

CREATE INDEX IF NOT EXISTS idx_periodic_report_plans_dispatch
    ON periodic_report_plans (enabled, next_run_at) WHERE deleted_at IS NULL;

COMMENT ON COLUMN periodic_report_plans.id IS 'the primary key of the periodic report plan';
COMMENT ON COLUMN periodic_report_plans.created_at IS 'the creation time of the periodic report plan';
COMMENT ON COLUMN periodic_report_plans.updated_at IS 'the last update time of the periodic report plan';
COMMENT ON COLUMN periodic_report_plans.deleted_at IS 'the soft delete time of the periodic report plan, null means not deleted';
COMMENT ON COLUMN periodic_report_plans.tenant_name IS 'the tenant the periodic report plan belongs to, cascade delete with the tenant';
COMMENT ON COLUMN periodic_report_plans.name IS 'the name of the periodic report plan';
COMMENT ON COLUMN periodic_report_plans.description IS 'the description of the periodic report plan';
COMMENT ON COLUMN periodic_report_plans.skill_id IS 'the agent skill id the periodic report plan runs, restricted by a foreign key';
COMMENT ON COLUMN periodic_report_plans.cron_spec IS 'the cron expression that triggers the periodic report plan';
COMMENT ON COLUMN periodic_report_plans.input_values IS 'the skill input values JSON object keyed by input field name';
COMMENT ON COLUMN periodic_report_plans.enabled IS 'whether the periodic report plan is enabled, default true';
COMMENT ON COLUMN periodic_report_plans.user_union_id IS 'the owning user union id of the periodic report plan';
COMMENT ON COLUMN periodic_report_plans.retention_days IS 'the number of days generated reports are retained, default 90';
COMMENT ON COLUMN periodic_report_plans.expires_at IS 'the expiration time of the periodic report plan, null means it never expires';
COMMENT ON COLUMN periodic_report_plans.next_run_at IS 'the next scheduled run time of the periodic report plan, null means pending dispatcher calculation';

CREATE TABLE IF NOT EXISTS periodic_report_runs (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    plan_id BIGINT NOT NULL REFERENCES periodic_report_plans(id) ON DELETE CASCADE,
    trigger_at TIMESTAMPTZ NOT NULL,
    status VARCHAR(16) NOT NULL CHECK (status <> ''),
    object_key VARCHAR(512) NOT NULL DEFAULT '',
    title VARCHAR(256) NOT NULL DEFAULT '',
    size_bytes BIGINT NOT NULL DEFAULT 0,
    error VARCHAR(2048) NOT NULL DEFAULT '',
    session_id BIGINT REFERENCES agent_sessions(id) ON DELETE SET NULL,
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_periodic_report_runs_plan_id_trigger_at
    ON periodic_report_runs (plan_id, trigger_at) WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_periodic_report_runs_plan_id
    ON periodic_report_runs (plan_id);

CREATE INDEX IF NOT EXISTS idx_periodic_report_runs_status
    ON periodic_report_runs (status);

COMMENT ON COLUMN periodic_report_runs.id IS 'the primary key of the periodic report run';
COMMENT ON COLUMN periodic_report_runs.created_at IS 'the creation time of the periodic report run';
COMMENT ON COLUMN periodic_report_runs.updated_at IS 'the last update time of the periodic report run';
COMMENT ON COLUMN periodic_report_runs.deleted_at IS 'the soft delete time of the periodic report run, null means not deleted';
COMMENT ON COLUMN periodic_report_runs.tenant_name IS 'the tenant the periodic report run belongs to';
COMMENT ON COLUMN periodic_report_runs.plan_id IS 'the periodic report plan id that triggered this run';
COMMENT ON COLUMN periodic_report_runs.trigger_at IS 'the trigger time point of the run, unique per plan among not deleted rows';
COMMENT ON COLUMN periodic_report_runs.status IS 'the status of the run, its values come from the enum class periodicReportRunStatus';
COMMENT ON COLUMN periodic_report_runs.object_key IS 'the object storage key of the generated report, empty when no output';
COMMENT ON COLUMN periodic_report_runs.title IS 'the title of the generated report';
COMMENT ON COLUMN periodic_report_runs.size_bytes IS 'the byte size of the generated report';
COMMENT ON COLUMN periodic_report_runs.error IS 'the failure reason of the run, empty when succeeded';
COMMENT ON COLUMN periodic_report_runs.session_id IS 'the dedicated agent session id of this run, null when not created yet';
COMMENT ON COLUMN periodic_report_runs.started_at IS 'the actual start time of the run, null when not started yet';
COMMENT ON COLUMN periodic_report_runs.finished_at IS 'the finish time of the run, null when not finished yet';

CREATE TABLE IF NOT EXISTS periodic_report_plan_watches (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ,
    user_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE CASCADE,
    tenant_name VARCHAR(32) NOT NULL REFERENCES tenants(name) ON DELETE CASCADE,
    plan_id BIGINT NOT NULL REFERENCES periodic_report_plans(id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_periodic_report_plan_watches_user_union_id_tenant_name_plan_id
    ON periodic_report_plan_watches (user_union_id, tenant_name, plan_id) WHERE deleted_at IS NULL;

COMMENT ON COLUMN periodic_report_plan_watches.id IS 'the primary key of the periodic report plan watch';
COMMENT ON COLUMN periodic_report_plan_watches.created_at IS 'the creation time of the periodic report plan watch';
COMMENT ON COLUMN periodic_report_plan_watches.updated_at IS 'the last update time of the periodic report plan watch';
COMMENT ON COLUMN periodic_report_plan_watches.deleted_at IS 'the soft delete time of the periodic report plan watch, null means not deleted';
COMMENT ON COLUMN periodic_report_plan_watches.user_union_id IS 'the watching user union id';
COMMENT ON COLUMN periodic_report_plan_watches.tenant_name IS 'the tenant the watched periodic report plan belongs to';
COMMENT ON COLUMN periodic_report_plan_watches.plan_id IS 'the watched periodic report plan id';

-- ---------------------------------------------------------------------------
-- 识别反馈闭环
-- 识别反馈（identification_feedbacks）与指标窗口快照（identification_metric_rollups）两张表：
-- 反馈记录人工复核结论；窗口快照承载 L1 聚合出的 L2 趋势指标与 L3 定性指标。
-- 两张表逐行携带 tenant_name：空字符串表示平台级数据（全局快照学习等无租户归属的识别结果），
-- 非空表示该行只属于该租户，读写路径均以该列强制隔离。
-- ---------------------------------------------------------------------------

-- 识别反馈：一行表示「某操作人对某个识别主体的一次复核结论」。
-- 相关主体是识别结果所在的数据记录（传输 / 标签事件记录 / API 元信息），
-- 目标主体是被评估的规则或元信息（标签规则 / 标签事件规则 / API 元信息）。
-- operator_union_id 指向 users(union_id)：操作人以全局唯一的账号 UUID 留痕，
-- 不随账号主键变化，也不冗余存账号名 / 昵称。
CREATE TABLE IF NOT EXISTS identification_feedbacks (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL DEFAULT '',
    -- 识别域：tag（标签识别）/ risk（风险规则识别）/ api（API 归属识别）
    domain VARCHAR(16) NOT NULL CHECK (domain <> ''),
    -- 复核结论：correct（正确）/ wrong（误判）
    verdict VARCHAR(16) NOT NULL CHECK (verdict <> ''),
    -- 反馈来源：manual（人工提交）/ auto（自动采集）
    source VARCHAR(16) NOT NULL DEFAULT 'manual' CHECK (source <> ''),
    -- 相关主体：识别结果所在的数据记录（标签域为传输记录、风险域为标签事件记录、API 域为元信息），
    -- none 表示该域的主体不按模型区分
    related_model VARCHAR(128) NOT NULL DEFAULT 'none' CHECK (related_model <> ''),
    -- 相关主体标识（传输 UID / 事件 ID / API 标识）
    related_id VARCHAR(64) NOT NULL DEFAULT '',
    -- 相关主体的人可读描述，用于列表展示与人工核对
    related_ref VARCHAR(256) NOT NULL DEFAULT '',
    -- 目标主体：被评估的规则或元信息（标签域为标签规则、风险域为标签事件规则、API 域为元信息），
    -- none 表示该域的主体不按模型区分
    target_model VARCHAR(128) NOT NULL DEFAULT 'none' CHECK (target_model <> ''),
    -- 目标主体标识（规则 ID / 元信息 ID）
    target_id VARCHAR(64) NOT NULL DEFAULT '',
    -- 目标主体的人可读描述，用于列表展示与人工核对
    target_ref VARCHAR(256) NOT NULL DEFAULT '',
    -- 域内上下文（JSON 对象）：仅承载单个识别域有意义的字段，
    -- 例如 api 域的 protocol（http1 / http2）；上层表不感知具体域字段
    context JSONB NOT NULL DEFAULT '{}'::jsonb,
    -- 判定原因，人工填写时原样保存
    reason VARCHAR(512) NOT NULL DEFAULT '',
    -- 提交反馈的操作人账号 UUID（users.union_id），外键保证操作人始终可追溯到真实账号
    operator_union_id UUID NOT NULL REFERENCES users(union_id) ON DELETE RESTRICT
);

COMMENT ON COLUMN identification_feedbacks.tenant_name IS 'the tenant the feedback belongs to, empty for platform level';
COMMENT ON COLUMN identification_feedbacks.domain IS 'the identification domain of the feedback: tag, risk or api';
COMMENT ON COLUMN identification_feedbacks.related_model IS 'the model type key of the related subject (the data record carrying the identification result), empty when the domain does not distinguish by model';
COMMENT ON COLUMN identification_feedbacks.related_id IS 'the id of the related subject (transport uid, tag event record id or api meta id)';
COMMENT ON COLUMN identification_feedbacks.related_ref IS 'the human readable description of the related subject';
COMMENT ON COLUMN identification_feedbacks.target_model IS 'the model type key of the target subject (the evaluated rule or api meta), empty when the domain does not distinguish by model';
COMMENT ON COLUMN identification_feedbacks.target_id IS 'the id of the target subject (tag rule id, tag event rule id or api meta id)';
COMMENT ON COLUMN identification_feedbacks.target_ref IS 'the human readable description of the target subject';
COMMENT ON COLUMN identification_feedbacks.context IS 'the domain specific context object, e.g. protocol of the api domain';
COMMENT ON COLUMN identification_feedbacks.reason IS 'the reason of the verdict, filled by the operator';
COMMENT ON COLUMN identification_feedbacks.operator_union_id IS 'the union id of the operator who submitted the feedback';

-- 同一操作人对「同一条数据记录 × 同一个目标主体」的判定唯一：
-- 重复提交走 upsert 覆盖判定、来源与原因，避免反馈量虚高
CREATE UNIQUE INDEX IF NOT EXISTS uq_identification_feedbacks_subjects
    ON identification_feedbacks (tenant_name, domain, related_id, target_id, operator_union_id);

-- 反馈列表与误判趋势：按「租户 + 域」等值过滤后按时间倒序分页
CREATE INDEX IF NOT EXISTS idx_identification_feedbacks_tenant_domain_time
    ON identification_feedbacks (tenant_name, domain, created_at DESC);

-- 周期评估按「租户 + 域 + 判定」统计反馈数量，缺该索引会退化为全表扫描并拖慢评估任务
CREATE INDEX IF NOT EXISTS idx_identification_feedbacks_tenant_domain_verdict
    ON identification_feedbacks (tenant_name, domain, verdict);

-- 按目标主体反查：定位「某条规则 / 元信息被反馈过哪些次」
CREATE INDEX IF NOT EXISTS idx_identification_feedbacks_tenant_domain_target
    ON identification_feedbacks (tenant_name, domain, target_id);

-- 识别指标窗口快照：周期任务按（租户, 域, 指标, 窗口）聚合 L1 埋点后固化的一行，
-- 是 L2 趋势层与 L3 定性层的唯一落库形态。value 承载指标主值（比率 / 分位 / 索引 / 计数），
-- p10 / p50 / p90 承载分位口径，numerator / denominator 保留参与计算的原始量，
-- 便于复核口径；delta_ratio / rolling_mean_7d / slope_7d / zscore_28d 为写入后
-- 回看历史快照得到的趋势字段。tenant_name 为空串表示平台级指标。
CREATE TABLE IF NOT EXISTS identification_metric_rollups (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_name VARCHAR(32) NOT NULL DEFAULT '',
    -- 识别域：tag（标签识别）/ risk（风险规则识别）/ api（API 归属识别）
    domain VARCHAR(16) NOT NULL CHECK (domain <> ''),
    -- 指标分层：trend（L2 趋势层）/ qualitative（L3 定性层）
    layer VARCHAR(16) NOT NULL CHECK (layer <> ''),
    -- 指标键，取值来自 internal/domain/metrics 注册表
    metric_key VARCHAR(128) NOT NULL CHECK (metric_key <> ''),
    -- 聚合窗口左闭右开，均按 UTC 落库
    window_start TIMESTAMPTZ NOT NULL,
    window_end TIMESTAMPTZ NOT NULL,
    -- 指标主值：比率 / 分位 / 索引 / 计数，无数据时为 NULL
    value DOUBLE PRECISION,
    -- 分位口径：层内分位跨层取中位后的 P10 / P50 / P90
    p10 DOUBLE PRECISION,
    p50 DOUBLE PRECISION,
    p90 DOUBLE PRECISION,
    -- 参与计算原始量：分子与分母（如命中量 / 受检量、正确反馈 / 全部反馈）
    numerator DOUBLE PRECISION,
    denominator DOUBLE PRECISION,
    -- 参与本次聚合的样本量（分位样本数 / 比率分母 / 计数样本）
    sample_size BIGINT NOT NULL DEFAULT 0,
    -- 参与聚合的分层数（模型 / 规则 / 协议），不分层的指标为 1
    strata_count INTEGER NOT NULL DEFAULT 0,
    -- 快照状态：ok（可解读）/ insufficient_data（样本不足）/ unavailable（无数据源）
    status VARCHAR(24) NOT NULL DEFAULT 'ok' CHECK (status <> ''),
    -- 相邻窗口变化率：(当前值 - 上一窗口值) / 上一窗口值
    delta_ratio DOUBLE PRECISION,
    -- 7 日滚动均值：最近 7 天同指标窗口值的均值
    rolling_mean_7d DOUBLE PRECISION,
    -- 7 日斜率：按天聚合后对天序号做最小二乘得到的每日变化量
    slope_7d DOUBLE PRECISION,
    -- 28 日 z 分数：(当前值 - 28 日基线均值) / 基线标准差
    zscore_28d DOUBLE PRECISION,
    -- 指标附加信息（如 Wilson 区间、按原因的跳过计数），无附加信息为 {}
    detail JSONB NOT NULL DEFAULT '{}'::jsonb,
    -- 快照生成时间，重复评估同一窗口时随之刷新
    generated_at TIMESTAMPTZ NOT NULL
);

COMMENT ON COLUMN identification_metric_rollups.tenant_name IS 'the tenant the rollup belongs to, empty for platform level';
COMMENT ON COLUMN identification_metric_rollups.domain IS 'the identification domain of the rollup: tag, risk or api';
COMMENT ON COLUMN identification_metric_rollups.layer IS 'the metric layer of the rollup: trend for L2 aggregates or qualitative for L3 judgments';
COMMENT ON COLUMN identification_metric_rollups.metric_key IS 'the metric key declared by the identification metric registry';
COMMENT ON COLUMN identification_metric_rollups.window_start IS 'the inclusive start of the aggregation window, in UTC';
COMMENT ON COLUMN identification_metric_rollups.window_end IS 'the exclusive end of the aggregation window, in UTC';
COMMENT ON COLUMN identification_metric_rollups.value IS 'the primary value of the metric, null when the source series is missing';
COMMENT ON COLUMN identification_metric_rollups.p10 IS 'the p10 of the stratified distribution, null when the metric is not a quantile';
COMMENT ON COLUMN identification_metric_rollups.p50 IS 'the p50 (median) of the stratified distribution, null when the metric is not a quantile';
COMMENT ON COLUMN identification_metric_rollups.p90 IS 'the p90 of the stratified distribution, null when the metric is not a quantile';
COMMENT ON COLUMN identification_metric_rollups.numerator IS 'the numerator of the ratio metrics, kept for replaying the formula';
COMMENT ON COLUMN identification_metric_rollups.denominator IS 'the denominator of the ratio metrics, kept for replaying the formula';
COMMENT ON COLUMN identification_metric_rollups.sample_size IS 'the number of samples behind the aggregated metric';
COMMENT ON COLUMN identification_metric_rollups.strata_count IS 'the number of strata (models, rules or protocols) merged into the metric';
COMMENT ON COLUMN identification_metric_rollups.status IS 'the rollup status: ok, insufficient_data or unavailable';
COMMENT ON COLUMN identification_metric_rollups.delta_ratio IS 'the change ratio against the previous window of the same metric';
COMMENT ON COLUMN identification_metric_rollups.rolling_mean_7d IS 'the 7 day rolling mean of the same metric';
COMMENT ON COLUMN identification_metric_rollups.slope_7d IS 'the least squares slope over the daily means of the last 7 days';
COMMENT ON COLUMN identification_metric_rollups.zscore_28d IS 'the z score against the 28 day baseline excluding the current window';
COMMENT ON COLUMN identification_metric_rollups.detail IS 'the metric specific extras such as the Wilson interval, skip reasons or judge metadata';
COMMENT ON COLUMN identification_metric_rollups.generated_at IS 'the generation time of the rollup, refreshed when the same window is re-evaluated';

-- 同一窗口重复聚合按唯一索引 upsert 覆盖指标值，保证快照幂等且不产生重复行
CREATE UNIQUE INDEX IF NOT EXISTS uq_identification_metric_rollups_window
    ON identification_metric_rollups (tenant_name, domain, layer, metric_key, window_start, window_end);

-- 看板按「租户 + 域 + 层」取最近窗口的快照，缺索引会退化为全表扫描加排序
CREATE INDEX IF NOT EXISTS idx_identification_metric_rollups_tenant_domain_window
    ON identification_metric_rollups (tenant_name, domain, layer, window_end DESC);

-- ---------------------------------------------------------------------------
-- API 树 head 快照
-- head 只保留最新一份完整树与元信息。学习流程在单事务内 DELETE + 批量 INSERT
-- 原子替换，读方在 REPEATABLE READ 只读事务中获得一致快照，写入不会阻塞读取。
-- 历史批次表（http_api_nodes / http_api_meta）仍留在 ClickHouse raw 库。
-- variants 用 BYTEA：位图原始字节可能包含 0x00，不能用 TEXT。
-- status_codes 用 JSONB：GORM 会把 []int64 展开成逐个占位符，无法直接编码为 BIGINT[]。
CREATE TABLE IF NOT EXISTS http_api_nodes_head (
    batch INTEGER NOT NULL,
    -- tenant 是该节点所属租户：根节点为空字符串，租户节点及其后代为租户名。
    -- 直接冗余在每一行，使租户隔离校验与子节点查询都变成等值过滤，无需沿 parent 链回溯。
    tenant VARCHAR(64) NOT NULL,
    id UUID NOT NULL,
    parent UUID NOT NULL,
    sequence INTEGER NOT NULL,
    n_type BIGINT NOT NULL,
    v_type BIGINT NOT NULL,
    key TEXT NOT NULL,
    depth BIGINT NOT NULL,
    -- childs_count 是该节点直接子节点的数量；快照写入时按内存树计算并固化，
    -- 使子节点查询无需再执行 EXISTS 或二次回填查询，为 0 即叶子节点。
    childs_count BIGINT NOT NULL,
    hits BIGINT NOT NULL,
    variants BYTEA NOT NULL,
    create_time TIMESTAMPTZ NOT NULL,
    last_hit_time TIMESTAMPTZ NOT NULL,
    childs_popularity_n TEXT NOT NULL,
    childs_popularity_line_sum TEXT NOT NULL,
    childs_popularity_square_sum TEXT NOT NULL,
    childs_dispersion_n TEXT NOT NULL,
    childs_dispersion_line_sum TEXT NOT NULL,
    childs_dispersion_square_sum TEXT NOT NULL,
    childs_concentration_n TEXT NOT NULL,
    childs_concentration_line_sum TEXT NOT NULL,
    childs_concentration_square_sum TEXT NOT NULL
);

COMMENT ON COLUMN http_api_nodes_head.batch IS 'the hour batch the API node belongs to';
COMMENT ON COLUMN http_api_nodes_head.tenant IS 'the tenant the API node belongs to; empty for the root node';
COMMENT ON COLUMN http_api_nodes_head.id IS 'the id of the API node';
COMMENT ON COLUMN http_api_nodes_head.parent IS 'the parent id of the API node';
COMMENT ON COLUMN http_api_nodes_head.sequence IS 'the preorder sequence of the API node, used to rebuild the tree';
COMMENT ON COLUMN http_api_nodes_head.n_type IS 'the node type of the API node';
COMMENT ON COLUMN http_api_nodes_head.v_type IS 'the value type of the API node';
COMMENT ON COLUMN http_api_nodes_head.key IS 'the key of the API node';
COMMENT ON COLUMN http_api_nodes_head.depth IS 'the depth of the API node in the tree';
COMMENT ON COLUMN http_api_nodes_head.childs_count IS 'the number of direct children of the API node, computed at snapshot time';
COMMENT ON COLUMN http_api_nodes_head.hits IS 'the hit count of the API node';
COMMENT ON COLUMN http_api_nodes_head.variants IS 'the bitmap bytes of the API node variants';
COMMENT ON COLUMN http_api_nodes_head.create_time IS 'the time the API node is created';
COMMENT ON COLUMN http_api_nodes_head.last_hit_time IS 'the time of the last hit of the API node';
COMMENT ON COLUMN http_api_nodes_head.childs_popularity_n IS 'the count of the children popularity statistics of the node';
COMMENT ON COLUMN http_api_nodes_head.childs_popularity_line_sum IS 'the line sum of the children popularity statistics of the node';
COMMENT ON COLUMN http_api_nodes_head.childs_popularity_square_sum IS 'the square sum of the children popularity statistics of the node';
COMMENT ON COLUMN http_api_nodes_head.childs_dispersion_n IS 'the count of the children dispersion statistics of the node';
COMMENT ON COLUMN http_api_nodes_head.childs_dispersion_line_sum IS 'the line sum of the children dispersion statistics of the node';
COMMENT ON COLUMN http_api_nodes_head.childs_dispersion_square_sum IS 'the square sum of the children dispersion statistics of the node';
COMMENT ON COLUMN http_api_nodes_head.childs_concentration_n IS 'the count of the children concentration statistics of the node';
COMMENT ON COLUMN http_api_nodes_head.childs_concentration_line_sum IS 'the line sum of the children concentration statistics of the node';
COMMENT ON COLUMN http_api_nodes_head.childs_concentration_square_sum IS 'the square sum of the children concentration statistics of the node';

-- sequence 为 LoadToTree 的前序遍历顺序；batch 为 HeadBatch 取最新批次的条件。
-- tenant 前缀的两个索引服务 API 聚合页的树懒加载：
--   - (tenant, parent, sequence)：按租户取某父节点的直接子节点，并按 sequence 有序返回；
--   - (n_type, key)：首层加载时定位当前租户的租户节点（n_type = N_TENANT, key = 租户名）。
CREATE INDEX IF NOT EXISTS idx_http_api_nodes_head_sequence ON http_api_nodes_head (sequence);
CREATE INDEX IF NOT EXISTS idx_http_api_nodes_head_batch ON http_api_nodes_head (batch);
CREATE INDEX IF NOT EXISTS idx_http_api_nodes_head_tenant_parent_sequence
    ON http_api_nodes_head (tenant, parent, sequence);
CREATE INDEX IF NOT EXISTS idx_http_api_nodes_head_type_key
    ON http_api_nodes_head (n_type, key);

CREATE TABLE IF NOT EXISTS http_api_meta_head (
    batch INTEGER NOT NULL,
    tenant VARCHAR(64) NOT NULL CHECK (tenant <> ''),
    -- protocol 是该 API 所属协议标识（http1 / http2）：协议是 API 身份的一部分，
    -- 同一路径模板在两种协议下各占一行，命中与状态码互不混合。
    protocol VARCHAR(16) NOT NULL CHECK (protocol <> ''),
    id UUID NOT NULL,
    method VARCHAR(16) NOT NULL CHECK (method <> ''),
    api TEXT NOT NULL CHECK (api <> ''),
    hits BIGINT NOT NULL,
    status_codes JSONB NOT NULL,
    create_time TIMESTAMPTZ NOT NULL,
    last_hit_time TIMESTAMPTZ NOT NULL
);

COMMENT ON COLUMN http_api_meta_head.batch IS 'the hour batch the API meta belongs to';
COMMENT ON COLUMN http_api_meta_head.tenant IS 'the tenant the API meta belongs to';
COMMENT ON COLUMN http_api_meta_head.protocol IS 'the protocol of the API: http1 for HTTP/1.x and http2 for HTTP/2';
COMMENT ON COLUMN http_api_meta_head.id IS 'the id of the API meta';
COMMENT ON COLUMN http_api_meta_head.method IS 'the HTTP method of the API';
COMMENT ON COLUMN http_api_meta_head.api IS 'the API path template (with endpoint, without protocol)';
COMMENT ON COLUMN http_api_meta_head.hits IS 'the hit count of the API';
COMMENT ON COLUMN http_api_meta_head.status_codes IS 'the response status codes of the API, stored as a JSON array';
COMMENT ON COLUMN http_api_meta_head.create_time IS 'the time the API meta is created';
COMMENT ON COLUMN http_api_meta_head.last_hit_time IS 'the time of the last hit of the API';

CREATE INDEX IF NOT EXISTS idx_http_api_meta_head_batch ON http_api_meta_head (batch);
CREATE INDEX IF NOT EXISTS idx_http_api_meta_head_api ON http_api_meta_head (api);
-- 标签统计接口按「tenant 等值 + id 等值」点查元信息以解析标签聚合维度值，唯一索引避免快照表顺序扫描；
-- protocol 进入唯一键是因为同一路径模板在两种协议下各有独立元信息（同一 id 属于唯一协议）。
-- staging 由下方 LIKE ... INCLUDING ALL 继承同名索引，交换表名后读路径仍可用。
CREATE UNIQUE INDEX IF NOT EXISTS uq_http_api_meta_head_tenant_protocol_id
    ON http_api_meta_head (tenant, protocol, id);

-- staging 与 head 同构：写入期间读方只访问 head，staging 没有读者，可安全先 TRUNCATE；
-- 写完后用一个只含 ALTER TABLE RENAME 的短事务交换两张表，读者最多被阻塞毫秒级。
-- 交换后 staging 中保存上一份快照，随即清空以释放磁盘，因此不会产生 dead tuple 碎片。
CREATE TABLE IF NOT EXISTS http_api_nodes_head_staging (LIKE http_api_nodes_head INCLUDING ALL);
CREATE TABLE IF NOT EXISTS http_api_meta_head_staging (LIKE http_api_meta_head INCLUDING ALL);

-- +goose Down
-- 配置变更审计事件（无外键依赖，最先删除）。
DROP TABLE IF EXISTS config_change_events;

-- API 树 head 快照（创建于 Up 末尾，先于其它表删除）。
DROP TABLE IF EXISTS http_api_nodes_head_staging;
DROP TABLE IF EXISTS http_api_meta_head_staging;
DROP TABLE IF EXISTS http_api_meta_head;
DROP TABLE IF EXISTS http_api_nodes_head;

-- 旧架构残留表（已从当前 schema 移除，见 docs/curated/explanation/agent-architecture.md）：
-- 早期版本创建的开发库可能仍保留这些表，且其外键指向 agent_messages / agent_live_runs /
-- agent_sessions / agent_skills / users / tenants；不先删除会使后续 DROP TABLE 因
-- 依赖对象存在而失败（SQLSTATE 2BP01）。新库上这些语句均为 no-op。
DROP TABLE IF EXISTS agent_run_events;
DROP TABLE IF EXISTS agent_message_blocks;
DROP TABLE IF EXISTS agent_live_runs;
DROP TABLE IF EXISTS periodic_report_plan_watches;
DROP TABLE IF EXISTS periodic_report_runs;
DROP TABLE IF EXISTS periodic_report_plans;
DROP TABLE IF EXISTS llm_tool_tenant_blacklists;
DROP TABLE IF EXISTS llm_tools;
DROP TABLE IF EXISTS mcp_servers;
DROP TABLE IF EXISTS agent_params;
DROP TABLE IF EXISTS llm_bindings;
DROP TABLE IF EXISTS llm_models;
DROP TABLE IF EXISTS agent_memories;
DROP TABLE IF EXISTS agent_runs;
-- agent_messages.skill_id 外键引用 agent_skills，故须先删引用方再删被引用表。
DROP TABLE IF EXISTS agent_messages;
DROP TABLE IF EXISTS agent_skills;
DROP TABLE IF EXISTS agent_checkpoints;
DROP TABLE IF EXISTS agent_interactions;
DROP TABLE IF EXISTS agent_session_compactions;
DROP TABLE IF EXISTS agent_sessions;
DROP TABLE IF EXISTS knowledge_chunks;
DROP TABLE IF EXISTS knowledge_documents;
DROP TABLE IF EXISTS tag_event_record_hits;
DROP TABLE IF EXISTS tag_event_records;
DROP TABLE IF EXISTS tag_rule_versions;
DROP TABLE IF EXISTS tag_rules;
DROP TABLE IF EXISTS tag_rule_samples;
DROP TABLE IF EXISTS tag_event_conditions;
DROP TABLE IF EXISTS tag_event_rule_versions;
DROP TABLE IF EXISTS tag_event_rules;
DROP TABLE IF EXISTS notification_group_targets;
DROP TABLE IF EXISTS notification_targets;
DROP TABLE IF EXISTS notification_groups;
DROP TABLE IF EXISTS notification_records;
DROP TABLE IF EXISTS notification_templates;
DROP TABLE IF EXISTS notification_channels;
-- 角色相关表须先于其引用的 rbac_policy_templates / groups 删除。
DROP TABLE IF EXISTS role_permissions;
DROP TABLE IF EXISTS group_roles;
DROP TABLE IF EXISTS roles;
DROP TABLE IF EXISTS rbac_policy_templates;
DROP TABLE IF EXISTS rbac_policies;
-- 访问密钥租户绑定引用 access_keys 与 tenants，须先于两者删除。
DROP TABLE IF EXISTS access_key_tenants;
DROP TABLE IF EXISTS access_keys;
DROP TABLE IF EXISTS user_password_resets;
DROP TABLE IF EXISTS capturers;
DROP TABLE IF EXISTS datasources;
-- user_avatars 内联外键引用 users，须先删引用方再删 users。
DROP TABLE IF EXISTS user_avatars;
-- 旧架构残留表：识别纠偏与评估（已从当前 schema 移除）。纠偏表外键引用 users(union_id)，
-- 须先于 users 删除；新库上这些语句均为 no-op。
DROP TABLE IF EXISTS identification_corrections;
DROP TABLE IF EXISTS identification_evaluations;
-- 识别反馈闭环两表：识别反馈引用 users(union_id)，须先于 users 删除。
DROP TABLE IF EXISTS identification_metric_rollups;
DROP TABLE IF EXISTS identification_feedbacks;
-- users.owner_tenant 内联外键引用 tenants，须先删 users 再删 tenants。
DROP TABLE IF EXISTS users;
DROP TABLE IF EXISTS tenant_invitations;
DROP TABLE IF EXISTS tenants;
DROP TABLE IF EXISTS groups;
