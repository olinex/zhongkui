// 本文件定义 S3 对象键的租户约定与解析。
//
// 约定：对象键的末段（文件名）以「{tenant}.」开头，其后是原有的内容标识与扩展名：
//
//	body/request/{tenant}.{hmac}.{ext}
//	body/response/{tenant}.{hmac}.{ext}
//	sample/{model}/{uid}/{tenant}.{field}.{ext}
//
// 为什么要带租户：若 body 键为全局内容寻址（HMAC(内容)），键本身不含租户信息，读取授权
// 只能回查业务表确认「该键是否被我所在租户引用」。把租户写进键后，授权退化为「解析
// 键内租户并与请求租户比对」——一次字符串解析即可，无需读库；同时桶内按前缀即可
// 看到租户归属，便于审计与按租户清理。租户名不允许含 '.'（创建时限定字母数字与 _-），
// 因此用第一个 '.' 作为分隔符不会产生歧义。
package s3

import "strings"

// ObjectKeyTenant 从对象键末段解析租户。
//
// 参数:
//   - objectKey: 完整对象键
//
// 返回:
//   - string: 键内租户
//   - bool: 末段不符合「{tenant}.{...}」约定时返回 false
func ObjectKeyTenant(objectKey string) (string, bool) {
	tenant, _, ok := splitObjectKeyBase(objectKey)
	return tenant, ok
}

// ObjectKeyField 从对象键末段解析字段名（形如 {tenant}.{field}.{ext}，仅样例副本使用）。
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

// splitObjectKeyBase 把对象键末段拆成「租户 + 余下部分」。
// 末段为空、无 '.' 或 '.' 位于首尾时视为不符合约定。
func splitObjectKeyBase(objectKey string) (tenant, rest string, ok bool) {
	base := objectKey[strings.LastIndexByte(objectKey, '/')+1:]
	i := strings.IndexByte(base, '.')
	if i <= 0 || i >= len(base)-1 {
		return "", "", false
	}
	return base[:i], base[i+1:], true
}
