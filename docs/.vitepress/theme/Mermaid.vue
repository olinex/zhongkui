<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useData } from "vitepress";

const props = defineProps<{ code: string }>();
const { isDark } = useData();
const host = ref<HTMLElement | null>(null);
const rendered = ref(false);

// Mermaid 的 render 需要一个页面内唯一的临时元素 ID；SSR 不执行渲染，因此这里用随机后缀即可，
// 不参与服务端与客户端的 DOM 对比。
const diagramID = `zk-mermaid-${Math.random().toString(36).slice(2)}`;

function decodeSource(value: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

const source = decodeSource(props.code);
let renderToken = 0;

async function renderDiagram(): Promise<void> {
  const element = host.value;
  if (!element) {
    return;
  }
  const token = ++renderToken;
  const renderID = `${diagramID}-${token}`;
  try {
    // 动态导入把 Mermaid 拆成独立 chunk，只在真正出现图表的页面加载。
    const { default: mermaid } = await import("mermaid");
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: "strict",
      theme: isDark.value ? "dark" : "default",
      fontFamily: "inherit",
    });
    const { svg, bindFunctions } = await mermaid.render(renderID, source);
    if (token !== renderToken || !host.value) {
      return;
    }
    host.value.innerHTML = svg;
    // Mermaid 根节点常带 width="100%" 与 max-width:<viewBox 宽>px。容器变窄时浏览器会把
    // SVG 压到容器宽度，长标签会被 viewBox 裁掉。这里显式按 viewBox 宽度还原自然尺寸，
    // 由外层 .zk-mermaid 的 overflow-x 提供横向滚动；小图仍由 margin:auto 居中。
    const svgElement = host.value.querySelector<SVGSVGElement>("svg");
    const viewBox = svgElement?.viewBox.baseVal;
    if (svgElement && viewBox && viewBox.width > 0) {
      svgElement.style.width = `${viewBox.width}px`;
      svgElement.style.maxWidth = "none";
      svgElement.style.height = "auto";
    }
    bindFunctions?.(host.value);
    rendered.value = true;
  } catch (error) {
    // 语法错误或渲染失败时保留原始代码块，避免读者面对一片空白。
    if (token !== renderToken) {
      return;
    }
    if (host.value) {
      host.value.innerHTML = "";
    }
    rendered.value = false;
    // eslint-disable-next-line no-console
    console.error("Mermaid render failed", error);
  }
}

onMounted(renderDiagram);
watch(isDark, renderDiagram);
onBeforeUnmount(() => {
  renderToken++;
});
</script>

<template>
  <figure class="zk-mermaid">
    <pre v-if="!rendered" class="zk-mermaid-fallback">{{ source }}</pre>
    <div ref="host" class="zk-mermaid-canvas"></div>
  </figure>
</template>
