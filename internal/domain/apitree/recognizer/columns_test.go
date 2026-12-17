package recognizer

import (
	"reflect"
	"testing"

	"zhongkuisec.com/zhongkui/internal/models/network"
)

// TestLearnerQueryColumnsCoverHeaderFields 守卫学习窗口查询的列与头名派生同源。
// ToTransport 会读取头宽表的全部字符串字段生成头名集合，若学习侧 SELECT 漏列，
// 读库得到的头名集合就会少于实时匹配侧的内存全量头，同一 API 的相似度被结构性压低。
func TestLearnerQueryColumnsCoverHeaderFields(t *testing.T) {
	covered := make(map[string]struct{}, len(learnerQueryColumns))
	for _, column := range learnerQueryColumns {
		covered[column] = struct{}{}
	}
	for _, column := range []string{
		"tenant", "method", "scheme", "host", "path", "queries",
		"rsp_status_code", "timestamp", "created_at",
	} {
		if _, ok := covered[column]; !ok {
			t.Fatalf("learner query columns missing base column %q", column)
		}
	}
	// 回归守卫：这些头列曾被漏选，导致学习侧头名集合远少于匹配侧
	for _, column := range []string{"req_hdr_connection", "req_hdr_sec_fetch_site", "rsp_hdr_server"} {
		if _, ok := covered[column]; !ok {
			t.Fatalf("learner query columns missing header column %q", column)
		}
	}

	for prefix, typ := range map[string]reflect.Type{
		"ReqHdr": reflect.TypeOf(network.HttpRequestHeaders{}),
		"RspHdr": reflect.TypeOf(network.HttpResponseHeaders{}),
	} {
		checked := 0
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			if field.Type.Kind() != reflect.String {
				continue
			}
			column := gormColumnOf(field)
			if column == "" {
				t.Fatalf("%s.%s has no gorm column tag", typ.Name(), field.Name)
			}
			if _, ok := covered[column]; !ok {
				t.Fatalf("learner query columns missing header column %q (%s.%s)", column, typ.Name(), field.Name)
			}
			checked++
		}
		if checked == 0 {
			t.Fatalf("no string header fields found for prefix %q", prefix)
		}
	}
}
