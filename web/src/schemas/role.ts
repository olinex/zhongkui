import * as yup from "yup";

const name = yup
  .string()
  .trim()
  .nonNullable()
  .required()
  .min(3)
  .max(32)
  .label("model.role.field.name");
const description = yup
  .string()
  .nonNullable()
  .required()
  .min(6)
  .max(256)
  .label("model.role.field.description");

export const createRoleSchema = yup.object({
  name,
  description,
});

export const updateRoleSchema = yup.object({
  description,
});
