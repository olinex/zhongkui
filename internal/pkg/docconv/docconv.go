// Package docconv 提供通用文档转文本能力：把 PDF / DOCX / Markdown / TXT 文件解析为
// Markdown 文本，供知识库（RAG）导入后复用 MarkdownChunker 的结构感知切片。本包只做
// 「字节 → Markdown 文本」的无状态转换，不含任何业务逻辑；除 eino 的文档类型与解析器
// 接口外，不依赖 pkg 之外的模块。
package docconv

import (
	// 标准库
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// Format 是文档格式的取值类型，其字符串取值即落库值。
type Format string

// 文档格式常量。取值字符串即数据库存储值，与 documentFormat 枚举类的 value 一致。
const (
	// FormatMarkdown Markdown 文档（落库值 markdown）
	FormatMarkdown Format = "markdown"
	// FormatTxt 纯文本文档（落库值 txt）
	FormatTxt Format = "txt"
	// FormatPDF PDF 文档（落库值 pdf）
	FormatPDF Format = "pdf"
	// FormatDocx Word DOCX 文档（落库值 docx）
	FormatDocx Format = "docx"
	// FormatGenerated 由代码注释自动生成的文档（叙述页等）专用分区（落库值 generated）。
	// 该格式非用户导入格式，与人工导入文档相互隔离：同步生成文档时只操作该分区的文档，
	// 绝不触碰其余格式的文档。
	FormatGenerated Format = "generated"
	// FormatNativeApi 由注册期接口目录自动生成的原生接口知识文档专用分区（落库值 native_api）。
	// 该格式非用户导入格式，与叙述页分区（generated）及人工文档相互隔离：同步接口知识时只操作
	// 该分区，绝不触碰其余格式的文档。
	FormatNativeApi Format = "native_api"
	// FormatSchema 由模型声明与迁移脚本自动生成的数据表知识文档专用分区（落库值 schema）。
	// 与接口、叙述页及人工文档隔离：同步数据表知识时只操作该分区。
	FormatSchema Format = "schema"
	// FormatCapability 由视图层能力声明自动生成的能力知识文档专用分区（落库值 capability）。
	// 与接口、数据表、叙述页及人工文档隔离：同步能力知识时只操作该分区。
	FormatCapability Format = "capability"
)

// Detect 按文件名扩展名（大小写不敏感）识别文档格式：.md/.markdown → markdown、.txt → txt、
// .pdf → pdf、.docx → docx；空文件名、无扩展名或其余扩展名返回英文错误。
func Detect(filename string) (Format, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".md", ".markdown":
		return FormatMarkdown, nil
	case ".txt":
		return FormatTxt, nil
	case ".pdf":
		return FormatPDF, nil
	case ".docx":
		return FormatDocx, nil
	default:
		return "", errors.Newf("docconv: unsupported document format %q", ext)
	}
}

// Convert 把 r 中 size 字节的文档按 format 转换为 Markdown 文本：markdown/txt 原样返回（去 BOM、
// 清洗非法 UTF-8），docx 解析 word/document.xml 转 ATX 标题与 GFM 管道表，pdf 逐页抽取文本。
func Convert(ctx context.Context, format Format, r io.ReaderAt, size int64) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", errors.WithStack(err)
	}
	switch format {
	case FormatMarkdown, FormatTxt:
		return convertPlainText(r, size)
	case FormatDocx:
		return convertDocx(r, size)
	case FormatPDF:
		return convertPDF(r, size)
	default:
		return "", errors.Newf("docconv: unsupported document format %q", format)
	}
}

// MagicHeadBytes 是格式魔数校验建议读取的文件头长度。
const MagicHeadBytes = 4096

// pdfMagic 是 PDF 文件头魔数。
var pdfMagic = []byte("%PDF-")

// zipMagic 是 ZIP 文件头魔数；DOCX 本质是 ZIP 容器。
var zipMagic = []byte("PK\x03\x04")

// ValidateMagic 按文档格式校验文件头魔数，用于在解析器接触内容前拒绝伪装成合法格式的任意字节。
// 扩展名只决定“尝试按哪种格式解析”，魔数才决定“内容是否真的是该格式”；两者都通过后仍由
// Convert 做结构解析。
//
// 参数:
//   - format: Detect 识别出的文档格式
//   - head: 文件头部字节（建议不少于 MagicHeadBytes，不足时按实际长度判断）
//
// 返回值:
//   - error: 魔数不匹配、纯文本含 NUL 字节或格式不受支持时返回英文错误
func ValidateMagic(format Format, head []byte) error {
	switch format {
	case FormatPDF:
		if !bytes.HasPrefix(head, pdfMagic) {
			return errors.New("docconv: pdf magic mismatch")
		}
	case FormatDocx:
		if !bytes.HasPrefix(head, zipMagic) {
			return errors.New("docconv: docx magic mismatch")
		}
	case FormatMarkdown, FormatTxt:
		// 纯文本必须是 UTF-8：NUL 字节通常意味着二进制内容或 UTF-16 编码，均不属于支持的文本格式。
		if bytes.IndexByte(head, 0x00) >= 0 {
			return errors.New("docconv: plain text contains NUL byte")
		}
	default:
		return errors.Newf("docconv: unsupported document format %q", format)
	}
	return nil
}
