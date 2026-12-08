<template>
  <!-- 备案信息：仅在构建期注入了备案号（VITE_ICP_NUMBER / VITE_POLICE_NUMBER）时渲染。
       与构建标识一起由 PageFooter 静态排在页面内容末尾，不参与 fixed 视口定位；
       公安备案按规范在备案号前展示警方徽标（public/police.png）；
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
      <img
        v-if="record.icon"
        class="filing-icon"
        :src="record.icon"
        width="36"
        height="40"
        alt=""
        aria-hidden="true"
      />
      <span>{{ $t(record.labelKey) }}{{ record.number }}</span>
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
  /** 备案号前的徽标路径（公安备案按规范展示警方徽标），为空时不渲染 */
  icon?: string;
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
    // 公安备案要求备案号前展示警方徽标，徽标随 public 目录发布在站点根路径
    icon: "/police.png",
  });
}
</script>

<style scoped>
/* 备案条目按行内流式排列，位置与左右分列由 PageFooter 统一承担 */
.filing-records {
  display: flex;
  flex-wrap: wrap;
  gap: var(--zk-space-1) var(--zk-space-3);
}

/* 可点击提示：颜色与字号来自 .zk-filing-records 外壳类，此处只补充徽标对齐与悬停下划线 */
.filing-link {
  display: inline-flex;
  align-items: center;
  gap: var(--zk-space-1);
  text-decoration: none;
}

/* 警方徽标：随字号等比缩放，保持原始宽高比，不参与挤压 */
.filing-icon {
  width: auto;
  height: 1.5em;
  flex: 0 0 auto;
}

.filing-link:hover,
.filing-link:focus-visible {
  text-decoration: underline;
  text-underline-offset: 2px;
}
</style>
