<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useData } from "vitepress";

const props = defineProps<{ code: string }>();
const { isDark } = useData();
const host = ref<HTMLElement | null>(null);
const viewport = ref<HTMLElement | null>(null);
const rendered = ref(false);
const fullscreen = ref(false);

// 渲染后的自然尺寸（viewBox）与当前缩放比：容器宽度小于图的自然宽度时按比例缩小，
// 让读者先看到全貌，再用缩放按钮或全屏查看细节。
const naturalWidth = ref(0);
const scale = ref(1);
// fitMode 为 true 时缩放跟随容器宽度自动重算，手动缩放后退出该模式。
const fitMode = ref(true);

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

const scaleLabel = computed(() => `${Math.round(scale.value * 100)}%`);

// applyScale 通过改写 SVG 的 CSS 宽度实现缩放：SVG 是矢量图形，等比放大缩小不会失真，
// 同时外层 viewport 的 overflow-x 仍然为放大后的图提供横向滚动。
function applyScale(): void {
  const svgElement = host.value?.querySelector<SVGSVGElement>("svg");
  if (!svgElement || naturalWidth.value <= 0) {
    return;
  }
  svgElement.style.width = `${Math.round(naturalWidth.value * scale.value)}px`;
  svgElement.style.maxWidth = "none";
  svgElement.style.height = "auto";
}

function availableWidth(): number {
  return Math.max(0, (viewport.value?.clientWidth ?? 0) - 2);
}

// fitToWidth 让整张图落在一屏宽度内；上限 1 表示不放大，下限 0.25 避免缩到无法辨认。
function fitToWidth(): void {
  fitMode.value = true;
  const available = availableWidth();
  if (available <= 0 || naturalWidth.value <= 0) {
    return;
  }
  scale.value = Math.min(1, Math.max(0.25, available / naturalWidth.value));
  applyScale();
}

function zoomBy(delta: number): void {
  fitMode.value = false;
  scale.value = Math.min(2, Math.max(0.25, Math.round((scale.value + delta) * 100) / 100));
  applyScale();
}

// resetZoom 还原 100% 原始尺寸，超出容器的部分由横向滚动承接。
function resetZoom(): void {
  fitMode.value = false;
  scale.value = 1;
  applyScale();
}

async function toggleFullscreen(): Promise<void> {
  fullscreen.value = !fullscreen.value;
  await nextTick();
  fitToWidth();
}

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
    const svgElement = host.value.querySelector<SVGSVGElement>("svg");
    const viewBox = svgElement?.viewBox.baseVal;
    naturalWidth.value = viewBox && viewBox.width > 0 ? viewBox.width : 0;
    bindFunctions?.(host.value);
    rendered.value = true;
    // 渲染后先按容器宽度适配，图比容器窄时保持 100%。
    fitToWidth();
  } catch (error) {
    // 语法错误或渲染失败时保留原始代码块，避免读者面对一片空白。
    if (token !== renderToken) {
      return;
    }
    if (host.value) {
      host.value.innerHTML = "";
    }
    rendered.value = false;
    naturalWidth.value = 0;
    // eslint-disable-next-line no-console
    console.error("Mermaid render failed", error);
  }
}

// onKeydown 让全屏视图可以用 Esc 退出，与常见阅读器一致。
function onKeydown(event: KeyboardEvent): void {
  if (event.key === "Escape" && fullscreen.value) {
    fullscreen.value = false;
    fitToWidth();
  }
}

let resizeObserver: ResizeObserver | null = null;
let resizeFrame = 0;

// observeResize 只在「适配宽度」模式下跟随容器变化重算，手动缩放后不打扰读者的视图。
function observeResize(): void {
  if (typeof ResizeObserver === "undefined") {
    return;
  }
  resizeObserver = new ResizeObserver(() => {
    if (!fitMode.value) {
      return;
    }
    cancelAnimationFrame(resizeFrame);
    resizeFrame = requestAnimationFrame(() => {
      if (fitMode.value) {
        fitToWidth();
      }
    });
  });
  if (viewport.value) {
    resizeObserver.observe(viewport.value);
  }
}

watch(fullscreen, (value) => {
  if (typeof document === "undefined") {
    return;
  }
  document.body.style.overflow = value ? "hidden" : "";
});

onMounted(() => {
  renderDiagram();
  observeResize();
  window.addEventListener("keydown", onKeydown);
});

watch(isDark, renderDiagram);

onBeforeUnmount(() => {
  renderToken++;
  resizeObserver?.disconnect();
  cancelAnimationFrame(resizeFrame);
  window.removeEventListener("keydown", onKeydown);
  if (typeof document !== "undefined") {
    document.body.style.overflow = "";
  }
});
</script>

<template>
  <figure class="zk-mermaid" :class="{ 'is-fullscreen': fullscreen }">
    <pre v-if="!rendered" class="zk-mermaid-fallback">{{ source }}</pre>
    <div v-if="rendered" class="zk-mermaid-toolbar">
      <button type="button" aria-label="缩小" title="缩小" @click="zoomBy(-0.1)">−</button>
      <button type="button" :aria-label="`当前缩放 ${scaleLabel}，点击恢复 100%`" :title="`当前 ${scaleLabel}，点击恢复 100%`" @click="resetZoom">
        {{ scaleLabel }}
      </button>
      <button type="button" aria-label="放大" title="放大" @click="zoomBy(0.1)">+</button>
      <button type="button" title="按容器宽度显示全图" @click="fitToWidth">适配</button>
      <button type="button" :aria-label="fullscreen ? '退出全屏' : '全屏查看'" :title="fullscreen ? '退出全屏（Esc）' : '全屏查看'" @click="toggleFullscreen">
        {{ fullscreen ? "退出" : "全屏" }}
      </button>
    </div>
    <div ref="viewport" class="zk-mermaid-viewport">
      <div ref="host" class="zk-mermaid-canvas"></div>
    </div>
  </figure>
</template>
