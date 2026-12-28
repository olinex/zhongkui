import { defineConfig } from "vitest/config";
import { fileURLToPath, URL } from "node:url";

// 单测配置与应用构建配置刻意分离：vite.config.mts 中的 vuetify / layouts / 自动导入等插件
// 依赖浏览器环境与样式预处理，在 node 环境下初始化会干扰纯函数测试。
// 这里只保留路径别名，使被测模块中的 @/ 引用与运行时一致。
export default defineConfig({
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  test: {
    include: ["src/**/*.spec.ts"],
    environment: "node",
  },
});
