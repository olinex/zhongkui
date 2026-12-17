package core

import (
	// 标准库
	"reflect"
	"strings"
	"testing"
	"time"

	// 第三方
	"github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// newNotificationTestDB 创建共享已迁移的 PostgreSQL 测试库（testdb.Core）。
// 通知相关五张表（notification_channels / notification_targets / notification_groups /
// notification_group_targets / notification_records）已由 testdb 统一迁移，
// 每次调用前对业务表做 TRUNCATE 保证测试隔离。
func newNotificationTestDB(t *testing.T) *database.DB {
	t.Helper()
	return testdb.Core(t)
}

// seedNotificationGroupTargetParents 为通知组关联测试准备被引用的渠道、目标与通知组：
// notification_group_targets.group_id / target_id 现为外键，插入关联前父行必须存在。
func seedNotificationGroupTargetParents(db *database.DB) {
	_ = db.Exec(
		`INSERT INTO notification_channels (id, tenant_name, name, type)
		 VALUES (1, 'default', 'test-channel', 'email') ON CONFLICT DO NOTHING`,
	).Error
	_ = db.Exec(
		`INSERT INTO notification_targets (id, tenant_name, name, channel_id, type)
		 VALUES (2, 'default', 'test-target', 1, 'email') ON CONFLICT DO NOTHING`,
	).Error
	_ = db.Exec(
		`INSERT INTO notification_groups (id, tenant_name, name)
		 VALUES (1, 'default', 'test-group-a'), (3, 'default', 'test-group-b') ON CONFLICT DO NOTHING`,
	).Error
}

// ensureTestTenant 确保指定名称的租户在测试库中存在（幂等）。
// 使用原生 INSERT 而非 GORM Create：Tenant.AfterCreate 会写入全局 Cache，而测试事务
// 结束后数据行会回滚，缓存却不会回滚，从而污染后续用例（如 TestGlobalCache）。
// 原生语句同样运行在当前测试事务内，满足同一事务内的外键可见性要求。
func ensureTestTenant(db *database.DB, name string) {
	_ = db.Exec(
		`INSERT INTO tenants (name, created_by) VALUES (?, '00000000-0000-0000-0000-000000000000') ON CONFLICT (name) DO NOTHING`,
		name,
	).Error
}

// isUniqueViolation 判断错误是否为数据库唯一约束冲突。
// PostgreSQL 报错为 'duplicate key value violates unique constraint'，
// SQLite 报错为 'UNIQUE constraint failed'，此处兼容两方言。
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "duplicate key value violates unique constraint") ||
		strings.Contains(msg, "UNIQUE constraint failed")
}

// seedNotificationChannel 在指定事务中创建一条通知渠道并返回其 ID，
// 以满足 notification_targets.channel_id 的外键约束。
func seedNotificationChannel(db *database.DB) uint {
	channel := &NotificationChannel{
		TenantName: "default",
		Name:       "parent-channel",
		Type:       "email",
		Enabled:    true,
	}
	convey.So(db.Create(channel).Error, convey.ShouldBeNil)
	return channel.ID
}

// TestNotification_TableName 测试 GORM 默认命名策略生成的表名与迁移 SQL 的
// notification_* 表名一致（模型不显式声明 TableName，由默认命名策略保证）。
func TestNotification_TableName(t *testing.T) {
	convey.Convey("通知模型使用 GORM 默认命名，表名与迁移 SQL 一致", t, func() {
		db := newNotificationTestDB(t)
		for _, table := range []string{
			"notification_channels",
			"notification_targets",
			"notification_groups",
			"notification_group_targets",
			"notification_records",
		} {
			convey.So(db.Migrator().HasTable(table), convey.ShouldBeTrue)
		}
	})
}

// TestNotificationRecord_StatusConstants 测试通知记录状态常量取值
func TestNotificationRecord_StatusConstants(t *testing.T) {
	convey.Convey("测试通知记录状态常量", t, func() {
		convey.So(string(models.RecordStatusPending), convey.ShouldEqual, "pending")
		convey.So(string(models.RecordStatusSuccess), convey.ShouldEqual, "success")
		convey.So(string(models.RecordStatusFailed), convey.ShouldEqual, "failed")
	})
}

