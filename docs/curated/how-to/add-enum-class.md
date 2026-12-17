# 如何新增枚举类并生成绑定

> 状态：已校对
> 责任人：@olinex
> 依据：`internal/pkg/enum/enum.go`

在枚举注册表中新增枚举类并生成前后端绑定。

**适用角色**：研发、开源贡献者。普通使用者无需阅读；枚举扩展属于代码级定制开发。

所有枚举值集合在此唯一登记：每个枚举类（Type）有且仅有一个注册点，且该注册点一律落在取值空间的 归属包（即取值空间的定义处）。

统一契约：

- 类名（Type.Name）全局唯一；
- 类内 key 互相唯一、value 互相唯一；
- 数据库字段归属某枚举类时，存储 value（不可存 key）；
- i18n 可读 label 按 key 翻译，键统一为 `enum.{类名}.{key}`（共享 enum. 前缀）。

注册冲突直接 panic（启动期快速失败），避免运行期出现未知值。

## 一、三类枚举与注册形态

按取值空间的归属，枚举分三类：

1. 取值空间固定的纯声明类：取值空间声明在归属包内（类型化取值常量或包内既有清单），在包内 init() 经 enum.EntriesOf + enum.Register 在注册时快照条目。若包内已有取值序列（如 base.SupportLanguages、base.ScopeSystem），直接复用为条目来源，不重复声明常量。示例见 internal/pkg/base/enum.go（language / templateScope）。注意 internal/models 的各个模型子包（core / api / tag / network / ai）是特例：枚举类型、取值常量、取值序列与 enum.Register 调用全部集中在 internal/models/enum.go，模型子包内不再保留任何枚举声明或注册。
2. 取值空间取自业务注册表的类：值空间随业务注册表在代码内固定，由所属业务包经 enum.RegisterSource(类名, func() []Entry) 声明条目来源；条目不在注册时快照，而在每次读取 （Get / List）时从业务注册表实时派生，避免包内多 init() 的文件顺序影响条目完整性。示例见 internal/pkg/message/enum.go（channelType 取自渠道工厂 Types()）、internal/pkg/sqlitevtab/vtab/ enum.go（datasourceType 取自插件注册表 DatasourceTypeKeys()）、internal/domain/notify/enum.go （notificationEvent 取自事件模板注册表 TemplateSpecs()）。
3. 跨层共用枚举：不写进 search.toml 的 [[enums]]，也不写进业务包或 pkg 域包，由消费方 import 归属包引用其常量（如 tagengine 的模型键）。

归属判据是「取值空间的拥有者」而非存储位置：取值空间仅作为某模型列的值域存在时归该模型包， 由某个非 model 子系统定义/使用的词汇归该子系统包，禁止因「存在同名模型列」而迁入 model。internal/models 内的模型子包枚举不按子包分散声明，而是统一在 internal/models/enum.go 声明类型与取值，注册点仍留在归属子包的 init()。

## 二、分步清单：新增一个枚举类

1. 确定归属包（取值空间的定义处），在该包内声明取值常量/清单，或复用包内既有清单；internal/models 的模型子包改为在 internal/models/enum.go 声明类型、取值常量、取值序列并完成注册。

2. 在包内 init() 注册，两种形态二选一：

  // 取值空间固定：注册时快照条目 enum.Register(enum.Type{Name: "templateScope", Entries: enum.EntriesOf(templateScopeValues)}) // 业务注册表来源：每次读取时从业务注册表实时派生 enum.RegisterSource("channelType", func() []enum.Entry { return enum.EntriesOf(Types()) })

  类名须全局唯一；类内 key/value 各自非空且唯一，违规 panic。

3. 补双语 label：在 internal/pkg/translate/locales/zh-Hans.toml 与 en.toml 补 `[enum.{类名}.{key}]`，中英结构一一对应；只允许经 key 翻译，禁止经 value 翻译。

4. 若字段需要下发 enumType 供前端定位枚举类，按下节把「结构体字段 → 枚举类名」写入 search.toml。

5. 用 go test ./internal/adapter/http/views/ -run TestEnumClassesHaveBilingualLabels 验证。

## 三、视图层「字段 → 枚举类名」绑定（生成器）

枚举取值空间不在视图层声明：search.toml 的 [[enums]] 只声明「视图结构体类型 + 字段 JSON 名 → 枚举类名」，经 search-generate 生成 `internal/adapter/http/views/enum_bindings.go` 的 enumBindings 表； meta.go 反射 In/Out 字段时输出 FieldMeta.EnumType，前端据此定位枚举类并渲染 `enum.{类名}.{key}` 文案。该生成由 make build 自动触发（见 Makefile 中 search.go / enum_bindings.go 的生成规则）， 等价命令为：

```
go run cmd/template/main.go search-generate \
    --packageName="views" \
    --templatePath="cmd/template/base.tmpl" \
    --configPath="internal/adapter/http/views/search.toml" \
    --outputPath="internal/adapter/http/views/search.go" \
    --enumBindingsTemplatePath="cmd/template/enum_bindings.tmpl" \
    --enumBindingsOutputPath="internal/adapter/http/views/enum_bindings.go"
```

[[enums]] 的 set 仅为类名引用，不携带可选项——可选项唯一来源是本注册表。无法写进 toml 的运行时 字段（如 NotificationTemplateCreateIn.event）经 views.AddEnumBinding(typeName, field, className) 在对应模块 init() 补充（见 internal/adapter/http/views/enum_registry.go）。

## 四、读取接口与一致性守卫

读取接口：enum.Get(name) 取单类（条目已就绪）、enum.List() 取全部（按类名排序，输出稳定）、 enum.Exists(name) 判存在；Type 上提供 LabelKey / EntryByKey / EntryByValue / Resolve（优先按 value、再按 key 双解析）。统一枚举接口 POST /admin/enum/get|list 出参条目为 {key, value, label}， label 跟随请求语言。

一致性由 `internal/adapter/http/views/enum_i18n_test.go` 的 TestEnumClassesHaveBilingualLabels 兜底： 遍历 enum.List() 断言每个类每个条目的 `enum.{类名}.{key}` 在每种支持语言下均可解析（不等于 key）， 并断言注册表非空、每类至少一条目。该测试经 blank import 归属包触发其 init() 注册，新增归属包 必须同步加入该测试的 import 清单，否则其枚举类会静默缺失。
