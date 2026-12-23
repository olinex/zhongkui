package models_test

import (
	// 标准库
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

const (
	// modelsModulePath 仓库模块路径：模型类型键 = 模块路径 + /internal/models/<子包>.<类型名>。
	modelsModulePath = "zhongkuisec.com/zhongkui"
	// modelKeyConstPrefix 全局模型键常量的名称前缀（常量名 = 前缀 + 结构体类型名）。
	modelKeyConstPrefix = "ModelKey"
)

// modelSubPackages 模型层子包目录：模型键常量的分组顺序即该清单顺序。
var modelSubPackages = []string{"core", "api", "tag", "network", "metrics", "ai"}

// TestModelKeyConstantsMatchDatabaseModels 守卫全局模型键与数据库结构体的一致性：
// 子包内每个声明 TableName() 的结构体都必须有且仅有一个对应的 ModelKey 常量
// （名称 = ModelKey + 类型名，值 = 完整类型键），反之常量必须指向真实存在的数据库结构体。
// 新增 / 删除 / 改名数据库结构体而不同步模型键常量时，本测试失败。
func TestModelKeyConstantsMatchDatabaseModels(t *testing.T) {
	consts := parseModelKeyConsts(t, "enum.go")

	expected := make(map[string]string)
	for _, pkg := range modelSubPackages {
		for _, typeName := range tableNameReceivers(t, pkg) {
			typeKey := modelsModulePath + "/internal/models/" + pkg + "." + typeName
			expected[modelKeyConstPrefix+typeName] = typeKey
		}
	}

	if len(consts) != len(expected) {
		t.Fatalf("ModelKey 常量数 %d 与数据库结构体数 %d 不一致", len(consts), len(expected))
	}
	for name, typeKey := range expected {
		got, ok := consts[name]
		if !ok {
			t.Errorf("数据库结构体缺少模型键常量 %s（期望值 %q）", name, typeKey)
			continue
		}
		if got != typeKey {
			t.Errorf("模型键常量 %s 的值 %q 与类型键 %q 不一致", name, got, typeKey)
		}
	}
	for name, value := range consts {
		if _, ok := expected[name]; !ok {
			t.Errorf("模型键常量 %s（值 %q）没有对应的数据库结构体", name, value)
		}
	}
}

// TestModelKeyValuesMatchConstants 守卫枚举类 modelKey 的取值空间与常量声明一致：
// 全量访问器返回的每个模型键都必须是模型键常量，且都有对应的枚举条目（Key 取短展示键）。
func TestModelKeyValuesMatchConstants(t *testing.T) {
	consts := parseModelKeyConsts(t, "enum.go")
	byValue := make(map[string]string, len(consts))
	for name, value := range consts {
		byValue[value] = name
	}

	keys := models.AllModelKeys()
	if len(keys) != len(consts) {
		t.Fatalf("AllModelKeys 返回 %d 个取值，模型键常量有 %d 个", len(keys), len(consts))
	}
	seen := make(map[models.ModelKey]struct{}, len(keys))
	for _, key := range keys {
		if _, ok := byValue[string(key)]; !ok {
			t.Errorf("AllModelKeys 返回的 %q 不是已声明的模型键常量", key)
		}
		if _, ok := seen[key]; ok {
			t.Errorf("AllModelKeys 返回重复取值 %q", key)
		}
		seen[key] = struct{}{}
	}

	class, ok := enum.Get("modelKey")
	if !ok {
		t.Fatal("枚举类 modelKey 未注册")
	}
	if len(class.Entries) != len(keys) {
		t.Fatalf("modelKey 枚举类条目数 %d 与取值数 %d 不一致", len(class.Entries), len(keys))
	}
	for _, key := range keys {
		entry, ok := class.EntryByValue(string(key))
		if !ok {
			t.Errorf("modelKey 枚举类缺少取值 %q 的条目", key)
			continue
		}
		if want := models.DisplayKey(key); entry.Key != want {
			t.Errorf("modelKey 条目 %q 的 Key 为 %q，期望短展示键 %q", key, entry.Key, want)
		}
	}
}

// TestDisplayKey 校验短展示键推导：完整类型键取末段转小驼峰、短键幂等、空串与空末段返回空串。
func TestDisplayKey(t *testing.T) {
	cases := map[models.ModelKey]string{
		"zhongkuisec.com/zhongkui/internal/models/network.HttpTransport": "httpTransport",
		"httpTransport":        "httpTransport",
		"HttpTransport":        "httpTransport",
		"m1":                   "m1",
		"":                     "",
		"abc.":                 "",
		"…/network.PacketIPv4": "packetIPv4",
	}
	for key, want := range cases {
		if got := models.DisplayKey(key); got != want {
			t.Errorf("DisplayKey(%q) = %q，期望 %q", key, got, want)
		}
	}
}

// TestTaggableModelKeysMatchRegistry 守卫可打标模型子集与 tagengine 目标模型注册表双向一致：
// 注册表新增目标模型而漏补子集常量（或反之）时失败。
// 本测试位于 models 包，tagengine 仅执行静态注册；tagengine 包内测试注册的自定义目标模型不在此二进制。
func TestTaggableModelKeysMatchRegistry(t *testing.T) {
	subset := make(map[models.TaggableModelKey]struct{})
	for _, key := range models.AllTaggableModelKeys() {
		subset[key] = struct{}{}
	}
	registered := tagengine.TypeKeys()
	if len(subset) != len(registered) {
		t.Fatalf("可打标模型子集有 %d 个取值，tagengine 注册表有 %d 个", len(subset), len(registered))
	}
	for _, typeKey := range registered {
		if _, ok := subset[typeKey]; !ok {
			t.Errorf("tagengine 已注册目标模型 %q 缺少 TaggableModelKey 子集常量", typeKey)
		}
	}
}

// TestIdentificationRelatedModelKeys 守卫识别反馈相关主体记录模型子集：必须是全局模型键的子集，
// 且覆盖标签域传输记录与风险域标签事件记录两类相关主体。
func TestIdentificationRelatedModelKeys(t *testing.T) {
	all := make(map[models.ModelKey]struct{})
	for _, key := range models.AllModelKeys() {
		all[key] = struct{}{}
	}
	related := models.AllIdentificationRelatedModelKeys()
	for _, key := range related {
		// none 是「不按模型区分」的显式成员，不是模型键，单独豁免。
		if key == models.IdentificationRelatedModelKeyNone {
			continue
		}
		if _, ok := all[models.ModelKey(key)]; !ok {
			t.Errorf("相关主体记录模型键 %q 不是全局模型键", key)
		}
	}
	for _, want := range []models.IdentificationRelatedModelKey{
		models.IdentificationRelatedModelKeyHttpTransport,
		models.IdentificationRelatedModelKeyHttp2Transport,
		models.IdentificationRelatedModelKeyTagEventRecord,
	} {
		found := false
		for _, key := range related {
			if key == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("相关主体记录模型子集缺少 %q", want)
		}
	}
	if class, ok := enum.Get("identificationRelatedModel"); !ok {
		t.Error("枚举类 identificationRelatedModel 未注册")
	} else if len(class.Entries) != len(related) {
		t.Errorf("identificationRelatedModel 条目数 %d 与取值数 %d 不一致", len(class.Entries), len(related))
	}
}

// TestIdentificationTargetModelKeys 守卫识别反馈目标主体模型子集：必须是全局模型键的子集，
// 且覆盖标签规则 / 标签事件规则 / API 元信息三类目标主体；不得混入可打标模型。
func TestIdentificationTargetModelKeys(t *testing.T) {
	all := make(map[models.ModelKey]struct{})
	for _, key := range models.AllModelKeys() {
		all[key] = struct{}{}
	}
	target := models.AllIdentificationTargetModelKeys()
	for _, key := range target {
		// none 是「不按模型区分」的显式成员，不是模型键，单独豁免。
		if key == models.IdentificationTargetModelKeyNone {
			continue
		}
		if _, ok := all[models.ModelKey(key)]; !ok {
			t.Errorf("目标主体模型键 %q 不是全局模型键", key)
		}
		for _, taggable := range models.AllTaggableModelKeys() {
			if models.ModelKey(key) == models.ModelKey(taggable) {
				t.Errorf("目标主体模型键 %q 不应属于可打标模型子集", key)
			}
		}
	}
	for _, want := range []models.IdentificationTargetModelKey{
		models.IdentificationTargetModelKeyTagRule,
		models.IdentificationTargetModelKeyTagEventRule,
		models.IdentificationTargetModelKeyHttpApiMeta,
	} {
		found := false
		for _, key := range target {
			if key == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("目标主体模型子集缺少 %q", want)
		}
	}
	if class, ok := enum.Get("identificationTargetModel"); !ok {
		t.Error("枚举类 identificationTargetModel 未注册")
	} else if len(class.Entries) != len(target) {
		t.Errorf("identificationTargetModel 条目数 %d 与取值数 %d 不一致", len(class.Entries), len(target))
	}
}

// parseModelKeyConsts 解析模型键声明文件，返回「常量名 → 完整类型键」。
func parseModelKeyConsts(t *testing.T, path string) map[string]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", path, err)
	}
	consts := make(map[string]string)
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok || valueSpec.Type == nil {
				continue
			}
			typeIdent, ok := valueSpec.Type.(*ast.Ident)
			if !ok || typeIdent.Name != "ModelKey" {
				continue
			}
			for i, name := range valueSpec.Names {
				if i >= len(valueSpec.Values) {
					t.Fatalf("模型键常量 %s 缺少字面量取值", name.Name)
				}
				lit, ok := valueSpec.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("模型键常量 %s 的取值不是字符串字面量", name.Name)
				}
				consts[name.Name] = strings.Trim(lit.Value, "\"`")
			}
		}
	}
	if len(consts) == 0 {
		t.Fatal("未解析到任何 ModelKey 常量")
	}
	return consts
}

// tableNameReceivers 扫描子包内非测试 .go 文件，返回声明 TableName() string 方法的接收者类型名。
func tableNameReceivers(t *testing.T, pkg string) []string {
	t.Helper()
	dir := filepath.Join(pkg)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取子包目录 %s 失败：%v", dir, err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", path, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "TableName" || fn.Recv == nil || len(fn.Recv.List) == 0 {
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			if ident, ok := recv.(*ast.Ident); ok {
				names = append(names, ident.Name)
			}
		}
	}
	if len(names) == 0 {
		t.Fatalf("子包 %s 未找到任何 TableName 接收者类型", pkg)
	}
	return names
}
