import i18n from "@/utils/i18n";

// knowledgeDocumentHref 构造知识文档详情页链接（新标签页打开）：携带来源租户，供详情页选择读取接口。
export function knowledgeDocumentHref(documentID: string, tenantName: string): string {
  return `/${i18n.global.locale.value}/ai/document/${documentID}?tenant=${encodeURIComponent(tenantName)}`;
}

// isSystemKnowledgeSource 判定来源是否系统租户：文档租户非空且不等于当前活动租户即为系统共享来源。
// 系统租户由后端常量定义，前端以租户比较判定来源，禁止硬编码 "system"。
export function isSystemKnowledgeSource(tenantName: string, activeTenant: string): boolean {
  return tenantName !== "" && tenantName !== activeTenant;
}
