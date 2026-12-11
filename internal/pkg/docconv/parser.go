// 本文件把 docconv 的「扩展名识别 + 文件头校验 + 字节转 Markdown」适配为 eino 的
// document/parser.Parser 接口：适配器只做格式分发与格式校验，真正的解析仍由 Convert 承担，
// 因此经 eino Loader 接入与直接调用 Convert 得到的正文完全一致。
package docconv

import (
	// 标准库
	"bytes"
	"context"
	"io"
	"maps"

	// 第三方
	"github.com/cloudwego/eino/components/document/parser"
	"github.com/cloudwego/eino/schema"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// Parser 是 docconv 的 eino 适配器，实现 eino document/parser.Parser 接口：按源 URI 的扩展名
// 选择文档格式（Detect），校验文件头魔数（ValidateMagic）后经 Convert 把整份文件转为 Markdown
// 文本，并以单个文档返回。切块与向量化不属解析职责，仍由调用方负责。
type Parser struct{}

// 编译期断言：Parser 必须实现 eino 的 document/parser.Parser 接口。
var _ parser.Parser = (*Parser)(nil)

// NewParser 构造 docconv 的 eino 解析器适配器；适配器无状态，可全局复用。
func NewParser() *Parser {
	return &Parser{}
}

// Parse 解析 reader 中的文档并返回单个 Markdown 文本文档。
//
// 格式取自 parser.WithURI 传入的源 URI：URI 为空或扩展名不受支持时返回英文错误；文件头魔数与
// 格式不匹配时同样返回错误，校验口径与知识库导入链路一致。返回文档的 MetaData 合并 opts 中的
// ExtraMeta 并写入源 URI，ID 留空交由调用方分配。整份内容会被读入内存，Convert 需要 ReaderAt
// 与确定长度；知识库导入链路在上传侧已有体积上限，故不在此重复限制。
func (p *Parser) Parse(ctx context.Context, reader io.Reader, opts ...parser.Option) ([]*schema.Document, error) {
	common := parser.GetCommonOptions(&parser.Options{}, opts...)
	if common.URI == "" {
		return nil, errors.New("docconv: empty source uri")
	}
	format, err := Detect(common.URI)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	head := data
	if len(head) > MagicHeadBytes {
		head = head[:MagicHeadBytes]
	}
	if err := ValidateMagic(format, head); err != nil {
		return nil, errors.WithStack(err)
	}
	text, err := Convert(ctx, format, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	meta := make(map[string]any, len(common.ExtraMeta)+1)
	maps.Copy(meta, common.ExtraMeta)
	meta[parser.MetaKeySource] = common.URI
	return []*schema.Document{{Content: text, MetaData: meta}}, nil
}
