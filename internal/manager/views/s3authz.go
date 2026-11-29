// 本文件实现流量正文（S3 body）对象键的对象级授权。
//
// 背景：body 内容在 S3 中以对象键定位。对象键的末段以「{namespace}.」开头（约定见
// internal/pkg/s3/key.go），因此归属判定不需要回查业务表——解析键内命名空间并与当前请求
// 命名空间比对即可。之所以还要做这一层：字段级 RBAC 只说明「可看该字段」，不说明「可看任意
// 对象键」；对象键由客户端提交，必须确认它指向的是本命名空间的对象。
//
// 授权成立需同时满足：
//   - 模型与字段已登记（默认拒绝未登记的组合）；
//   - 对象键前缀合法，且前缀（或样例键内的字段段）与请求字段一致，避免跨字段误放行；
//   - 键内命名空间 == 当前请求命名空间。
//
// 安全性说明：对象键由服务端生成（body 为带密钥 HMAC、样例为随机 UUID + 命名空间段），
// 客户端只能"点名"已有键。即使伪造出「本命名空间 + 不存在的标识」的键，对应对象不存在，
// 读取/复制只会得到 404，不存在越权读取他人对象的路径。

package views

import (
	"strings"

	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/tagengine"
)

// 可授权的流量正文字段 json 名（与模型字段的 json 标签、明文接口 field 入参、
// 样例 input 键名三者一致）。
const (
	// trafficBodyReqField HTTP 请求正文对象键字段
	trafficBodyReqField = "reqBody"
	// trafficBodyRspField HTTP 响应正文对象键字段
	trafficBodyRspField = "rspBody"
)

// trafficBodyModels 可携带流量正文对象的模型归一化集合。
// 键同时接受明文查看注册名（"http-transport"，权限点 object 的 model 段）与 tagengine
// 类型键（样例接口的 model 入参）；目前仅 HTTP 流量正文经 S3 存储，未登记的模型一律拒绝。
var trafficBodyModels = map[string]struct{}{
	"http-transport": {},
	tagengine.MustTypeKey(&network.HttpTransport{}): {},
}

// trafficBodyFields 可授权的流量正文字段清单（仅 HTTP 请求 / 响应正文），未登记的一律拒绝。
var trafficBodyFields = map[string]struct{}{
	trafficBodyReqField: {},
	trafficBodyRspField: {},
}

// AuthorizeTrafficBodyObject 校验流量正文对象键指向当前命名空间下目标模型的该字段。
//
// model 接受明文查看注册名或 tagengine 类型键；field 为字段 json 名；objectKey 为待校验对象键。
// 判定全部在内存中完成（前缀 → 字段绑定，末段 → 命名空间比对），不读数据库；
// 不匹配统一返回 404（避免向调用方泄露对象键是否存在）。
//
// 供明文查看（读取）与标签规则样例创建（服务端复制）共用。
func AuthorizeTrafficBodyObject(c *gin.Context, model, field, objectKey string) *response.CodeError {
	if _, ok := trafficBodyModels[model]; !ok {
		return response.ErrDefaultPageNotFound
	}
	if _, ok := trafficBodyFields[field]; !ok {
		return response.ErrDefaultPageNotFound
	}
	if !validTrafficBodyObjectKey(objectKey) {
		return response.ErrDefaultPageNotFound
	}
	// 前缀（样例为键内字段段）与请求字段必须一致：字段权限不能跨用到另一个字段的对象上
	switch {
	case strings.HasPrefix(objectKey, s3.BodyRequestPrefix):
		if field != trafficBodyReqField {
			return response.ErrDefaultPageNotFound
		}
	case strings.HasPrefix(objectKey, s3.BodyResponsePrefix):
		if field != trafficBodyRspField {
			return response.ErrDefaultPageNotFound
		}
	case strings.HasPrefix(objectKey, s3.SamplePrefix):
		if keyField, ok := s3.ObjectKeyField(objectKey); !ok || keyField != field {
			return response.ErrDefaultPageNotFound
		}
	default:
		return response.ErrDefaultPageNotFound
	}
	// 命名空间归属：键内命名空间必须等于请求命名空间
	namespace, err := middlewares.GetNamespace(c)
	if err != nil {
		return err
	}
	if keyNamespace, ok := s3.ObjectKeyNamespace(objectKey); !ok || keyNamespace != namespace {
		return response.ErrDefaultPageNotFound
	}
	return nil
}

// validTrafficBodyObjectKey 校验对象键的基本形态：非空、不以 / 开头、不含 ..。
// 合法对象键均由上传侧以「前缀 + 命名空间.内容标识 + 扩展名」拼接，不含路径回溯片段。
func validTrafficBodyObjectKey(objectKey string) bool {
	if objectKey == "" {
		return false
	}
	if strings.HasPrefix(objectKey, "/") {
		return false
	}
	return !strings.Contains(objectKey, "..")
}