// TestNotificationChannel_Struct 测试 NotificationChannel 结构体的基本属性
func TestNotificationChannel_Struct(t *testing.T) {
	convey.Convey("测试 NotificationChannel 结构体", t, func() {
		convey.Convey("应该正确初始化所有字段", func() {
			now := time.Date(2024, 1, 15, 10, 30, 0, 0, time.UTC)
			channel := &NotificationChannel{
				BaseModel: database.BaseModel{
					ID:        1,
					CreatedAt: now.Add(-time.Hour),
					UpdatedAt: now,
				},
				TenantName:  "default",
				Name:        "alert-email",
				Type:        "email",
				Enabled:     true,
				Config:      serializer.NewCrypto([]byte(`{"smtp":{"host":"smtp.example.com"}}`)),
				Description: "发送告警邮件",
			}
			convey.So(channel.ID, convey.ShouldEqual, 1)
			convey.So(channel.TenantName, convey.ShouldEqual, "default")
			convey.So(channel.Name, convey.ShouldEqual, "alert-email")
			convey.So(string(channel.Type), convey.ShouldEqual, "email")
			convey.So(channel.Enabled, convey.ShouldBeTrue)
			convey.So(string(channel.ConfigData()), convey.ShouldContainSubstring, "smtp")
			convey.So(channel.Description, convey.ShouldEqual, "发送告警邮件")
		})

		convey.Convey("gorm tag 应包含唯一索引 uq_notification_channels_tenant_name", func() {
			typ := reflect.TypeOf(NotificationChannel{})
			for _, name := range []string{"TenantName", "Name"} {
				field, ok := typ.FieldByName(name)
				convey.So(ok, convey.ShouldBeTrue)
				convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "uniqueIndex:uq_notification_channels_tenant_name")
			}
		})

		convey.Convey("gorm tag 应包含租户普通索引 idx_notification_channels_tenant", func() {
			field, ok := reflect.TypeOf(NotificationChannel{}).FieldByName("TenantName")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "index:idx_notification_channels_tenant")
		})
	})
}

// TestNotificationChannel_UniqueConstraint 测试 notification_channels 表的唯一约束
func TestNotificationChannel_UniqueConstraint(t *testing.T) {
	convey.Convey("测试 NotificationChannel 唯一约束", t, func() {
		convey.Convey("同一租户下相同 name 的渠道应插入失败", func() {
			db := newNotificationTestDB(t)
			ensureTestTenant(db, "default")
			base := NotificationChannel{
				TenantName: "default",
				Name:       "alert-email",
				Type:       "email",
				Enabled:    true,
			}
			convey.So(db.Create(&base).Error, convey.ShouldBeNil)

			dup := base
			dup.ID = 0
			err := db.Create(&dup).Error
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(strings.Contains(err.Error(), "uq_notification_channels_tenant_name"), convey.ShouldBeTrue)
		})

		convey.Convey("不同租户下相同 name 的渠道应插入成功", func() {
			db := newNotificationTestDB(t)
			ensureTestTenant(db, "default")
			base := NotificationChannel{
				TenantName: "default",
				Name:       "alert-email",
				Type:       "email",
				Enabled:    true,
			}
			convey.So(db.Create(&base).Error, convey.ShouldBeNil)

			other := base
			other.ID = 0
			other.TenantName = "tenant-b"
			ensureTestTenant(db, "tenant-b")
			convey.So(db.Create(&other).Error, convey.ShouldBeNil)
		})
	})
}

