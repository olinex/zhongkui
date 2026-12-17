package tag

import (
	"context"
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/minio/minio-go/v7"

	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/utils"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/combine"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
)

// 样例 S3 body 副本管理：
// 创建标签规则样例时将目标模型引用到的 S3 body 对象服务端复制到样例专属前缀
// （sample/{model}/{uid}/{tenant}.{field}.zkcn，uid 为每次创建生成的随机 UUID，
// 租户段使读取授权只需解析对象键即可判定归属），
// 该前缀不在桶生命周期规则内，副本永久保留；删除样例时同步删除其引用的全部 S3 对象。

// SampleS3Fields 各可打标模型的 S3 body 字段清单（键为可打标模型键，与样例接口 model 入参一致）。
// 字段名为模型字段的 json 名，与明文查看接口的 field 入参一致；h1 / h2 两条明文传输链路
// 都以 S3Crypto 字段存正文对象键。新增含 S3 body 字段的模型时在此补充注册。
var SampleS3Fields = map[models.TaggableModelKey][]string{
	models.TaggableModelKeyHttpTransport:  {"reqBody", "rspBody"},
	models.TaggableModelKeyHttp2Transport: {"reqBody", "rspBody"},
}

// sampleObjectKey 构造样例 S3 body 副本对象键：sample/{model}/{uid}/{tenant}.{field}.zkcn。
// uid 为每次创建样例生成的随机 UUID，保证每个样例独占其副本，删除互不影响；
// 租户段与 body 键保持同一约定（见 internal/pkg/s3/key.go），供授权时解析归属。
func sampleObjectKey(tenant string, model models.TaggableModelKey, uid, field string) string {
	return fmt.Sprintf("%s%s/%s/%s.%s.%s", s3.SamplePrefix, model, uid, tenant, field, combine.FileExt)
}

// SampleBodyObjectKeys 提取 input 中目标模型各 S3 body 字段的对象键（field → key）。
// 字段缺失或值为空字符串时跳过（空 body 无对象，不参与复制/删除）；
// 字段值非字符串时返回错误。
func SampleBodyObjectKeys(model models.TaggableModelKey, input map[string]any) (map[string]string, error) {
	keys := make(map[string]string, len(SampleS3Fields[model]))
	for _, field := range SampleS3Fields[model] {
		value, ok := input[field]
		if !ok {
			continue
		}
		key, ok := value.(string)
		if !ok {
			return nil, response.CreateTagRuleSampleInputError("sampleFieldNotString", field, model)
		}
		if key == "" {
			continue
		}
		keys[field] = key
	}
	return keys, nil
}

// CopySampleS3Objects 将 input 中目标模型引用到的 S3 body 对象复制为样例专属副本，
// 并将 input 中的对应字段原地改写为副本对象键。
// 每个源对象键在复制前经对象级授权（utils.AuthorizeTrafficBodyObject）：
// 源键须归属当前请求租户下该模型的对应字段，否则拒绝——否则服务端复制会变成
// 跨租户对象读取（用请求体里的任意对象键把他人流量正文复制成自己的样例副本）。
// 源对象不存在（如已被生命周期过期删除）时返回错误，由调用方拒绝创建。
// 返回的 cleanup 用于复制中途失败或后续落库失败时回滚已生成的副本对象。
func CopySampleS3Objects(c *gin.Context, client *s3.S3Client, model models.TaggableModelKey, input map[string]any, uid string) (cleanup func(), err error) {
	keys, err := SampleBodyObjectKeys(model, input)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	tenant, nsErr := middlewares.GetTenant(c)
	if nsErr != nil {
		return nil, nsErr
	}
	copied := make([]string, 0, len(keys))
	for field, src := range keys {
		if authzErr := utils.AuthorizeTrafficBodyObject(tenant, models.ModelKey(model), field, src); authzErr != nil {
			return func() { _ = removeSampleObjects(c, client, copied) }, authzErr
		}
		dst := sampleObjectKey(tenant, model, uid, field)
		if err := client.CopyObject(c, src, dst); err != nil {
			return func() { _ = removeSampleObjects(c, client, copied) }, errors.WithStack(err)
		}
		copied = append(copied, dst)
		input[field] = dst
	}
	return func() { _ = removeSampleObjects(c, client, copied) }, nil
}

// DeleteSampleS3Objects 删除样例引用的 S3 body 对象。
// 仅删除样例专属前缀（s3.SamplePrefix）下的副本：input 由请求写入，可能被篡改成他人的
// 真实流量正文对象键，若不限制前缀，删除样例即可删掉任意对象（含其它租户正文）。
// 非该前缀的对象键直接跳过（不删除），保持「不存在即成功」的幂等语义。
func DeleteSampleS3Objects(ctx context.Context, client *s3.S3Client, model models.TaggableModelKey, input map[string]any) error {
	keys, err := SampleBodyObjectKeys(model, input)
	if err != nil {
		return errors.WithStack(err)
	}
	objects := make([]string, 0, len(keys))
	for _, key := range keys {
		if !strings.HasPrefix(key, s3.SamplePrefix) {
			continue
		}
		objects = append(objects, key)
	}
	return removeSampleObjects(ctx, client, objects)
}

// removeSampleObjects 批量删除 S3 对象；任一删除失败即返回错误。
// minio RemoveObject 对不存在的对象幂等返回成功，重复执行安全。
func removeSampleObjects(ctx context.Context, client *s3.S3Client, keys []string) error {
	for _, key := range keys {
		if err := client.RemoveObject(ctx, key, minio.RemoveObjectOptions{}); err != nil {
			return errors.WithStack(err)
		}
	}
	return nil
}
