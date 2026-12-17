// 本文件提供视图层通用的中间件链类型：把访问控制中间件按语义顺序固定为一条链，
// 各业务域注册路由时直接展开传给 gin.RouterGroup.Group。
package views

import "github.com/gin-gonic/gin"

// Chain 是中间件链的具名切片类型。存在的意义是把「顺序即语义」的访问控制链
// （如租户链）作为一个整体类型传递，避免注册函数散落裸切片。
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

// Then 把处理函数接到链尾，返回「链 + 处理函数」的新链；调用方展开后交给
// gin.RouterGroup.POST / GET（如 `access.Login.Then(handler)...`）。
// 用于「单条路由挂链」的场景（登录 / 刷新令牌），避免在各域重复拼装中间件。
//
// 参数:
//   - handler: 链尾的处理函数
//
// 返回值:
//   - Chain: 链 + 处理函数；原链保持不变
func (c Chain) Then(handler gin.HandlerFunc) Chain {
	sequence := make(Chain, 0, len(c)+1)
	sequence = append(sequence, c...)
	return append(sequence, handler)
}
