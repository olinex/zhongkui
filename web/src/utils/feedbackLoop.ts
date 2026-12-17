import { EnumClass, enumEntriesOf } from "@/utils/enums";

// IdentificationFeedbackTargetOption 可切换的目标主体候选：同一相关主体对应多个可反馈对象时，
// 由弹窗供用户选择（如同一传输上有多个标签，每个标签各自由不同标签规则产生）。
export interface IdentificationFeedbackTargetOption {
  targetID: string;
  targetRef: string;
  context?: Record<string, unknown>;
}

// 识别反馈锚点：一次复核由「相关主体 + 目标主体 + 域内上下文」定位。
// related* 是识别结果所在的数据记录（标签域为传输记录、风险域为标签事件记录、API 域为元信息），
// target* 是被评估的规则或元信息（标签域为标签规则、风险域为标签事件规则、API 域为元信息），
// 目标主体模型由后端按识别域推导，前端不提交；relatedModel 仅在按模型区分的识别域填写，
// context 承载该识别域特有的补充字段；targetOptions 为可切换的目标主体候选，
// 缺省或只有一个候选时按 target* 直接提交。
export interface IdentificationFeedbackAnchor {
  domain: string;
  relatedModel?: string;
  relatedID: string;
  relatedRef: string;
  targetID: string;
  targetRef: string;
  context?: Record<string, unknown>;
  targetOptions?: IdentificationFeedbackTargetOption[];
}

// SUBJECT_REF_MAX_LENGTH 主体描述长度上限，与后端 FeedbackCreateIn 的 binding max=256
// 及 identification_feedbacks 的 related_ref / target_ref 列（VARCHAR(256)）一致。
const SUBJECT_REF_MAX_LENGTH = 256;

// enumValueByKey 按符号名取枚举的存储取值；取值由后端枚举注册表下发，前端不维护副本。
// 枚举缓存尚未到达或符号名未命中时返回空串，调用方据此判断是否可提交。
const enumValueByKey = (type: string, key: string): string =>
  enumEntriesOf(type)?.find((e) => e.key === key)?.value ?? "";

// identificationDomainValue 识别域符号名（tag / risk / api）对应的存储取值
export const identificationDomainValue = (key: string): string =>
  enumValueByKey(EnumClass.identificationDomain, key);

// identificationVerdictValue 反馈判定符号名（correct / wrong）对应的存储取值
export const identificationVerdictValue = (key: string): string =>
  enumValueByKey(EnumClass.identificationVerdict, key);

// feedbackSubjectRef 归一化主体描述：截断到后端允许的最大长度，避免超长请求被拒。
export const feedbackSubjectRef = (text: string): string => text.slice(0, SUBJECT_REF_MAX_LENGTH);