// TestNotificationTarget_Struct 测试 NotificationTarget 结构体的基本属性
func TestNotificationTarget_Struct(t *testing.T) {
	convey.Convey("测试 NotificationTarget 结构体", t, func() {
		convey.Convey("应该正确初始化所有字段", func() {
			target := &NotificationTarget{
				TenantName:  "default",
				Name:        "ops-email",
				ChannelID:   3,
				Type:        "email",
				Enabled:     true,
				Config:      serializer.NewCrypto([]byte(`{"to":"ops@example.com"}`)),
				Description: "运维告警邮箱",
			}
			convey.So(target.TenantName, convey.ShouldEqual, "default")
			convey.So(target.Name, convey.ShouldEqual, "ops-email")
			convey.So(target.ChannelID, convey.ShouldEqual, 3)
			convey.So(string(target.Type), convey.ShouldEqual, "email")
			convey.So(target.Enabled, convey.ShouldBeTrue)
			convey.So(string(target.ConfigData()), convey.ShouldContainSubstring, "ops@example.com")
			convey.So(target.Description, convey.ShouldEqual, "运维告警邮箱")
		})

		convey.Convey("gorm tag 应包含唯一索引 uq_notification_targets_tenant_name", func() {
			typ := reflect.TypeOf(NotificationTarget{})
			for _, name := range []string{"TenantName", "Name"} {
				field, ok := typ.FieldByName(name)
				convey.So(ok, convey.ShouldBeTrue)
				convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "uniqueIndex:uq_notification_targets_tenant_name")
			}
		})

		convey.Convey("gorm tag 应包含租户普通索引 idx_notification_targets_tenant", func() {
			field, ok := reflect.TypeOf(NotificationTarget{}).FieldByName("TenantName")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "index:idx_notification_targets_tenant")
		})

		convey.Convey("gorm tag 应包含 channel_id 普通索引 idx_notification_targets_channel_id", func() {
			field, ok := reflect.TypeOf(NotificationTarget{}).FieldByName("ChannelID")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "index:idx_notification_targets_channel_id")
		})
	})
}

// TestNotificationTarget_UniqueConstraint 测试 notification_targets 表的唯一约束
func TestNotificationTarget_UniqueConstraint(t *testing.T) {
	convey.Convey("测试 NotificationTarget 唯一约束", t, func() {
		convey.Convey("同一租户下相同 name 的目标应插入失败", func() {
			db := newNotificationTestDB(t)
			ensureTestTenant(db, "default")
			parentChannelID := seedNotificationChannel(db)
			base := NotificationTarget{
				TenantName: "default",
				Name:       "ops-email",
				ChannelID:  parentChannelID,
				Type:       "email",
				Enabled:    true,
			}
			convey.So(db.Create(&base).Error, convey.ShouldBeNil)

			dup := base
			dup.ID = 0
			err := db.Create(&dup).Error
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(isUniqueViolation(err), convey.ShouldBeTrue)
		})

		convey.Convey("不同租户下相同 name 的目标应插入成功", func() {
			db := newNotificationTestDB(t)
			ensureTestTenant(db, "default")
			parentChannelID := seedNotificationChannel(db)
			base := NotificationTarget{
				TenantName: "default",
				Name:       "ops-email",
				ChannelID:  parentChannelID,
				Type:       "email",
				Enabled:    true,
			}
			convey.So(db.Create(&base).Error, convey.ShouldBeNil)

			other := base
			other.ID = 0
			other.TenantName = "tenant-b"
			ensureTestTenant(db, "tenant-b")
			convey.So(db.Create(&other).Error, convey.ShouldBeNil)
		})
	})
}

// TestNotificationGroup_Struct 测试 NotificationGroup 结构体的基本属性
func TestNotificationGroup_Struct(t *testing.T) {
	convey.Convey("测试 NotificationGroup 结构体", t, func() {
		convey.Convey("应该正确初始化所有字段", func() {
			group := &NotificationGroup{
				TenantName:  "default",
				Name:        "default-group",
				IsDefault:   true,
				Description: "默认通知组",
			}
			convey.So(group.TenantName, convey.ShouldEqual, "default")
			convey.So(group.Name, convey.ShouldEqual, "default-group")
			convey.So(group.IsDefault, convey.ShouldBeTrue)
			convey.So(group.Description, convey.ShouldEqual, "默认通知组")
		})

		convey.Convey("gorm tag 应包含唯一索引 uq_notification_groups_tenant_name", func() {
			typ := reflect.TypeOf(NotificationGroup{})
			for _, name := range []string{"TenantName", "Name"} {
				field, ok := typ.FieldByName(name)
				convey.So(ok, convey.ShouldBeTrue)
				convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "uniqueIndex:uq_notification_groups_tenant_name")
			}
		})

		convey.Convey("gorm tag 应包含 is_default 列标签", func() {
			field, ok := reflect.TypeOf(NotificationGroup{}).FieldByName("IsDefault")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "column:is_default")
		})
	})
}

