// 本文件是协议生成物的快照测试：以注册表重新渲染生成物，与仓库中已提交的
// web/src/apis/@types/ai-protocol.gen.ts 逐字节比对。生成物被手改或忘记重新生成时，测试与
// scripts/check.sh tsgen 都会失败。

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// 测试工作目录是 cmd/tsgen，故仓库根目录以 ../../ 前缀定位。
const (
	testSource    = "../../internal/domain/ai/contract/protocol.go"
	testGenerated = "../../web/src/apis/@types/ai-protocol.gen.ts"
	testEnumsPath = "../../web/src/apis/@types/ai-enums.gen.ts"
)

// TestGeneratedProtocolMatchesCommitted 校验协议类型生成物与注册表一致。
func TestGeneratedProtocolMatchesCommitted(t *testing.T) {
	content, err := generate(testSource)
	if err != nil {
		t.Fatalf("generate error = %v", err)
	}
	committed, err := os.ReadFile(testGenerated)
	if err != nil {
		t.Fatalf("read committed generated file error = %v", err)
	}
	if !bytes.Equal(content, committed) {
		t.Fatalf("%s 与契约注册表不一致，请运行 go run cmd/tsgen/main.go 重新生成", testGenerated)
	}
}

// TestGeneratedEnumsMatchCommitted 校验动作与错误码常量生成物与枚举注册表一致。
func TestGeneratedEnumsMatchCommitted(t *testing.T) {
	content, err := generateEnums()
	if err != nil {
		t.Fatalf("generateEnums error = %v", err)
	}
	committed, err := os.ReadFile(testEnumsPath)
	if err != nil {
		t.Fatalf("read committed enums file error = %v", err)
	}
	if !bytes.Equal(content, committed) {
		t.Fatalf("%s 与枚举注册表不一致，请运行 go run cmd/tsgen/main.go 重新生成", testEnumsPath)
	}
	for _, fragment := range []string{
		"export const AGENT_ACTION = {",
		"approvalDecide: \"approval.decide\"",
		"export const AGENT_TURN_ERROR_CODE = {",
		"contextOverflow: \"context_overflow\"",
	} {
		if !strings.Contains(string(content), fragment) {
			t.Fatalf("枚举生成物缺少 %q", fragment)
		}
	}
}

// TestGeneratedProtocolContainsRegistryEntries 校验生成物包含全部注册项与降级提示键：这条断言
// 让「新增块类型但前端无降级分支」在生成物层面可见。
func TestGeneratedProtocolContainsRegistryEntries(t *testing.T) {
	content, err := generate(testSource)
	if err != nil {
		t.Fatalf("generate error = %v", err)
	}
	text := string(content)
	for _, fragment := range []string{
		"export type AssistantBlockKind =",
		"export type AssistantEventType =",
		"export type AssistantBlock =",
		"export interface AssistantEventPayloadMap {",
		"export const ASSISTANT_UNSUPPORTED_BLOCK_LABEL_KEY =",
		`"next_steps"`,
		`"turn.error"`,
	} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("生成物缺少 %q", fragment)
		}
	}
}
