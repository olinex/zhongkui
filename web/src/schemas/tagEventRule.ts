import * as yup from "yup";

// 与后端 TagEventRuleConditionIn 约束一致（window 在前端以分钟数输入）：
// window 上限 7 天（10080 分钟），threshold 上限 1000000。
// 条件只描述在规则主体上的判定口径，主体字段由规则主体 schema 承担。
export const tagEventConditionSchema = () =>
  yup.object({
    name: yup
      .string()
      .trim()
      .nonNullable()
      .required()
      .min(1)
      .max(255)
      .label("model.tagEventCondition.field.name"),
    window: yup
      .number()
      .nonNullable()
      .positive()
      .max(7 * 24 * 60)
      .label("model.tagEventCondition.field.window"),
    threshold: yup
      .number()
      .nonNullable()
      .positive()
      .max(1000000)
      .label("model.tagEventCondition.field.threshold"),
    expression: yup
      .string()
      .nonNullable()
      .required()
      .max(1024)
      .label("model.tagEventCondition.field.expression"),
    enabled: yup.bool().nonNullable().required().label("model.tagEventCondition.field.enabled"),
    description: yup
      .string()
      .nonNullable()
      .max(256)
      .label("model.tagEventCondition.field.description"),
  });

// 规则主体：模型与维度必填（tag_summings 按维度展开同一流量，缺维度过滤会把同一条请求
// 重复计入），维度值可空表示该维度值不限，两个细分开关相互独立。
export const tagEventRuleSubjectSchema = {
  model: yup
    .string()
    .trim()
    .nonNullable()
    .required()
    .min(1)
    .max(255)
    .label("model.tagEventRule.field.model"),
  dimension: yup
    .string()
    .trim()
    .nonNullable()
    .required()
    .min(1)
    .max(128)
    .label("model.tagEventRule.field.dimension"),
  item: yup.string().trim().nonNullable().max(255).default("").label("model.tagEventRule.field.item"),
  subdivideClientID: yup
    .bool()
    .nonNullable()
    .default(false)
    .label("model.tagEventRule.field.subdivideClientID"),
  subdivideUserID: yup
    .bool()
    .nonNullable()
    .default(false)
    .label("model.tagEventRule.field.subdivideUserID"),
};

const name = yup
  .string()
  .trim()
  .nonNullable()
  .required()
  .min(1)
  .max(255)
  .label("model.tagEventRule.field.name");
const description = yup
  .string()
  .nonNullable()
  .max(256)
  .label("model.tagEventRule.field.description");
const matchAll = yup.bool().nonNullable().required().label("model.tagEventRule.field.matchAll");
const suppressWindow = yup
  .number()
  .nonNullable()
  .min(0)
  .max(7 * 24 * 60)
  .default(60)
  .label("model.tagEventRule.field.suppressWindow");
const enabled = yup.bool().nonNullable().required().label("model.tagEventRule.field.enabled");

// 条件集合至少一条，后端 conditions 亦要求至少一条
export const createTagEventRuleSchema = yup.object({
  name,
  description,
  matchAll,
  suppressWindow,
  enabled,
  ...tagEventRuleSubjectSchema,
  conditions: yup
    .array()
    .of(tagEventConditionSchema())
    .min(1)
    .label("model.tagEventRule.field.conditions"),
});

// 更新入参不含主体字段：主体创建后不可变，需要更换主体只能新建规则
export const updateTagEventRuleSchema = yup.object({
  description,
  matchAll,
  suppressWindow,
  enabled,
  conditions: yup
    .array()
    .of(tagEventConditionSchema())
    .min(1)
    .label("model.tagEventRule.field.conditions"),
});
