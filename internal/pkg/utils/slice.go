package utils

// 本文件承载与业务无关的切片通用能力，供各层复用，避免在模型层 / 视图层各自实现同一份去重逻辑。

// Unique 按出现顺序返回 values 去重后的切片；nil 输入返回空切片（非 nil）。
// 参数:
//   - values: 待去重的切片，元素类型须可比较
//
// 返回:
//   - []T: 去重后的切片，保持首次出现的顺序
func Unique[T comparable](values []T) []T {
	seen := make(map[T]struct{}, len(values))
	out := make([]T, 0, len(values))
	for _, value := range values {
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
