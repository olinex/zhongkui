<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useData } from "vitepress";
import type { DefaultTheme } from "vitepress";
import type { VersionEntry, VersionFile, VersionSwitcherConfig } from "./types";

// themeConfig.versionSwitcher 是构建期注入的扩展字段，VitePress 默认主题类型未声明它。
const { theme, site } = useData();
const config = computed(
  () =>
    (theme.value as DefaultTheme.Config & { versionSwitcher?: VersionSwitcherConfig })
      .versionSwitcher,
);

// entries 为空表示清单不可下载、格式非法或没有版本项，此时整个下拉框不渲染。
const entries = ref<VersionEntry[]>([]);

// resolveURL 解析清单地址：完整 URL 与站点绝对路径原样使用，其余按站点 base 拼接。
function resolveURL(url: string, base: string): string {
  if (/^(?:[a-z]+:)?\/\//i.test(url)) return url;
  if (url.startsWith("/")) return url;
  return `${base.replace(/\/+$/, "")}/${url.replace(/^\/+/, "")}`;
}

// normalize 只保留 label 与 href 合法的条目；非法项逐条丢弃，不因单条错误整体失败。
function normalize(data: unknown): VersionEntry[] {
  const versions = (data as VersionFile | null)?.versions;
  if (!Array.isArray(versions)) return [];
  const out: VersionEntry[] = [];
  for (const item of versions) {
    if (!item || typeof item !== "object") continue;
    const label = typeof item.label === "string" ? item.label.trim() : "";
    const href = typeof item.href === "string" ? item.href.trim() : "";
    if (!label || !href) continue;
    if (!/^(?:[a-z]+:)?\/\//i.test(href) && !href.startsWith("/")) continue;
    out.push({
      label,
      href,
      version: typeof item.version === "string" ? item.version : undefined,
      latest: item.latest === true,
    });
  }
  return out;
}

// selected 优先匹配构建期版本标识，其次标记 latest 的条目，最后回退首项。
const selected = computed(() => {
  const list = entries.value;
  const current = config.value?.current;
  const hit = current ? list.find((item) => item.version === current) : undefined;
  return (hit ?? list.find((item) => item.latest) ?? list[0])?.href ?? "";
});

function onChange(event: Event) {
  const href = (event.target as HTMLSelectElement).value;
  if (href && href !== selected.value) window.location.assign(href);
}

onMounted(async () => {
  const current = config.value;
  if (!current?.enabled) return;
  try {
    const response = await fetch(resolveURL(current.url, site.value.base), {
      headers: { Accept: "application/json" },
      cache: "no-cache",
    });
    if (!response.ok) return;
    entries.value = normalize(await response.json());
  } catch {
    // 静默降级：清单不可下载时保持隐藏，不影响正文阅读。
  }
});
</script>

<template>
  <div v-if="entries.length > 0" class="zk-version-switcher">
    <label class="zk-version-switcher__label" for="zk-version-switcher">文档版本</label>
    <div class="zk-version-switcher__control">
      <select
        id="zk-version-switcher"
        class="zk-version-switcher__select"
        :value="selected"
        @change="onChange"
      >
        <option v-for="item in entries" :key="item.href" :value="item.href">
          {{ item.label }}
        </option>
      </select>
      <svg class="zk-version-switcher__chevron" viewBox="0 0 12 12" aria-hidden="true">
        <path
          d="M2.5 4.5 6 8l3.5-3.5"
          fill="none"
          stroke="currentColor"
          stroke-width="1.5"
          stroke-linecap="round"
          stroke-linejoin="round"
        />
      </svg>
    </div>
  </div>
</template>

<style scoped>
/* 侧边栏自身已有 32px 内边距，这里不再横向加缩进，使标签与导航项左边缘对齐。 */
.zk-version-switcher {
  margin: 0 0 20px;
}

.zk-version-switcher__label {
  display: block;
  margin-bottom: 8px;
  color: var(--vp-c-text-3);
  font-size: 12px;
  font-weight: 600;
  line-height: 1;
}

.zk-version-switcher__control {
  position: relative;
}

/* 去掉原生箭头后统一由 chevron 图标提供，明暗主题通过 CSS 变量自动适配。 */
.zk-version-switcher__select {
  width: 100%;
  padding: 6px 30px 6px 10px;
  border: 1px solid var(--vp-c-divider);
  border-radius: 8px;
  background-color: var(--vp-c-bg-soft);
  color: var(--vp-c-text-1);
  font-family: inherit;
  font-size: 13px;
  font-weight: 500;
  line-height: 1.6;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  appearance: none;
  -webkit-appearance: none;
  cursor: pointer;
  transition: border-color 0.2s, background-color 0.2s, box-shadow 0.2s;
}

.zk-version-switcher__select:hover {
  border-color: var(--vp-c-brand-1);
}

.zk-version-switcher__select:focus-visible {
  outline: none;
  border-color: var(--vp-c-brand-1);
  box-shadow: 0 0 0 2px var(--vp-c-brand-soft);
}

.zk-version-switcher__chevron {
  position: absolute;
  top: 50%;
  right: 10px;
  width: 12px;
  height: 12px;
  color: var(--vp-c-text-2);
  transform: translateY(-50%);
  pointer-events: none;
}
</style>
