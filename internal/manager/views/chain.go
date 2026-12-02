// 本文件提供视图层通用的中间件链组合工具：把「公共访问控制链」与「各域追加的依赖中间件」
// 以不可变拼接的方式组合，直接展开传给 gin.RouterGroup.Group，避免为每种组合单独包装方法。
package views

import "github.com/gin-gonic/gin"

// Chain 是中间件链的组合单元。它只是 []gin.HandlerFunc 的具名类型，便于以 Append 语义复用
// 前缀链：同一个前缀（如租户访问控制链）可被多个路由组各自追加领域中间件，互不影响。
type Chain []gin.HandlerFunc

// NewChain 用给定中间件（按执行顺序）创建一条链。
//
// 参数:
//   - handlers: 按执行顺序排列的中间件
//
// 返回值:
//   - Chain: 新建的中间件链
func NewChain(handlers ...gin.HandlerFunc) Chain {
	return Chain(append([]gin.HandlerFunc(nil), handlers...))
}

// Append 返回「当前链 + handlers」的新链，不修改原链。
// 复制而非原地 append：前缀链可能被多个路由组共享，原地追加会因底层数组复用互相污染。
//
// 参数:
//   - handlers: 追加到链尾的中间件（按执行顺序）
//
// 返回值:
//   - Chain: 追加后的新链；原链保持不变
func (c Chain) Append(handlers ...gin.HandlerFunc) Chain {
	if len(handlers) == 0 {
		return c
	}
	next := make(Chain, 0, len(c)+len(handlers))
	next = append(next, c...)
	return append(next, handlers...)
}

// Handlers 返回链的底层切片副本。调用方通常直接对 Chain 展开（`chain...`），
// 需要显式切片形态时（如存入结构体字段为 []gin.HandlerFunc）使用本方法。
//
// 返回值:
//   - []gin.HandlerFunc: 中间件切片副本
func (c Chain) Handlers() []gin.HandlerFunc {
	return append([]gin.HandlerFunc(nil), c...)
}
