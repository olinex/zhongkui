// 前端约定检查：把几条靠人工自觉的约定变成检查期可见的问题。
// 1. 布局根：页面模板必须自己包裹布局组件，否则能访问但丢失 AppBar / 侧边栏；
// 2. 开关读取：功能开关统一走 featuresStore.isEnable()，禁止直接读 enabled[key]；
// 3. AI 门禁：ai/ 前缀页面在导航登记或显式判定 FEATURE_AI；
// 4. 权限声明：requiresAuth: true 的页面必须同时声明 requiresPerm；
// 5. 内联 style：运行期计算的 :style 绑定必须有统一前缀的注解。
// 运行方式：在 web 目录执行 `node scripts/check-conventions.mjs`（等价 npm run conventions）。

import { readFileSync, readdirSync } from "node:fs";
import { join, sep } from "node:path";

// WEB_ROOT 以脚本运行目录为 web 根：脚本假定从 web/ 下启动，不做目录猜测
const WEB_ROOT = process.cwd();

// problems 收集全部问题，非空即失败；line 从 1 开始
const problems = [];
// stats 记录每类约定实际检查到的条目数，通过时用于一行摘要
const stats = { layout: 0, featureRead: 0, aiGate: 0, permission: 0, inlineStyle: 0 };

// 布局根豁免表：只豁免重定向中转页（不渲染页面内容），不在目录级别放宽
const LAYOUT_EXEMPT = new Map([
  ["src/pages/[...path].vue", "通配兜底页：只做 router.replace 到 404，不渲染任何页面内容"],
  [
    "src/pages/[language]/feedback-loop/index.vue",
    "分组入口页：只做 router.replace 到子页，不渲染页面内容",
  ],
]);

// 开关读取豁免：只有 features store 自身需要读写原始映射
const FEATURE_READ_EXEMPT = new Set(["src/stores/features.ts"]);

// toPosix 统一路径分隔符：输出与豁免表统一使用 / 写法
function toPosix(path) {
  return path.split(sep).join("/");
}

// reportReadFailure 读取失败必须报错，不允许静默跳过
function reportReadFailure(rel, err) {
  problems.push({ file: rel, line: 1, message: `读取失败：${err.message}` });
}

// listFiles 递归收集目录下指定后缀的文件，返回相对 web 根的 / 分隔路径
function listFiles(relDir, suffixes) {
  const found = [];
  const walk = (rel) => {
    let entries;
    try {
      entries = readdirSync(join(WEB_ROOT, rel), { withFileTypes: true });
    } catch (err) {
      reportReadFailure(rel, err);
      return;
    }
    for (const entry of entries) {
      const childRel = `${rel}/${entry.name}`;
      if (entry.isDirectory()) {
        walk(childRel);
        continue;
      }
      if (suffixes.some((suffix) => entry.name.endsWith(suffix))) {
        found.push(toPosix(childRel));
      }
    }
  };
  walk(relDir);
  return found.sort();
}

// readText 读取文件内容，失败时记录问题并返回 null
function readText(rel) {
  try {
    return readFileSync(join(WEB_ROOT, rel), "utf8");
  } catch (err) {
    reportReadFailure(rel, err);
    return null;
  }
}

// lineOfIndex 把字符下标换算为行号（从 1 开始）
function lineOfIndex(text, index) {
  return text.slice(0, index).split("\n").length;
}

// routeBlockOf 取出 SFC 的 <route> 块；不存在时返回 null
function routeBlockOf(text) {
  const match = /<route[^>]*>([\s\S]*?)<\/route>/.exec(text);
  if (!match) {
    return null;
  }
  return { raw: match[1], start: match.index + match[0].indexOf(match[1]) };
}

