// 本文件验证分块索引入口的「清洗 + 切片模式」链路：清洗按文档来源选择画像（代码生成分区按
// markdown 画像清洗），切片模式每次索引时按当前参数选择（structural / recursive / semantic），
// 语义模式没有可用对话模型时回落 recursive。不落库的用例直接驱动 chunkDocument；落库不变量
// （分块正文已清洗、文档摘要仍基于未清洗原文、模式切换即时生效）用 PostgreSQL 测试库验证。

package knowledge

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/embedding"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// pdfChunkSample 是 docconv 由 PDF 转换出的样文：`## Page N` 分页、跨页重复页眉、短横线页码与
// 页内软换行的段落（清洗画像应删除页眉页码并合并软换行）。
var pdfChunkSample = strings.Join([]string{
	"## Page 1",
	"",
	"ACME 内部资料",
	"",
	"- 1 -",
	"",
	"网络流量分析与协议识别平台",
	"",
	"本平台用于采集网络流量，",
	"并对协议进行深度解析。",
	"",
	"## Page 2",
	"",
	"ACME 内部资料",
	"",
	"- 2 -",
	"",
	"采集端基于 XDP 实现，",
	"管理端提供可视化分析能力。",
	"",
	"## Page 3",
	"",
	"ACME 内部资料",
	"",
	"- 3 -",
	"",
	"部署形态包括单机与集群，",
	"两种形态共用同一套接口。",
}, "\n")

// headingDocSample 是含 ATX 标题的 markdown 样文：structural 模式把标题行只写进 headingPath，
// recursive 模式把标题行保留在分块正文中，据此可判别生效模式。
var headingDocSample = strings.Join([]string{
	"# 采集端",
	"",
	"采集端基于 XDP 实现，提供高性能抓包能力。",
	"",
	"# 管理端",
	"",
	"管理端提供可视化分析能力。",
}, "\n")

// fixedEmbedder 是返回固定维度零向量的向量化替身：pgvector 列要求维度一致，空向量无法写入。
type fixedEmbedder struct {
	// dim 向量维度
	dim int
}

// EmbedStrings 返回与入参等长的零向量表。
func (e fixedEmbedder) EmbedStrings(_ context.Context, texts []string, _ ...embedding.Option) ([][]float64, error) {
	out := make([][]float64, len(texts))
	for i := range out {
		out[i] = make([]float64, e.dim)
	}
	return out, nil
}

// failingChatResolver 模拟 flash 档位未绑定：解析对话客户端返回英文错误。
func failingChatResolver(models.Slot) (model.BaseChatModel, error) {
	return nil, errors.New("ai: chat slot flash is not bound")
}

// newChunkTestIndex 构造只覆盖清洗与切片链路的索引实例（不访问数据库）。
func newChunkTestIndex(t *testing.T, overrides map[string]string, chats llmaccess.ChatResolver) *Knowledge {
	t.Helper()
	return &Knowledge{params: aitest.Params(t, overrides), chats: chats}
}

// newChunkTestDocument 构造只带清洗与切片所需字段的知识文档。内嵌字段 Model 显式给值而不使用
// 提升字段 ID（提升字段作为结构体字面量键需要 go1.27 及以上语言版本，显式写法与视图层一致）。
func newChunkTestDocument(format docconv.Format, content string) *ai.KnowledgeDocument {
	return &ai.KnowledgeDocument{
		Model:      gorm.Model{ID: 1},
		TenantName: "default",
		Title:      "测试文档",
		Format:     format,
		Content:    serializer.NewCrypto([]byte(content)),
	}
}

// chunkContentsOf 把分块文档的正文取为字符串切片，便于断言。
func chunkContentsOf(chunks []*schema.Document) []string {
	out := make([]string, 0, len(chunks))
	for _, c := range chunks {
		out = append(out, c.Content)
	}
	return out
}

// assertNotContains 断言所有分块正文都不含指定片段。
func assertNotContains(t *testing.T, label string, contents []string, forbidden string) {
	t.Helper()
	for i, content := range contents {
		if strings.Contains(content, forbidden) {
			t.Fatalf("%s: 分块 %d 正文含噪声 %q:\n%s", label, i, forbidden, content)
		}
	}
}

// TestChunkDocument_PDFCleansPageNoise 校验 PDF 画像下的分块正文不含页眉、页码与页标题，
// 且页内软换行已被合并。
func TestChunkDocument_PDFCleansPageNoise(t *testing.T) {
	index := newChunkTestIndex(t, nil, nil)
	doc := newChunkTestDocument(docconv.FormatPDF, pdfChunkSample)
	chunks, err := index.chunkDocument(context.Background(), doc)
	if err != nil {
		t.Fatalf("chunkDocument(pdf) error = %v", err)
	}
	contents := chunkContentsOf(chunks)
	if len(contents) == 0 {
		t.Fatal("chunkDocument(pdf) 未产出分块")
	}
	for _, forbidden := range []string{"ACME 内部资料", "- 1 -", "- 2 -", "## Page"} {
		assertNotContains(t, "pdf", contents, forbidden)
	}
	joined := strings.Join(contents, "\n")
	if want := "本平台用于采集网络流量，并对协议进行深度解析。"; !strings.Contains(joined, want) {
		t.Fatalf("pdf 软换行未合并，分块正文 = %q", joined)
	}
}