// TestNotificationGroup_UniqueConstraint 测试 notification_groups 表的唯一约束
func TestNotificationGroup_UniqueConstraint(t *testing.T) {
	convey.Convey("测试 NotificationGroup 唯一约束", t, func() {
		convey.Convey("同一租户下相同 name 的组应插入失败", func() {
			db := newNotificationTestDB(t)
			base := NotificationGroup{
				TenantName: "default",
				Name:       "group-a",
			}
			convey.So(db.Create(&base).Error, convey.ShouldBeNil)

			dup := base
			dup.ID = 0
			err := db.Create(&dup).Error
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(isUniqueViolation(err), convey.ShouldBeTrue)
		})

		convey.Convey("不同租户下相同 name 的组应插入成功", func() {
			db := newNotificationTestDB(t)
			ensureTestTenant(db, "tenant-b")
			base := NotificationGroup{
				TenantName: "default",
				Name:       "group-a",
			}
			convey.So(db.Create(&base).Error, convey.ShouldBeNil)

			other := base
			other.ID = 0
			other.TenantName = "tenant-b"
			convey.So(db.Create(&other).Error, convey.ShouldBeNil)
		})
	})
}

// TestNotificationGroupTarget_Struct 测试 NotificationGroupTarget 结构体的基本属性
func TestNotificationGroupTarget_Struct(t *testing.T) {
	convey.Convey("测试 NotificationGroupTarget 结构体", t, func() {
		convey.Convey("应该正确初始化所有字段", func() {
			rel := &NotificationGroupTarget{
				GroupID:  1,
				TargetID: 2,
			}
			convey.So(rel.GroupID, convey.ShouldEqual, 1)
			convey.So(rel.TargetID, convey.ShouldEqual, 2)
		})

		convey.Convey("gorm tag 应包含唯一索引 uq_notification_group_targets_group_target", func() {
			typ := reflect.TypeOf(NotificationGroupTarget{})
			for _, name := range []string{"GroupID", "TargetID"} {
				field, ok := typ.FieldByName(name)
				convey.So(ok, convey.ShouldBeTrue)
				convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "uniqueIndex:uq_notification_group_targets_group_target")
			}
		})

		convey.Convey("gorm tag 应包含 target_id 普通索引 idx_notification_group_targets_target_id", func() {
			field, ok := reflect.TypeOf(NotificationGroupTarget{}).FieldByName("TargetID")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "index:idx_notification_group_targets_target_id")
		})
	})
}

// TestNotificationGroupTarget_UniqueConstraint 测试 notification_group_targets 表的唯一约束
func TestNotificationGroupTarget_UniqueConstraint(t *testing.T) {
	convey.Convey("测试 NotificationGroupTarget 唯一约束", t, func() {
		convey.Convey("同一 group_id + target_id 的重复关联应插入失败", func() {
			db := newNotificationTestDB(t)
			seedNotificationGroupTargetParents(db)
			base := NotificationGroupTarget{
				GroupID:  1,
				TargetID: 2,
			}
			convey.So(db.Create(&base).Error, convey.ShouldBeNil)

			dup := base
			dup.ID = 0
			err := db.Create(&dup).Error
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(isUniqueViolation(err), convey.ShouldBeTrue)
		})

		convey.Convey("同一目标加入不同组应插入成功", func() {
			db := newNotificationTestDB(t)
			seedNotificationGroupTargetParents(db)
			base := NotificationGroupTarget{
				GroupID:  1,
				TargetID: 2,
			}
			convey.So(db.Create(&base).Error, convey.ShouldBeNil)

			other := base
			other.ID = 0
			other.GroupID = 3
			convey.So(db.Create(&other).Error, convey.ShouldBeNil)
		})
	})
}