// routeNameOf 从 <route> 块解析路由名，去掉引号
function routeNameOf(blockRaw) {
  const match = /^\s*name:\s*(.+?)\s*$/m.exec(blockRaw);
  if (!match) {
    return null;
  }
  return match[1].replace(/^["']|["']$/g, "");
}

// checkLayoutRoot 检查每个页面模板自带的布局根
function checkLayoutRoot() {
  for (const rel of listFiles("src/pages", [".vue"])) {
    if (LAYOUT_EXEMPT.has(rel)) {
      continue;
    }
    const text = readText(rel);
    if (text === null) {
      continue;
    }
    stats.layout += 1;
    if (/<(main-layout|central-layout|v-layout)[\s>]/.test(text)) {
      continue;
    }
    problems.push({
      file: rel,
      line: 1,
      message: "页面缺少布局根：模板需包含 <main-layout / <central-layout / <v-layout",
    });
  }
}

// checkFeatureRead 检查功能开关越界读取
function checkFeatureRead() {
  for (const rel of listFiles("src", [".ts", ".vue"])) {
    if (FEATURE_READ_EXEMPT.has(rel)) {
      continue;
    }
    const text = readText(rel);
    if (text === null) {
      continue;
    }
    stats.featureRead += 1;
    text.split("\n").forEach((line, index) => {
      if (!/enabled\[/.test(line)) {
        return;
      }
      const trimmed = line.trim();
      // 注释行不算读取
      if (trimmed.startsWith("//") || trimmed.startsWith("/*") || trimmed.startsWith("*")) {
        return;
      }
      problems.push({
        file: rel,
        line: index + 1,
        message: "禁止直接读取 enabled[...]：功能开关统一走 featuresStore.isEnable()",
      });
    });
  }
}

// checkAiGate 检查 ai/ 页面的功能门禁覆盖
function checkAiGate() {
  const navText = readText("src/navigation.ts") ?? "";
  const navRouteNames = new Set(
    [...navText.matchAll(/routeName:\s*"([^"]+)"/g)].map((match) => match[1]),
  );
  for (const rel of listFiles("src/pages/[language]/ai", [".vue"])) {
    const text = readText(rel);
    if (text === null) {
      continue;
    }
    stats.aiGate += 1;
    const block = routeBlockOf(text);
    const name = block ? routeNameOf(block.raw) : null;
    if (name === null) {
      problems.push({
        file: rel,
        line: 1,
        message: '缺少 <route lang="yaml"> 的 name 声明，无法判定 AI 门禁归属',
      });
      continue;
    }
    if (navRouteNames.has(name)) {
      continue;
    }
    if (/isEnable\(\s*FEATURE_AI\s*\)/.test(text)) {
      continue;
    }
    problems.push({
      file: rel,
      line: lineOfIndex(text, block.start),
      message: `ai 页面（${name}）未在导航登记，也未显式判定 FEATURE_AI：请在导航登记或显式判定功能开关`,
    });
  }
}

// checkPermission 检查受保护页面的权限声明
function checkPermission() {
  for (const rel of listFiles("src/pages", [".vue"])) {
    const text = readText(rel);
    if (text === null) {
      continue;
    }
    stats.permission += 1;
    const block = routeBlockOf(text);
    if (!block) {
      continue;
    }
    const authMatch = /requiresAuth:\s*true/.exec(block.raw);
    if (!authMatch) {
      continue;
    }
    if (/requiresPerm:/.test(block.raw)) {
      continue;
    }
    problems.push({
      file: rel,
      line: lineOfIndex(text, block.start + authMatch.index),
      message: "requiresAuth: true 的页面必须同时声明 requiresPerm（true / false 均算已声明）",
    });
  }
}

// checkInlineStyle 检查内联 style 注解：注解写在同一行或上一非空行；
// 多行开标签时 HTML 不允许在标签内部写注释，故允许写在元素开标签的上一行
function checkInlineStyle() {
  for (const rel of listFiles("src", [".vue"])) {
    const text = readText(rel);
    if (text === null) {
      continue;
    }
    const lines = text.split("\n");
    lines.forEach((line, index) => {
      if (!line.includes(":style=")) {
        return;
      }
      stats.inlineStyle += 1;
      if (line.includes("内联 style")) {
        return;
      }
      let prev = index - 1;
      while (prev >= 0 && lines[prev].trim() === "") {
        prev -= 1;
      }
      if (prev >= 0 && lines[prev].includes("内联 style")) {
        return;
      }
      // 向上找到元素开标签所在行；开标签跨行时再检查其上一非空行
      let tagIndex = -1;
      for (let i = prev; i >= 0; i -= 1) {
        if (lines[i].trim().startsWith("<")) {
          tagIndex = i;
          break;
        }
      }
      const tagIsMultiline = tagIndex > 0 && !lines[tagIndex].includes(">");
      if (tagIsMultiline) {
        let above = tagIndex - 1;
        while (above >= 0 && lines[above].trim() === "") {
          above -= 1;
        }
        if (above >= 0 && lines[above].includes("内联 style")) {
          return;
        }
      }
      problems.push({
        file: rel,
        line: index + 1,
        message: "内联 style 缺少注解：请补注释「内联 style：运行期计算值（理由）」",
      });
    });
  }
}

checkLayoutRoot();
checkFeatureRead();
checkAiGate();
checkPermission();
checkInlineStyle();

const total =
  stats.layout + stats.featureRead + stats.aiGate + stats.permission + stats.inlineStyle;

if (problems.length === 0) {
  console.log(
    `检查范围：布局根 ${stats.layout} 页，开关读取 ${stats.featureRead} 文件，` +
      `AI 门禁 ${stats.aiGate} 页，权限声明 ${stats.permission} 页，` +
      `内联 style ${stats.inlineStyle} 处`,
  );
  console.log(`前端约定检查通过（${total} 项）`);
} else {
  for (const problem of problems) {
    console.log(`${problem.file}:${problem.line} ${problem.message}`);
  }
  console.log(`前端约定检查失败（${problems.length} 处）`);
  process.exitCode = 1;
}
