<template>
  <!-- 内联 style：运行期计算值（尺寸由行列数与单元格边长算出，保证热力单元为正方形，居中由调用方负责） -->
  <v-chart :style="{ height: chartHeight, width: chartWidth }" :option="option" />
</template>

<script setup lang="ts" name="heatmap-chart">
import { HeatmapChart } from "echarts/charts";
import { GridComponent, TooltipComponent, VisualMapComponent } from "echarts/components";
import { use } from "echarts/core";
import { CanvasRenderer } from "echarts/renderers";
import VChart from "vue-echarts";

import { useChartTheme, withChartTheme } from "@/utils/chartTheme";

use([HeatmapChart, CanvasRenderer, GridComponent, TooltipComponent, VisualMapComponent]);

// 网格四周留白：左侧容纳小时标签，底部容纳倾斜的日期标签
const GRID_LEFT = 46;
const GRID_TOP = 8;
const GRID_RIGHT = 8;
// X_LABEL_ROTATE 横轴标签倾斜角度：竖直不好读、水平会相互覆盖，统一 45° 斜排
const X_LABEL_ROTATE = 45;
// X_LABEL_CHAR_WIDTH 12px 字号下每个字符的估算宽度（日期/小时标签均为数字与短横线）
const X_LABEL_CHAR_WIDTH = 7;

const props = withDefaults(
  defineProps<{
    // xLabels 日期轴标签（按天）
    xLabels: string[];
    // yLabels 时刻轴标签（按小时或分钟）
    yLabels: string[];
    // values 热力矩阵项 [xIndex, yIndex, count]
    values: [number, number, number][];
    // cellSize 单元格边长（像素）：固定宽高比保证方格为正方形
    cellSize?: number;
  }>(),
  { cellSize: 18 },
);

const chartTheme = useChartTheme();

// xLabelMetrics 由最长标签估算倾斜后的水平投影与垂直高度：
// 投影大于单元格宽度时按间隔抽稀标签，避免相邻标签互相覆盖；底部留白按投影高度计算
const xLabelMetrics = computed<{ interval: number; bottom: number }>(() => {
  const maxChars = Math.max(1, ...props.xLabels.map((label) => label.length));
  const width = maxChars * X_LABEL_CHAR_WIDTH;
  // 45° 倾斜后的水平投影与垂直占用均为 width / √2
  const projected = width * Math.SQRT1_2;
  return {
    interval: Math.max(0, Math.ceil(projected / props.cellSize) - 1),
    bottom: 24 + Math.min(56, Math.round(projected)),
  };
});
// gridBottom 底部留白：容纳倾斜的日期/小时标签
const gridBottom = computed<number>(() => xLabelMetrics.value.bottom);

// gridWidth / gridHeight 绘图区尺寸：列宽 = 行高 = cellSize，从而每个方格为正方形
const gridWidth = computed<number>(() => props.xLabels.length * props.cellSize);
const gridHeight = computed<number>(() => props.yLabels.length * props.cellSize);
// chartWidth / chartHeight 图表整体尺寸：绘图区 + 四周标签留白
const chartWidth = computed<string>(() => `${GRID_LEFT + gridWidth.value + GRID_RIGHT}px`);
const chartHeight = computed<string>(() => `${GRID_TOP + gridHeight.value + gridBottom.value}px`);

// maxCount 视觉映射上界：至少为 1，避免全 0 数据形成非法区间
const maxCount = computed<number>(() => Math.max(1, ...props.values.map((item) => item[2])));

const option = computed(() => {
  const theme = chartTheme.value;
  // 渐变从低对比的容器色过渡到主色：0 命中接近底色，高命中显著突出
  const lowColor = theme.colors["surface-variant"] ?? theme.gridColor;
  const highColor = theme.palette[0] ?? theme.colors["primary"] ?? theme.textColor;
  return withChartTheme(
    {
      grid: {
        left: GRID_LEFT,
        top: GRID_TOP,
        width: gridWidth.value,
        height: gridHeight.value,
        containLabel: false,
      },
      xAxis: {
        type: "category",
        data: props.xLabels,
        axisTick: { show: false },
        axisLine: { show: false },
        splitLine: { show: false },
        splitArea: { show: false },
        // 日期/小时标签斜排并按投影宽度抽稀，兼顾可读性与不重叠
        axisLabel: {
          interval: xLabelMetrics.value.interval,
          rotate: X_LABEL_ROTATE,
        },
      },
      yAxis: {
        type: "category",
        data: props.yLabels,
        axisTick: { show: false },
        axisLine: { show: false },
        splitLine: { show: false },
        splitArea: { show: false },
        axisLabel: { interval: 0 },
      },
      visualMap: {
        show: false,
        min: 0,
        max: maxCount.value,
        inRange: { color: [lowColor, highColor] },
      },
      series: [
        {
          type: "heatmap",
          data: props.values,
          // 单元之间以底色描边分隔，强化「小方格」观感
          itemStyle: {
            borderColor: theme.colors["surface"] ?? theme.tooltipBg,
            borderWidth: 2,
          },
        },
      ],
      tooltip: {
        position: "top",
        formatter: (params: unknown): string => {
          const value = (params as { value?: [number, number, number] }).value;
          if (!value) {
            return "";
          }
          const yLabel = props.yLabels[value[1]];
          // 分钟段标签（如 "15"）与小时标签拼接为 HH:mm，日期/时刻标签（如 "10:00"）直接展示
          const label = yLabel.includes(":")
            ? `${props.xLabels[value[0]]} ${yLabel}`
            : `${props.xLabels[value[0]]}:${yLabel}`;
          return `${label}<br/>${value[2]}`;
        },
      },
    },
    theme,
  );
});
</script>
