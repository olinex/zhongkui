import type { BackendDataType, SearchAction } from "@/types";
import type { NavPerm } from "@/perms";
import type { Option } from "./forms";

export type Align = "start" | "end" | "center" | undefined;
export type Fixed = boolean | "end" | "start" | undefined;
// 表格行值类型异构（字符串 / 数字 / 布尔 / 日期 等）。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type ItemAction = (item: Record<string, any>) => void;
export type ItemActions = Record<string, ItemAction>;
// 批量行值与 ItemAction 同理，类型异构。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type BatchAction = (items: Record<string, any>[]) => void;
export type BatchActions = Record<string, BatchAction>;

export interface TableHeader {
  key: string;
  title: string;
  // 列补充说明：在列设置菜单中以副标题展示（如链路槽位随链路类型变化的语义摘要）
  description?: string;
  type: BackendDataType;
  // 列展示语义类型（取自 OPTIONS 的 kind，如 json）；JSON 不是数据类型，
  // 展示方式经该字段下发，单元格据此选择渲染分支
  kind?: string;
  align?: Align;
  sortable?: boolean;
  fixed?: Fixed;
  // 默认可见性：无本地保存配置时新增列默认是否展示，缺省 true（展示）
  defaultVisible?: boolean;
  // 枚举类名引用：枚举列单元格经 enumLabelOf(enumType, value) 渲染 label
  enumType?: string;
}

export interface OrderByItem {
  name: string;
  order: number;
}

export interface FilterByItem {
  action: string;
  value?: string | boolean | number | null;
}

export interface SearchIn {
  page?: number | undefined;
  pageSize?: number | undefined;
  orderBy?: OrderByItem[] | undefined;
  filterBy?: Record<string, FilterByItem>;
  // 关键词检索：value 为关键字，fields 为意向列（空表示全部可检索列）；
  // 服务端按接口白名单取交集生成单个 OR 组，并与 filterBy、服务端固定条件保持 AND
  keyword?: KeywordQuery | undefined;
  // 字段投影：仅返回指定字段（后端按白名单过滤，未知字段忽略；缺省返回全量白名单字段）
  fields?: string[] | undefined;
}

// 关键词 OR 组中的单个条件：name 为白名单列，action 为该列允许的过滤动作
// （缺省由服务端取该列缺省动作；未在列声明动作内的取值会被忽略）
export interface KeywordFieldQuery {
  name: string;
  action?: string;
}

export interface KeywordQuery {
  value: string;
  // 为空表示全部可检索列
  fields: KeywordFieldQuery[];
}

export interface SearchOut<Item> {
  total: number;
  items: Array<Item>;
}

export interface FilterByOption {
  name: string;
  title: string;
  // 字段补充说明：在筛选字段下拉中以副标题展示（如链路槽位的多链路类型语义摘要）
  description?: string;
  type: BackendDataType;
  actions: SearchAction[];
  // 枚举字段的下拉可选项（title 为 i18n 键，渲染时经翻译展示）
  options?: Option[];
  // 枚举类名引用：供 SearchTable 经枚举 store 解析可选项；携带 options 时以 options 为准
  enumType?: string;
}

export interface HeaderOption {
  name: string;
  type: BackendDataType;
  // 默认可见性：无本地保存配置时新增列默认是否展示，缺省 true（展示）；
  // 长度不固定的长文本列（如通知模板标题/正文）可显式设 false 默认隐藏
  defaultVisible?: boolean;
  // 枚举类名引用：枚举列单元格经 enumLabelOf(enumType, value) 渲染 label
  enumType?: string;
}

export interface SearchOptionsOut {
  orderBy: string[];
  filterBy: FilterByOption[];
  headers: HeaderOption[];
}

// TablePerms 列表页写操作入口的权限点声明。
//
// - create：无权限时不渲染工具栏的新建按钮；
// - delete：无删除权限时从行操作中剔除 delete 项，并隐藏批量操作组（各列表页的批量组
//   当前都只承载删除；账号页的批量启用 / 停用改由 actions 声明，不受本项影响）；
// - actions：按动作键补充声明权限点，无权限时从行操作与批量操作中剔除同名项，
//   用于 delete 之外的写操作（如重置密码、启用 / 停用）。
// 「编辑 / 详情」入口不在此裁剪——它们通常同时承担只读查看，隐藏会连带剥夺查看能力，
// 写入权限由后端强制拒绝，前端保留入口不影响安全边界。
export interface TablePerms {
  create?: NavPerm;
  delete?: NavPerm;
  actions?: Record<string, NavPerm>;
}