// TestChunkDocument_GeneratedPartitionCleansMarkdown 校验代码生成分区按 markdown 画像清洗：
// 结构外整理行尾空白、宽空格与连续空行，围栏代码块内容逐字节保留，且文档正文（解析原文）不被改写。
func TestChunkDocument_GeneratedPartitionCleansMarkdown(t *testing.T) {
	fence := "```json\n{\"a\":  1,\u00a0}\n```"
	raw := strings.Join([]string{
		"# 原生接口",
		"",
		"接口说明   ",
		"",
		"",
		"",
		fence,
		"NBSP\u00a0与全角\u3000空格",
	}, "\n")
	index := newChunkTestIndex(t, nil, nil)
	doc := newChunkTestDocument(docconv.FormatGenerated, raw)
	chunks, err := index.chunkDocument(context.Background(), doc)
	if err != nil {
		t.Fatalf("chunkDocument(generated) error = %v", err)
	}
	joined := strings.Join(chunkContentsOf(chunks), "\n")
	if !strings.Contains(joined, fence) {
		t.Fatalf("围栏代码块被改写，分块正文 = %q", joined)
	}
	if strings.Contains(joined, "接口说明   ") {
		t.Fatalf("行尾空白未被裁剪，分块正文 = %q", joined)
	}
	if !strings.Contains(joined, "NBSP 与全角 空格") {
		t.Fatalf("宽空格未归一，分块正文 = %q", joined)
	}
	if got := string(doc.Content.Value()); got != raw {
		t.Fatalf("文档正文被清洗回写:\n%q\n期望原文:\n%q", got, raw)
	}
}

// TestChunkDocument_ModeSwitch 校验切片模式每次按当前参数生效：structural 的标题行只进
// headingPath，切换 recursive 后标题行保留在分块正文中，无需重建索引组件。
func TestChunkDocument_ModeSwitch(t *testing.T) {
	ctx := context.Background()
	doc := newChunkTestDocument(docconv.FormatMarkdown, headingDocSample)

	structural, err := newChunkTestIndex(t, nil, nil).chunkDocument(ctx, doc)
	if err != nil {
		t.Fatalf("chunkDocument(structural) error = %v", err)
	}
	structuralText := strings.Join(chunkContentsOf(structural), "\n")
	if strings.Contains(structuralText, "# 采集端") {
		t.Fatalf("structural 分块正文不应含标题行:\n%s", structuralText)
	}

	recursive, err := newChunkTestIndex(t, map[string]string{"chunking.mode": string(llm.ChunkModeRecursive)}, nil).
		chunkDocument(ctx, doc)
	if err != nil {
		t.Fatalf("chunkDocument(recursive) error = %v", err)
	}
	recursiveText := strings.Join(chunkContentsOf(recursive), "\n")
	if !strings.Contains(recursiveText, "采集端") {
		t.Fatalf("recursive 分块正文应保留标题行:\n%s", recursiveText)
	}
	if len(recursive) == 0 {
		t.Fatal("recursive 模式未产出分块")
	}
}

// TestChunkDocument_SemanticFallsBackWithoutChat 校验语义模式在没有可用对话模型时回落
// recursive 完成切片：resolver 缺失与 resolver 报错两种情形都不返回错误且仍有分块产出。
func TestChunkDocument_SemanticFallsBackWithoutChat(t *testing.T) {
	cases := []struct {
		name  string
		chats llmaccess.ChatResolver
	}{
		{name: "无 resolver", chats: nil},
		{name: "档位未绑定", chats: failingChatResolver},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			index := newChunkTestIndex(t, map[string]string{"chunking.mode": string(llm.ChunkModeSemantic)}, tc.chats)
			chunks, err := index.chunkDocument(context.Background(), newChunkTestDocument(docconv.FormatMarkdown, headingDocSample))
			if err != nil {
				t.Fatalf("chunkDocument(semantic) error = %v", err)
			}
			if len(chunks) == 0 {
				t.Fatal("chunkDocument(semantic) 回落 recursive 后未产出分块")
			}
			// 回落结果为 recursive 口径：标题行保留在分块正文中
			if joined := strings.Join(chunkContentsOf(chunks), "\n"); !strings.Contains(joined, "采集端") {
				t.Fatalf("语义回落结果不符合 recursive 口径:\n%s", joined)
			}
		})
	}
}

