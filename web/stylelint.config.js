/**
 * stylelint.config.js
 *
 * Stylelint 配置：用于 CSS / SCSS / Vue SFC 样式。
 */

/**
 * HEX_COLOR_DISALLOWED 禁止的 hex 颜色（后须跟合法 hex 位数，避免误伤 SCSS 插值 `#{$var}`）。
 */
const HEX_COLOR_DISALLOWED = "/(^|[\\s(,])#([0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})\\b/";

/**
 * LITERAL_COLOR_DISALLOWED 禁止的 `rgb(` / `rgba(` / `hsl(` / `hsla(` 数字字面量颜色。
 *
 * 该分支不匹配 `rgb(var(...))` / `rgb(var(--zk-*), 0.12)` 这类带 CSS 变量的合法写法
 * （`(` 后是字母 v 而非数字）。
 */
const LITERAL_COLOR_DISALLOWED = "/(^|[\\s(,])(rgba?|hsla?)\\(\\s*-?[0-9]/";

/**
 * 组件层（src/components、src/pages 的 `.vue`）的就地样式禁令。
 *
 * 视觉一律走主题类（Vuetify 工具类 / `text-*`、`bg-*`）、`.zk-*` 外壳类（定义在
 * src/styles/main.scss）或令牌变量；组件的 `<style>` 只留布局与定位（display / flex /
 * grid / position / inset / 尺寸约束 / 光标等），这样才能保证同一类组件共享一套
 * 尺寸、圆角与间距，也才能让主题切换、明暗适配只有一处出口。
 *
 * 之所以在这一层禁掉尺寸与属性（而不只是颜色）：`border-radius`、`background-color`、
 * `box-shadow`、`transition: all` 是最常被就地书写的四类视觉声明，人工评审难以拦住；
 * 属性级禁用比逐一评审取值更可靠。
 *
 * `border` 只禁简写而不禁 `border-radius` 之外的具体属性，是为了让「重置第三方组件
 * 自带描边」这类刚需仍可表达；`border: 0` 单独豁免，因为重置 Vuetify / md-editor 等
 * 第三方组件默认描边时只能写简写零值，此时不存在任何视觉选择（无颜色、无宽度语义）。
 */
const COMPONENT_STYLE_RULES = {
  "declaration-property-value-disallowed-list": {
    // 键 `/.+/` 表示匹配所有属性：颜色出现在任何属性里（含简写值）都不允许。
    "/.+/": [HEX_COLOR_DISALLOWED, LITERAL_COLOR_DISALLOWED],
    // 描边简写一律禁止，仅放行零值重置 `border: 0`。
    border: ["/^(?!0\\s*$).+/"],
    // 圆角统一取 --zk-radius-* 令牌，由外壳类提供。
    "border-radius": ["/.+/"],
    // 底色统一取主题类 / 外壳类，便于主题切换。
    "background-color": ["/.+/"],
    // 阴影统一取 --zk-shadow-* 令牌，由外壳类提供。
    "box-shadow": ["/.+/"],
    // 过渡必须显式列出属性，禁止 all（会连带触发重排属性，拖慢长列表）。
    transition: ["/^all\\b/"],
  },
};

export default {
  extends: ["stylelint-config-standard", "stylelint-config-recommended-vue"],
  rules: {
    /**
     * 禁止硬编码颜色（兜底防回归）。
     *
     * 背景：组件层颜色必须来自 Vuetify 主题变量（rgb(var(--v-theme-*))）或
     * src/styles/tokens.scss 的 --zk-* 令牌；直接写死颜色会让主题切换失效。
     *
     * color-no-hex 在 stylelint 17 已标记 deprecated 且会产生告警，故由
     * declaration-property-value-disallowed-list 承担该约束，键 `/.+/` 表示匹配所有属性，
     * 值数组中的字符串以 / 包裹即按正则解释：
     *   1. hex 颜色（后须跟合法 hex 位数，避免误伤 SCSS 插值 `#{$var}`）
     *   2. `rgb(` / `rgba(` / `hsl(` / `hsla(` 紧跟数字的字面量颜色
     *      —— 该分支不匹配 `rgb(var(...))` / `rgb(var(--zk-*), 0.12)` 这类
     *      带 CSS 变量的合法写法（`(` 后是字母 v 而非数字）。
     * 两个分支都以「行首或空白/逗号/左括号」为起点，而非锚定 `^`：
     * 颜色常出现于简写值中，如 `border: 1px solid rgb(0 0 0 / 24%)`，锚定行首会漏检。
     */
    "declaration-property-value-disallowed-list": {
      "/.+/": [HEX_COLOR_DISALLOWED, LITERAL_COLOR_DISALLOWED],
    },
  },
  overrides: [
    {
      files: ["**/*.scss"],
      extends: ["stylelint-config-standard-scss"],
    },
    {
      // 令牌层与外壳层豁免「禁止硬编码颜色」：
      // - src/styles/tokens.scss 是 --zk-* 数值/颜色的唯一来源，字面量按设计定义在此，
      //   其中 $zk-shadow-* 的 `rgb(0 0 0 / …)` 是阴影常量（与 Vuetify 自身做法一致），
      //   并非调色板颜色；
      // - src/styles/settings.scss 以字面量覆写 Vuetify 的 SASS 变量（圆角、字体栈），
      //   这些取值本就必须是字面量；
      // - src/styles/main.scss 使用主题变量（html 的 background-color 为
      //   rgb(var(--v-theme-background))，:root 携带当前主题变量，html 层可用），
      //   故本层无需为其豁免。
      // 仅豁免样式层自身的 CSS/SCSS 文件（令牌层与外壳层），
      // 不豁免该目录下的 `.vue`（视图组件的 <style> 仍须遵守主题变量约定）。
      files: ["src/styles/**/*.{css,scss}"],
      rules: {
        "declaration-property-value-disallowed-list": null,
      },
    },
    {
      // 组件层：在颜色禁令之上叠加尺寸与属性禁令（见 COMPONENT_STYLE_RULES 注释）。
      // overrides 中同名规则整体替换，故此处必须把颜色正则一并写回。
      files: ["src/components/**/*.vue", "src/pages/**/*.vue"],
      rules: COMPONENT_STYLE_RULES,
    },
  ],
};
