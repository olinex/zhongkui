// 本文件是参数产物的快照测试：出厂 fixture 与两份语言文件必须与注册表同步结果逐字节一致，
// 手改其中任一处却忘记同步注册表时，测试与 scripts/check.sh paramsgen 同时失败。

package main

import (
	"bytes"
	"os"
	"testing"
)

// 测试工作目录是 cmd/paramsgen，故仓库根目录以 ../../ 前缀定位。
const (
	testFixture = "../../internal/migrations/core/002_fixtures.sql"
	testZh      = "../../internal/pkg/translate/locales/zh-Hans.toml"
	testEn      = "../../internal/pkg/translate/locales/en.toml"
	testSource  = "../../internal/domain/ai/config/settings.go"
)

// TestFixtureMatchesRegistry 校验 agent_params 出厂行与注册表顺序、键集合一致。
func TestFixtureMatchesRegistry(t *testing.T) {
	content := readFile(t, testFixture)
	synced, err := syncFixture(content)
	if err != nil {
		t.Fatalf("syncFixture error = %v", err)
	}
	if !bytes.Equal(content, synced) {
		t.Fatalf("%s 与参数注册表不一致，请运行 go run cmd/paramsgen/main.go", testFixture)
	}
}

// TestLocalesMatchRegistry 校验两份语言文件已覆盖注册表的全部 label / comment 文案键。
func TestLocalesMatchRegistry(t *testing.T) {
	docs, err := loadDocs(testSource)
	if err != nil {
		t.Fatalf("loadDocs error = %v", err)
	}
	for _, target := range []struct {
		path string
		zh   bool
	}{
		{path: testZh, zh: true},
		{path: testEn, zh: false},
	} {
		content := readFile(t, target.path)
		synced, err := syncLocale(content, docs, target.zh)
		if err != nil {
			t.Fatalf("syncLocale(%s) error = %v", target.path, err)
		}
		if !bytes.Equal(content, synced) {
			t.Fatalf("%s 缺少注册表声明的参数文案键，请运行 go run cmd/paramsgen/main.go", target.path)
		}
	}
}

// readFile 读取产物文件。
func readFile(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s error = %v", path, err)
	}
	return content
}
