package core

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/pkg/s3"
)

// sampleInputPattern 匹配 002_fixtures.sql 中 tag_rule_samples.input 的 SQL 字符串字面量。
// 种子样例的输入文档一律以 {"tenant": 开头，且内容不含单引号（SQL 无需转义）。
var sampleInputPattern = regexp.MustCompile(`'(\{"tenant":.*?\})'`)

// sampleBodyObjectFields 是标签规则样例中可能引用 S3 正文对象的字段（json 名）。
var sampleBodyObjectFields = []string{"reqBody", "rspBody"}

// TestFixtureSampleBodyObjectKeysBelongToTenant 守卫种子样例的 body 对象键与
// 「{tenant}.{内容标识}.{ext}」约定（见 internal/pkg/s3/key.go）保持一致。
//
// 运行期样例校验在读取对象前会解析键内租户并与样例所属租户比对
// （tagengine.TenantObjectAuthorizer），旧格式键（缺 {tenant}. 前缀）会被判为越权，
// 使含 crypto.reveal 的规则无法创建。该测试直接解析内嵌迁移脚本，属纯静态守卫。
func TestFixtureSampleBodyObjectKeysBelongToTenant(t *testing.T) {
	script, err := Migrations.ReadFile("002_fixtures.sql")
	if err != nil {
		t.Fatalf("读取 002_fixtures.sql 失败: %v", err)
	}

	checked := 0
	for _, match := range sampleInputPattern.FindAllStringSubmatch(string(script), -1) {
		var input map[string]any
		if err := json.Unmarshal([]byte(match[1]), &input); err != nil {
			t.Fatalf("种子样例输入不是合法 JSON: %v", err)
		}
		tenant, _ := input["tenant"].(string)
		if tenant == "" {
			t.Fatalf("种子样例输入缺少 tenant: %s", match[1])
		}
		for _, field := range sampleBodyObjectFields {
			key, ok := input[field].(string)
			if !ok || key == "" {
				continue
			}
			if !strings.HasPrefix(key, s3.BodyRequestPrefix) &&
				!strings.HasPrefix(key, s3.BodyResponsePrefix) &&
				!strings.HasPrefix(key, s3.SamplePrefix) {
				continue
			}
			checked++
			keyTenant, ok := s3.ObjectKeyTenant(key)
			if !ok {
				t.Fatalf("样例字段 %s 的对象键 %q 不符合「{tenant}.{内容标识}.{ext}」约定", field, key)
			}
			if keyTenant != tenant {
				t.Fatalf("样例字段 %s 的对象键 %q 解析出的租户为 %q，与样例租户 %q 不一致",
					field, key, keyTenant, tenant)
			}
		}
	}
	if checked == 0 {
		t.Fatal("未在 002_fixtures.sql 中检查到任何 body 对象键，样例解析规则可能已失效")
	}
}
