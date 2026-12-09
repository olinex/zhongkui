// Plugins
import AutoImport from "unplugin-auto-import/vite";
import Components from "unplugin-vue-components/vite";
import Fonts from "unplugin-fonts/vite";
import Layouts from "vite-plugin-vue-layouts";
import Vue from "@vitejs/plugin-vue";
import VueRouter from "unplugin-vue-router/vite";
import Vuetify, { transformAssetUrls } from "vite-plugin-vuetify";
import vueI18n from "@intlify/unplugin-vue-i18n/vite";

// Utilities
import path from "path";
import { defineConfig, loadEnv, type Plugin } from "vite";
import { fileURLToPath, URL } from "node:url";
import { nodePolyfills } from "vite-plugin-node-polyfills";
import { buildInfoEnv, defaultBuildInfo } from "./build.config";

// canonicalDevHost 把 127.0.0.1 的开发入口重定向到 localhost。
// 令牌是 host-only Cookie，localhost 与 127.0.0.1 在浏览器中属于两个不同的站点，
// 无法共享登录态（且 localhost 页面请求 127.0.0.1 后端属跨站，SameSite=Lax 会丢弃 Cookie）。
// 固定一个开发入口后，用户从任一写法进入都落到同一站点，登录状态保持一致。
function canonicalDevHost(): Plugin {
  return {
    name: "canonical-dev-host",
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const host = req.headers.host ?? "";
        const separator = host.indexOf(":");
        const hostname = separator >= 0 ? host.slice(0, separator) : host;
        // 只重定向文档导航：模块、静态资源与 HMR 请求若被 307 到另一 origin，
        // 会被浏览器的模块脚本同源/CORS 规则拦截，页面表现为样式与字段缺失。
        const accept = req.headers.accept ?? "";
        const isDocument = req.method === "GET" && accept.includes("text/html");
        if (hostname !== "127.0.0.1" || !isDocument) {
          next();
          return;
        }
        const port = separator >= 0 ? host.slice(separator) : "";
        res.statusCode = 307;
        res.setHeader("Location", `http://localhost${port}${req.url ?? "/"}`);
        res.end();
      });
    },
  };
}

// https://vitejs.dev/config/
export default defineConfig(({ mode }) => {
  // loadEnv 同时读取 .env* 与 process.env，环境变量优先于 build.config.ts 的默认值
  const env = loadEnv(mode, process.cwd(), "VITE_");
  const buildInfo = {
    tag: env[buildInfoEnv.tag]?.trim() || defaultBuildInfo.tag,
    commit: env[buildInfoEnv.commit]?.trim() || defaultBuildInfo.commit,
  };

  return {
    plugins: [
      canonicalDevHost(),
      vueI18n({
        runtimeOnly: false,
        compositionOnly: true,
        defaultSFCLang: "yaml",
        include: path.resolve(__dirname, "./src/locales/**"),
      }),
      nodePolyfills({
        globals: { Buffer: true },
      }),
      VueRouter({
        dts: "src/typed-router.d.ts",
      }),
      Layouts(),
      AutoImport({
        imports: [
          "vue",
          {
            "vue-router/auto": ["useRoute", "useRouter"],
          },
        ],
        dts: "src/auto-imports.d.ts",
        eslintrc: {
          enabled: true,
        },
        vueTemplate: true,
      }),
      Components({
        dirs: ["src/components/", "src/layouts/"],
        dts: "src/components.d.ts",
      }),
      Vue({
        template: { transformAssetUrls },
      }),
      // https://github.com/vuetifyjs/vuetify-loader/tree/master/packages/vite-plugin#readme
      Vuetify({
        autoImport: true,
        styles: {
          configFile: "src/styles/settings.scss",
        },
      }),
      Fonts({
        google: {
          families: [
            {
              name: "Roboto",
              styles: "wght@100;300;400;500;700;900",
            },
          ],
        },
      }),
    ],
    define: {
      "process.env": {
        ZHONGKUI_BASE_URL: env.VITE_ZHONGKUI_BASE_URL,
      },
      // 构建标识（tag / commit）编译期固化进产物，展示见 components/base/BuildStamp.vue
      __BUILD_INFO__: JSON.stringify(buildInfo),
    },
    resolve: {
      alias: {
        "@": fileURLToPath(new URL("./src", import.meta.url)),
      },
      extensions: [".js", ".json", ".jsx", ".mjs", ".ts", ".tsx", ".vue"],
    },
    server: {
      port: 8000,
      // 关闭 Vite 自带的 CORS 预检：API 已改为同源代理，但列表元信息走 OPTIONS，
      // Vite 的预检中间件会直接以 204 空响应短路，导致前端拿不到表头/筛选字段
      // （表现为表格只剩勾选框、字段不展示）。
      cors: false,
      // 开发代理：API 与页面保持同源，避免 localhost 页面请求 127.0.0.1:8080 时
      // SameSite=Lax 的令牌 Cookie 被浏览器按跨站处理（不下发、不携带）。
      proxy: {
        "/api": {
          target: env.VITE_DEV_API_TARGET?.trim() || "http://127.0.0.1:8080",
          changeOrigin: false,
        },
      },
    },
    css: {
      preprocessorOptions: {
        sass: {
          api: "modern-compiler",
        },
        scss: {
          api: "modern-compiler",
        },
      },
    },
    // vite-plugin-vuetify's autoImport generates `vuetify/components/*` imports
    // on-the-fly during .vue transform, so Vite's dep optimizer cannot discover
    // them at startup. Without excluding vuetify, the first page load triggers
    // "new dependencies optimized -> reloading", aborting in-flight requests
    // (ERR_ABORTED) and breaking the dynamic import of lazy routes.
    // This mirrors the official `create vuetify` Vite template.
    optimizeDeps: {
      exclude: ["vuetify"],
    },
  };
});
