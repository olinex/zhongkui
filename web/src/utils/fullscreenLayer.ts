// 全屏编辑器 / 全屏预览层的层级接入。
//
// 背景：RegoEditor、MarkdownEditor、AssistantMarkdown 的全屏态是 teleport 到 body 的
// position: fixed 浮层，不属于 Vuetify 的 overlay 体系。若改用固定 z-index 并把落在其上的
// 对话框手工抬到更高值，等于在 Vuetify 的「打开顺序即层级」之外又维护一套静态层级：
// 对话框里再开对话框时，后开的弹窗拿到的仍是 Vuetify 默认层级，反而落到前一个之下，
// 出现子弹窗被父弹窗遮挡。
//
// 这里直接复用 Vuetify 的全局 overlay 栈（与 v-dialog / v-overlay / v-menu 同一个栈）：
// 全屏层打开时取「当前栈顶 + 10」，之后打开的任意 overlay 再取 +10，层级始终按打开顺序递增，
// 无需任何手工 z-index。Vuetify 升级若调整该内部实现，只需改本文件。
import { useStack } from "vuetify/lib/composables/stack.js";
import type { Ref } from "vue";

// 栈为空时的基准层级：沿用原对话框基准，保证全屏层不会落到应用内容之下。
const BASE_Z_INDEX = 2400;

// useFullscreenLayer 把非 overlay 的全屏浮层注册进 Vuetify 的全局层级栈。
// 传入全屏开关的 ref，返回随开关变化的行内样式（仅含 zIndex），绑定到浮层根元素即可。
export const useFullscreenLayer = (active: Readonly<Ref<boolean>>) => {
  const { stackStyles } = useStack(active, BASE_Z_INDEX, false);
  return stackStyles;
};
