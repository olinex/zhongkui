// 本文件定义 S3 对象键的命名空间约定与解析。
//
// 约定：对象键的末段（文件名）以「{namespace}.」开头，其后是原有的内容标识与扩展名：
//
//	body/request/{namespace}.{hmac}.{ext}
//	body/response/{namespace}.{hmac}.{ext}
//	sample/{model}/{uid}/{namespace}.{field}.{ext}
//
// 为什么要带命名空间：若 body 键为全局内容寻址（HMAC(内容)），键本身不含租户信息，读取授权
// 只能回查业务表确认「该键是否被我所在命名空间引用」。把命名空间写进键后，授权退化为「解析
// 键内命名空间并与请求命名空间比对」——一次字符串解析即可，无需读库；同时桶内按前缀即可
// 看到租户归属，便于审计与按租户清理。命名空间名不允许含 '.'（创建时限定字母数字与 _-），
// 因此用第一个 '.' 作为分隔符不会产生歧义。
package s3

import "strings"

// ObjectKeyNamespace 从对象键末段解析命名空间。
//
// 参数:
//   - objectKey: 完整对象键
//
// 返回:
//   - string: 键内命名空间
//   - bool: 末段不符合「{namespace}.{...}」约定时返回 false
func ObjectKeyNamespace(objectKey string) (string, bool) {
	namespace, _, ok := splitObjectKeyBase(objectKey)
	return namespace, ok
}

// ObjectKeyField 从对象键末段解析字段名（形如 {namespace}.{field}.{ext}，仅样例副本使用）。
//
// 参数:
//   - objectKey: 完整对象键
//
// 返回:
//   - string: 键内字段名
//   - bool: 末段不含字段段时返回 false
func ObjectKeyField(objectKey string) (string, bool) {
	_, rest, ok := splitObjectKeyBase(objectKey)
	if !ok {
		return "", false
	}
	// rest 形如 "<hash>.<ext>" 或 "<field>.<ext>"：去掉最后一段扩展名后即为内容标识
	if i := strings.LastIndexByte(rest, '.'); i > 0 {
		return rest[:i], true
	}
	return "", false
}

// splitObjectKeyBase 把对象键末段拆成「命名空间 + 余下部分」。
// 末段为空、无 '.' 或 '.' 位于首尾时视为不符合约定。
func splitObjectKeyBase(objectKey string) (namespace, rest string, ok bool) {
	base := objectKey[strings.LastIndexByte(objectKey, '/')+1:]
	i := strings.IndexByte(base, '.')
	if i <= 0 || i >= len(base)-1 {
		return "", "", false
	}
	return base[:i], base[i+1:], true
}
