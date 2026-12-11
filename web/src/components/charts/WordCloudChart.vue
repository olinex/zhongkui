<template>
  <!-- height 为运行时计算值，width 固定占满容器，故保留 :style 绑定 -->
  <v-chart :style="{ height, width: '100%' }" :option="option" @click="onClick" />
</template>

<script setup lang="ts" name="word-cloud-chart">
import wordCloudInstaller from "@echarts-x/custom-word-cloud";
import { CustomChart } from "echarts/charts";
import { TooltipComponent } from "echarts/components";
import { use } from "echarts/core";
import { CanvasRenderer } from "echarts/renderers";
import VChart from "vue-echarts";

import { useChartTheme } from "@/utils/chartTheme";

// 词云是官方维护的自定义系列（@echarts-x/custom-word-cloud），注册一次即可全应用复用；
// 该系列基于 type='custom' + renderItem='wordCloud' 渲染，故需同时注册 CustomChart。
// 插件自带一份 ECharts 类型声明，与项目依赖被 TS 视为不同实例（运行期同一个安装器），
// 这里收窄为无参副作用安装函数以规避重复类型冲突。
const installWordCloud = wordCloudInstaller as unknown as (ec: unknown) => void;
use([CustomChart, CanvasRenderer, TooltipComponent, installWordCloud]);

const props = withDefaults(
  defineProps<{
    // items 标签及其权重（命中次数）：权重映射为字号
    items: { name: string; value: number }[];
    height?: string | number;
  }>(),
  { height: "220px" },
);

const emits = defineEmits<{
  // select 点击某个标签：由调用方联动热力图
  select: [name: string];
}>();

const chartTheme = useChartTheme();

const option = computed(() => {
  const theme = chartTheme.value;
  return {
    tooltip: {
      formatter: (params: unknown): string => {
        const data = (params as { data?: [string, number] }).data;
        return data ? `${data[0]} · ${data[1]}` : "";
      },
    },
    textStyle: { color: theme.textColor },
    series: [
      {
        type: "custom",
        renderItem: "wordCloud",
        // 自定义系列默认 coordinateSystem 为 cartesian2d，会去找 xAxis "0"；
        // 词云由插件自行布局，不依赖坐标轴，故显式声明 none
        coordinateSystem: "none",
        // 数据项保持 [标签名, 命中次数] 的二元组，点击后按 dataIndex 反查标签
        data: props.items.map((item) => [item.name, item.value]),
        itemPayload: {
          // 中文字号与旋转需要克制的取值范围：保持水平排布、缩小单词间距
          sizeRange: [12, 40],
          rotationRange: [0, 0],
          gridSize: 6,
          shape: "circle",
          shrinkToFit: true,
        },
      },
    ],
  };
});

// onClick 词云项点击：自定义系列回调按数据下标命中，映射回标签名后上抛
const onClick = (params: unknown): void => {
  const index = (params as { dataIndex?: number }).dataIndex;
  if (index === undefined) {
    return;
  }
  const item = props.items[index];
  if (item) {
    emits("select", item.name);
  }
};
</script>
