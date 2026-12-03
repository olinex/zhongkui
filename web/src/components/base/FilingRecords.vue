<template>
  <!-- 备案信息：仅在构建期注入了备案号（VITE_ICP_NUMBER / VITE_POLICE_NUMBER）时渲染。
       与构建标识一样固定在页面底部，常态极淡、悬停加深，不参与页面排版；
       项目可能部署在内网，未注入备案号时整块不出现，也不留占位。 -->
  <div v-if="records.length > 0" class="filing-records zk-filing-records">
    <a
      v-for="record in records"
      :key="record.labelKey"
      class="filing-link"
      :href="record.url"
      target="_blank"
      rel="noopener noreferrer"
    >
      {{ $t(record.labelKey) }}{{ record.number }}
    </a>
  </div>
</template>

<script setup lang="ts" name="filing-records">
// 备案查询入口：未单独注入链接时回落官方查询站点，避免渲染出点不开的空链接
const ICP_QUERY_URL = "https://beian.miit.gov.cn/";
// 公安备案查询地址以备案号中的数字部分作为 code 参数
const POLICE_QUERY_PREFIX = "https://beian.mps.gov.cn/#/query/webSearch?code=";

interface FilingRecord {
  /** 备案类型名称的 i18n 键（含冒号分隔符） */
  labelKey: string;
  /** 备案号原文 */
  number: string;
  /** 备案查询链接 */
  url: string;
}

// 构建期注入的备案号：值为空即视为未配置，对应条目整条不生成
const records: FilingRecord[] = [];

const icpNumber = (import.meta.env.VITE_ICP_NUMBER || "").trim();
if (icpNumber) {
  records.push({
    labelKey: "footer.icp",
    number: icpNumber,
    url: (import.meta.env.VITE_ICP_URL || "").trim() || ICP_QUERY_URL,
  });
}

const policeNumber = (import.meta.env.VITE_POLICE_NUMBER || "").trim();
if (policeNumber) {
  const code = policeNumber.replace(/\D/g, "");
  records.push({
    labelKey: "footer.police",
    number: policeNumber,
    url: (import.meta.env.VITE_POLICE_URL || "").trim() || `${POLICE_QUERY_PREFIX}${code}`,
  });
}
</script>

<style scoped>
/* 固定在页面左下角，与右下角的构建标识对称；左侧让开导航抽屉，
   抽屉宽度由 Vuetify 在 v-main 上发布的 --v-layout-left 给出，故本组件需挂在 v-main 内。 */
.filing-records {
  position: fixed;
  left: calc(var(--v-layout-left, 0px) + var(--zk-space-3));
  bottom: var(--zk-space-1);
  z-index: var(--zk-z-tooltip);
  display: flex;
  flex-wrap: wrap;
  gap: var(--zk-space-1) var(--zk-space-3);
  max-width: calc(100vw - var(--v-layout-left, 0px) - var(--zk-space-6));
}

/* 可点击提示：颜色与字号来自 .zk-filing-records 外壳类，此处只补充悬停下划线 */
.filing-link {
  text-decoration: none;
}

.filing-link:hover,
.filing-link:focus-visible {
  text-decoration: underline;
  text-underline-offset: 2px;
}
</style>