// TestIndexDocument_CleanChunksRawHashAndModeSwitch 在 PostgreSQL 测试库上验证入库不变量：
// 分块正文不含 PDF 页眉页脚页码、文档摘要仍基于未清洗原文、切换模式后重建索引按新模式产出、
// 语义模式无对话模型时回落 recursive 且索引成功（解析任务据此可把文档置为 ready）。
func TestIndexDocument_CleanChunksRawHashAndModeSwitch(t *testing.T) {
	ctx := context.Background()
	db := testdb.Core(t)
	doc := &ai.KnowledgeDocument{
		TenantName: "default",
		Title:      "PDF 样文",
		Content:    serializer.NewCrypto([]byte(pdfChunkSample)),
		Format:     docconv.FormatPDF,
		Status:     models.KnowledgeDocStatusPending,
	}
	if err := db.WithContext(ctx).Create(doc).Error; err != nil {
		t.Fatalf("创建知识文档失败：%v", err)
	}
	embedder := fixedEmbedder{dim: 1536}

	// 阶段一：structural 模式入库，分块正文已清洗
	structural, err := NewKnowledge(db, embedder, nil, aitest.Params(t, nil), nil)
	if err != nil {
		t.Fatalf("NewKnowledge error = %v", err)
	}
	if err := structural.IndexDocument(ctx, doc); err != nil {
		t.Fatalf("IndexDocument(structural) error = %v", err)
	}
	for _, forbidden := range []string{"ACME 内部资料", "- 1 -", "## Page"} {
		assertNotContains(t, "structural", loadChunkContents(t, ctx, db, doc.ID), forbidden)
	}
	// 文档摘要仍基于未清洗的解析原文：清洗若参与摘要计算，此处必然不一致
	reloaded := reloadKnowledgeDocument(t, ctx, db, doc.ID)
	wantHash, err := crypto.DigestForField(&ai.KnowledgeDocument{}, "hash", "json", []byte(pdfChunkSample))
	if err != nil {
		t.Fatalf("计算期望摘要失败：%v", err)
	}
	if reloaded.Hash.Digest() != wantHash {
		t.Fatalf("文档摘要 = %q, 期望未清洗原文摘要 %q", reloaded.Hash.Digest(), wantHash)
	}

	// 阶段二：切换到 recursive 模式重建索引，headingPath 口径的页标题行改由正文保留
	recursive, err := NewKnowledge(db, embedder, nil, aitest.Params(t, map[string]string{"chunking.mode": string(llm.ChunkModeRecursive)}), nil)
	if err != nil {
		t.Fatalf("NewKnowledge(recursive) error = %v", err)
	}
	if err := recursive.Reindex(ctx, &reloaded); err != nil {
		t.Fatalf("Reindex(recursive) error = %v", err)
	}
	recursiveContents := loadChunkContents(t, ctx, db, doc.ID)
	if joined := strings.Join(recursiveContents, "\n"); !strings.Contains(joined, "## Page 1") {
		t.Fatalf("recursive 模式分块正文应保留页标题行:\n%s", joined)
	}

	// 阶段三：语义模式没有可用对话模型时回落 recursive，索引仍成功并产出分块
	semantic, err := NewKnowledge(db, embedder, nil, aitest.Params(t, map[string]string{"chunking.mode": string(llm.ChunkModeSemantic)}), nil)
	if err != nil {
		t.Fatalf("NewKnowledge(semantic) error = %v", err)
	}
	if err := semantic.Reindex(ctx, &reloaded); err != nil {
		t.Fatalf("Reindex(semantic) error = %v", err)
	}
	semanticDoc := reloadKnowledgeDocument(t, ctx, db, doc.ID)
	if semanticDoc.ChunkCount == 0 {
		t.Fatal("语义模式回落 recursive 后分块数为 0")
	}

	// 阶段四：租户级重建同样按文档格式选清洗画像（查询须带出 format，否则退回直通画像）
	if _, err := semantic.ReindexTenant(ctx, "default", nil); err != nil {
		t.Fatalf("ReindexTenant(default) error = %v", err)
	}
	for _, forbidden := range []string{"ACME 内部资料", "- 1 -"} {
		assertNotContains(t, "reindex-tenant", loadChunkContents(t, ctx, db, doc.ID), forbidden)
	}
}

// loadChunkContents 按分块序号升序读取文档分块正文（经 crypto 序列化器解密）。
func loadChunkContents(t *testing.T, ctx context.Context, db *database.DB, docID uint) []string {
	t.Helper()
	var rows []ai.KnowledgeChunk
	if err := db.WithContext(ctx).
		Select("chunk_index", "content").
		Where("document_id = ?", docID).
		Order("chunk_index ASC").
		Find(&rows).Error; err != nil {
		t.Fatalf("读取文档 %d 的分块失败：%v", docID, err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, string(row.Content.Value()))
	}
	return out
}

// reloadKnowledgeDocument 重新读取文档行（拿到索引写回的 chunk_count 与 hash）。
func reloadKnowledgeDocument(t *testing.T, ctx context.Context, db *database.DB, docID uint) ai.KnowledgeDocument {
	t.Helper()
	var doc ai.KnowledgeDocument
	if err := db.WithContext(ctx).Where("id = ?", docID).First(&doc).Error; err != nil {
		t.Fatalf("重新读取文档 %d 失败：%v", docID, err)
	}
	return doc
}