// TestNotificationRecord_Struct 测试 NotificationRecord 结构体的基本属性
func TestNotificationRecord_Struct(t *testing.T) {
	convey.Convey("测试 NotificationRecord 结构体", t, func() {
		convey.Convey("应该正确初始化所有字段", func() {
			now := time.Date(2024, 1, 15, 10, 30, 0, 0, time.UTC)
			record := &NotificationRecord{
				BaseModel: database.BaseModel{
					ID:        1,
					CreatedAt: now.Add(-time.Hour),
					UpdatedAt: now,
				},
				TenantName:  "default",
				EventID:     42,
				GroupID:     5,
				TargetID:    9,
				ChannelID:   7,
				ChannelType: "email",
				Status:      models.RecordStatusPending,
				MessageID:   "msg-1",
				Payload:     `{"title":"alert"}`,
			}
			convey.So(record.ID, convey.ShouldEqual, 1)
			convey.So(record.TenantName, convey.ShouldEqual, "default")
			convey.So(record.EventID, convey.ShouldEqual, 42)
			convey.So(record.GroupID, convey.ShouldEqual, 5)
			convey.So(record.TargetID, convey.ShouldEqual, 9)
			convey.So(record.ChannelID, convey.ShouldEqual, 7)
			convey.So(string(record.ChannelType), convey.ShouldEqual, "email")
			convey.So(string(record.Status), convey.ShouldEqual, "pending")
			convey.So(record.MessageID, convey.ShouldEqual, "msg-1")
			convey.So(record.Payload, convey.ShouldContainSubstring, "title")
			convey.So(record.NotifiedAt, convey.ShouldBeNil)
		})

		convey.Convey("gorm tag 应包含唯一索引 uq_notification_records_event_target", func() {
			typ := reflect.TypeOf(NotificationRecord{})
			for _, name := range []string{"EventID", "TargetID"} {
				field, ok := typ.FieldByName(name)
				convey.So(ok, convey.ShouldBeTrue)
				convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "uniqueIndex:uq_notification_records_event_target")
			}
		})

		convey.Convey("gorm tag 应包含 group_id 列标签", func() {
			field, ok := reflect.TypeOf(NotificationRecord{}).FieldByName("GroupID")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "column:group_id")
		})

		convey.Convey("gorm tag 应包含 channel_id 普通索引 idx_notification_records_channel_id", func() {
			field, ok := reflect.TypeOf(NotificationRecord{}).FieldByName("ChannelID")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "index:idx_notification_records_channel_id")
		})

		convey.Convey("gorm tag 应包含 tenant+created_at 组合索引 idx_notification_records_tenant_created_at", func() {
			field, ok := reflect.TypeOf(NotificationRecord{}).FieldByName("TenantName")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field.Tag.Get("gorm"), convey.ShouldContainSubstring, "index:idx_notification_records_tenant_created_at")
		})
	})
}

// TestNotificationRecord_UniqueConstraint 测试 notification_records 表的唯一约束
func TestNotificationRecord_UniqueConstraint(t *testing.T) {
	convey.Convey("测试 NotificationRecord 唯一约束", t, func() {
		convey.Convey("同一 event_id + target_id 的重复记录应插入失败", func() {
			db := newNotificationTestDB(t)
			base := NotificationRecord{
				TenantName:  "default",
				EventID:     42,
				TargetID:    9,
				ChannelID:   7,
				ChannelType: "email",
				Status:      models.RecordStatusSuccess,
			}
			convey.So(db.Create(&base).Error, convey.ShouldBeNil)

			dup := base
			dup.ID = 0
			err := db.Create(&dup).Error
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(isUniqueViolation(err), convey.ShouldBeTrue)
		})

		convey.Convey("不同 target_id 的相同 event_id 记录应插入成功", func() {
			db := newNotificationTestDB(t)
			base := NotificationRecord{
				TenantName:  "default",
				EventID:     42,
				TargetID:    9,
				ChannelID:   7,
				ChannelType: "email",
				Status:      models.RecordStatusSuccess,
			}
			convey.So(db.Create(&base).Error, convey.ShouldBeNil)

			other := base
			other.ID = 0
			other.TargetID = 10
			convey.So(db.Create(&other).Error, convey.ShouldBeNil)
		})
	})
}
