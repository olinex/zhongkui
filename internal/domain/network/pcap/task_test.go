package pcap

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/hibiken/asynq"
	. "github.com/smartystreets/goconvey/convey"
)

// newTestPcapObject 构造一个字段完整、会话标识为合法 UUID 的抓包对象。
func newTestPcapObject() *PcapS3Object {
	return &PcapS3Object{
		SessionID: "550e8400-e29b-41d4-a716-446655440000",
		Timestamp: time.UnixMilli(1745012345678),
		Tenant:    "prod",
		Name:      "capture",
		Version:   "v1.0",
		SecretKey: "01234567890123456789012345678901",
	}
}

// TestNewPcapS3ObjectTask_Idempotent 验证导入任务以对象键为幂等键：
// 同一对象在去重窗口内二次入队返回 asynq.ErrDuplicateTask，队列中只留一个任务，不同对象互不影响。
func TestNewPcapS3ObjectTask_Idempotent(t *testing.T) {
	Convey("导入任务按对象键入队去重", t, func() {
		mr := miniredis.RunT(t)
		redisOpt := asynq.RedisClientOpt{Addr: mr.Addr()}
		client := asynq.NewClient(redisOpt)
		So(client, ShouldNotBeNil)
		inspector := asynq.NewInspector(redisOpt)
		So(inspector, ShouldNotBeNil)
		t.Cleanup(func() {
			// 本轮已脱离断言上下文，关闭错误不影响结论
			_ = inspector.Close()
			_ = client.Close()
		})
		ctx := context.Background()

		obj := newTestPcapObject()
		task, err := NewPcapS3ObjectTask(obj)
		So(err, ShouldBeNil)
		So(task.Type(), ShouldEqual, "network:pcapimport")

		_, err = client.EnqueueContext(ctx, task)
		So(err, ShouldBeNil)

		duplicate, err := NewPcapS3ObjectTask(newTestPcapObject())
		So(err, ShouldBeNil)
		_, err = client.EnqueueContext(ctx, duplicate)
		So(err, ShouldNotBeNil)
		So(errors.Is(err, asynq.ErrDuplicateTask), ShouldBeTrue)

		// 两次相同上报只应留下一个待处理任务
		info, err := inspector.GetQueueInfo("default")
		So(err, ShouldBeNil)
		So(info.Size, ShouldEqual, 1)

		Convey("不同时间戳的分片可以各自入队", func() {
			other := newTestPcapObject()
			other.Timestamp = other.Timestamp.Add(time.Minute)
			otherTask, taskErr := NewPcapS3ObjectTask(other)
			So(taskErr, ShouldBeNil)
			_, enqueueErr := client.EnqueueContext(ctx, otherTask)
			So(enqueueErr, ShouldBeNil)

			afterInfo, infoErr := inspector.GetQueueInfo("default")
			So(infoErr, ShouldBeNil)
			So(afterInfo.Size, ShouldEqual, 2)
		})
	})
}

// TestPcapS3Object_GetObjectKey 验证对象键由租户、名称、版本、时间戳与会话标识共同决定。
func TestPcapS3Object_GetObjectKey(t *testing.T) {
	Convey("GetObjectKey 随字段变化", t, func() {
		base := newTestPcapObject()
		key := base.GetObjectKey()
		So(key, ShouldContainSubstring, "pcap/prod/capture/v1.0/")

		other := newTestPcapObject()
		other.Timestamp = other.Timestamp.Add(time.Second)
		So(other.GetObjectKey(), ShouldNotEqual, key)
	})
}
