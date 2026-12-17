// 本文件定义 PCAP 抓包对象的键名构造与解析：键名格式为
// `pcap/{tenant}/{name}/{version}/{unixmilli}_{sessionID}.zkcn`。
//
// 键名格式属于平台层的对象存储约定（与 s3.PcapPrefix、生命周期规则同处一包），放在此处
// 使采集适配器与领域层都能引用，而不必让领域层反向依赖采集适配器。
package s3

import (
	// 标准库
	"fmt"
	"strconv"
	"strings"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/combine"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// BuildCaptureObjectKey 构建抓包对象的存储键名。
// 键名格式为：pcap/tenant/name/version/timestamp_sessionID.zkcn
//
// 参数:
//   - tenant: 租户，用于区分不同的业务或环境
//   - name: 对象名称，标识具体的对象类型
//   - version: 版本号，用于版本控制
//   - timestamp: 时间戳，表示对象创建的时间
//   - sessionID: 会话ID，用于唯一标识一次会话
//
// 返回:
//   - string: 构建的对象键名，格式为 pcap/tenant/name/version/timestamp_sessionID.zkcn
//
// 示例:
//
//	BuildCaptureObjectKey("prod", "network-capture", "v1.0", time.Now(), sessionID)
//	返回: "pcap/prod/network-capture/v1.0/1745012345678_550e8400-e29b-41d4-a716-446655440000.zkcn"
func BuildCaptureObjectKey(tenant, name, version string, timestamp time.Time, sessionID serializer.HexUUID) string {
	return fmt.Sprintf(
		`%s%s/%s/%s/%d_%s.%s`,
		PcapPrefix,
		tenant,
		name,
		version,
		timestamp.UnixMilli(),
		sessionID.String(),
		combine.FileExt,
	)
}

// ParseCaptureObjectKey 解析抓包对象的存储键名。
// 将键名解析为其组成部分：租户、名称、版本、时间戳和会话ID。
// 键名格式必须为：pcap/tenant/name/version/timestamp_sessionID.zkcn
//
// 参数:
//   - objectKey: 对象键名，格式为 pcap/tenant/name/version/timestamp_sessionID.zkcn
//
// 返回:
//   - tenant: 租户，从键名中解析出的租户部分
//   - name: 对象名称，从键名中解析出的对象名称部分
//   - version: 版本号，从键名中解析出的版本号部分
//   - timestamp: 时间戳，从键名中解析出的时间戳（Unix毫秒时间戳）
//   - sessionID: 会话ID，从键名中解析出的会话ID
//   - ok: 解析是否成功，true表示成功解析，false表示键名格式无效
//
// 解析规则:
//  1. 键名必须包含5个部分，由"/"分隔
//  2. 第一个部分固定为"pcap"
//  3. 第五部分必须以".zkcn"结尾
//  4. 第五部分去掉".zkcn"后缀后，必须包含一个"_"分隔符
//  5. "_"分隔符前为Unix毫秒时间戳，后为会话ID字符串
//
// 示例:
//
//	ParseCaptureObjectKey("pcap/prod/network-capture/v1.0/1745012345678_550e8400-e29b-41d4-a716-446655440000.zkcn")
//	返回: "prod", "network-capture", "v1.0", time.UnixMilli(1745012345678), sessionID, true
func ParseCaptureObjectKey(objectKey string) (tenant, name, version string, timestamp time.Time, sessionID serializer.HexUUID, ok bool) {
	sourceParts := strings.Split(objectKey, "/")
	if len(sourceParts) != 5 {
		return
	}
	tmp := sourceParts[4]
	if !strings.HasSuffix(tmp, combine.FileDotExt) {
		return
	}
	tmp = strings.TrimRight(tmp, combine.FileDotExt)
	nameParts := strings.Split(tmp, "_")
	if len(nameParts) != 2 {
		return
	}
	// 解析时间戳部分
	timestampMillis, err := strconv.ParseInt(nameParts[0], 10, 64)
	if err != nil {
		return
	}
	timestamp = time.UnixMilli(timestampMillis)
	tenant = sourceParts[1]
	name = sourceParts[2]
	version = sourceParts[3]
	// 解析会话ID - 使用安全的UUID解析
	if sessionID, err = serializer.HexUUIDv4FromString(nameParts[1]); err == nil {
		ok = true
	}
	return
}
