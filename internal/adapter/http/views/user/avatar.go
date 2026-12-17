package user

import (
	// 标准库
	"bytes"
	"image"
	"io"
	"net/http"
	"time"

	// 第三方
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"

	// 解码器注册：image.DecodeConfig 需要对应格式的解码器才能识别 PNG / JPEG
	_ "image/jpeg"
	_ "image/png"
)

const (
	// maxAvatarBytes 是头像内容的体积上限（256 KiB），与 user_avatars.content 的 CHECK 约束一致
	maxAvatarBytes = 256 * 1024
	// maxAvatarEdge 是 PNG / JPEG 允许的最大宽高（像素）：只校验图片头里的尺寸，
	// 避免恶意构造的小体积文件在解码后膨胀成巨量像素
	maxAvatarEdge = 4096
	// multipartOverhead 是 multipart 表单边界与普通字段的预留开销，
	// 请求体上限取 maxAvatarBytes + 该值，使「文件本身合规」的请求不会因表单封装被误拒
	multipartOverhead = 8 * 1024
)

// UserAvatarOut 定义头像上传的输出结构体。
// 仅返回新的更新时间，前端据此判断已缓存的头像字节是否需要重新拉取。
type UserAvatarOut struct {
	// UpdatedAt 本次上传后的头像更新时间
	UpdatedAt time.Time `json:"updatedAt"`
}

// UserSelfAvatarUpload 处理当前用户上传自定义头像的请求
// 路由：POST /api/v1/user/self/avatar/upload
// 请求：multipart/form-data，字段名 file，须为最后一个表单部分。
//
// 校验顺序：请求体限流 → 流式解析表单 → 体积上限 → 内容嗅探 → PNG/JPEG 解码与边长校验。
// 落库按 user_union_id 主键冲突覆盖，同一用户始终只有一行；任一校验失败都不写库。
func UserSelfAvatarUpload(c *gin.Context, deps views.Deps) {
	// 请求体上限（含 multipart 表单开销）：先按 Content-Length 早拒，再用 MaxBytesReader
	// 兜底分块传输 / 长度未知的场景，二者共同保证超限请求以按请求语言本地化的错误返回 400。
	if c.Request.ContentLength > maxAvatarBytes+multipartOverhead {
		response.CreateBadBodyMessageError("avatarTooLarge", maxAvatarBytes).AbortWithGinH(c)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxAvatarBytes+multipartOverhead)
	// 头像接口不接受任何普通表单字段，回调仅用于消费 file 之前的普通字段（约定为最后一个部分）
	file, err := views.ReadMultipartFile(c, func(string, []byte) {})
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			response.CreateBadBodyMessageError("avatarTooLarge", maxAvatarBytes).AbortWithGinH(c)
			return
		}
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	if file == nil {
		response.CreateBadBodyMessageError("avatarFileRequired").AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	// 多读 1 字节用于判定「超限」：头像本就要整体持在内存里，故不做流式落库
	content, err := io.ReadAll(io.LimitReader(file, maxAvatarBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			response.CreateBadBodyMessageError("avatarTooLarge", maxAvatarBytes).AbortWithGinH(c)
			return
		}
		logger.Errorf(c, nil, "cannot read uploaded avatar, cause: %v", err)
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	if len(content) > maxAvatarBytes {
		response.CreateBadBodyMessageError("avatarTooLarge", maxAvatarBytes).AbortWithGinH(c)
		return
	}
	// 以内容嗅探而非扩展名 / 客户端声明判定类型：后者由客户端提供，无法作为格式凭据
	contentType := http.DetectContentType(content)
	switch contentType {
	case base.MediaTypePNG, base.MediaTypeJPEG:
		// 只读图片头取尺寸：既能确认可解码，也能在不真正解码像素的前提下拒绝超大尺寸
		cfg, _, decodeErr := image.DecodeConfig(bytes.NewReader(content))
		if decodeErr != nil || cfg.Width <= 0 || cfg.Height <= 0 ||
			cfg.Width > maxAvatarEdge || cfg.Height > maxAvatarEdge {
			response.CreateBadBodyMessageError("avatarInvalidImage").AbortWithGinH(c)
			return
		}
	case base.MediaTypeWebP:
		// 标准库没有 WebP 解码器：仅信任嗅探结果与体积上限，不额外做尺寸校验
	default:
		response.CreateBadBodyMessageError("avatarUnsupportedFormat").AbortWithGinH(c)
		return
	}
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	db := deps.Core.Database(c)
	now := time.Now()
	avatar := core.UserAvatar{
		UserUnionID: user.UnionID,
		Content:     content,
		ContentType: contentType,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	// 重复上传覆盖同一行：user_union_id 为主键，冲突时只更新内容、类型与更新时间（保留首次上传时间）。
	// users.avatar_updated_at 与头像行同事务更新：授权信息读整行用户即可拿到头像版本，无需再查本表。
	if err := db.Transaction(func(tx *database.DB) error {
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_union_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"content", "content_type", "updated_at"}),
		}).Create(&avatar).Error; err != nil {
			return err
		}
		return tx.Model(&core.User{}).Where("union_id = ?", user.UnionID).
			UpdateColumns(map[string]any{"avatar_updated_at": now}).Error
	}); err != nil {
		logger.Errorf(c, nil, "cannot save avatar of user %s, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinW(c, UserAvatarOut{UpdatedAt: now})
}

// UserSelfAvatarGet 处理读取当前用户头像的请求
// 路由：POST /api/v1/user/self/avatar/get
// 响应：头像原始字节，Content-Type 取落库时记录的类型；无头像返回 404。
//
// 内容只经内存持有，且不做浏览器缓存协商：头像随版本变化，由 authorization-info 的
// avatarUpdatedAt 驱动前端重新拉取，故显式要求不缓存。
func UserSelfAvatarGet(c *gin.Context, deps views.Deps) {
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	db := deps.Core.Database(c)
	var avatar core.UserAvatar
	if err := db.Take(&avatar, "user_union_id = ?", user.UnionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		logger.Errorf(c, nil, "cannot load avatar of user %s, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Data(http.StatusOK, avatar.ContentType, avatar.Content)
}

// UserSelfAvatarRemove 处理移除当前用户头像的请求
// 路由：POST /api/v1/user/self/avatar/remove
// 幂等：无论此前是否有头像都返回成功，前端随后回退到本地生成的默认头像。
func UserSelfAvatarRemove(c *gin.Context, deps views.Deps) {
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	db := deps.Core.Database(c)
	// 头像行与 users.avatar_updated_at 同事务清理，保证授权信息下发的头像版本不会指向已删除的头像
	if err := db.Transaction(func(tx *database.DB) error {
		if err := tx.Where("user_union_id = ?", user.UnionID).Delete(&core.UserAvatar{}).Error; err != nil {
			return err
		}
		return tx.Model(&core.User{}).Where("union_id = ?", user.UnionID).
			UpdateColumns(map[string]any{"avatar_updated_at": nil}).Error
	}); err != nil {
		logger.Errorf(c, nil, "cannot remove avatar of user %s, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}
