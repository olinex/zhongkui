import { describe, expect, it, vi } from "vitest";

import { Perm, type NavPerm } from "@/perms";
import { FEATURE_AI } from "@/stores/features";
import { SYSTEM_TENANT } from "@/stores/local";

import {
  featureOfRoute,
  navChildAllowed,
  navChildByRoute,
  navigationGroups,
  permAllowed,
  permOfRoute,
  type NavChild,
} from "./navigation";

// navigation.ts 经 @/stores/features → @/apis/base 依赖 app store，后者会拉入 i18n 虚拟模块与
// localStorage（node 环境下无法加载）；被测函数只读导航声明，不读取语言与租户，故替换为最小替身。
vi.mock("@/stores/app", () => ({
  useAppStore: () => ({ language: "en", tenant: "default" }),
}));

type CanFn = (perm: NavPerm) => boolean;

// allowAll / allowNone 覆盖「持有全部权限」与「不持有任何权限」两个极端。
const allowAll: CanFn = () => true;
const allowNone: CanFn = () => false;
// allowOnly 只放行列出的权限点，用于验证「任一命中」判定。
const allowOnly =
  (...allowed: NavPerm[]): CanFn =>
  (perm) =>
    allowed.includes(perm);

// childOf 取导航声明中的子项；未登记时直接失败，避免用例在缺少数据时静默通过。
function childOf(routeName: string): NavChild {
  const child = navChildByRoute(routeName);
  if (!child) {
    throw new Error(`导航中缺少路由声明: ${routeName}`);
  }
  return child;
}

describe("permAllowed", () => {
  it("未声明权限点视为满足", () => {
    expect(permAllowed(undefined, allowNone)).toBe(true);
  });

  it("单个权限点按 can 结果返回", () => {
    expect(permAllowed(Perm.ai.memory.list, allowOnly(Perm.ai.memory.list))).toBe(true);
    expect(permAllowed(Perm.ai.memory.list, allowNone)).toBe(false);
  });

  it("数组按任一命中返回", () => {
    // 知识库入口同时登记租户范围与系统范围，只持有系统范围也应通过
    const perm: NavPerm[] = [Perm.ai.doc.list, Perm.ai.doc.systemList];

    expect(permAllowed(perm, allowOnly(Perm.ai.doc.systemList))).toBe(true);
    expect(permAllowed(perm, allowOnly(Perm.admin.tenant.list))).toBe(false);
  });
});

describe("navChildAllowed", () => {
  it("systemOnly 子项在非系统租户下不可见", () => {
    // Admin LLM Config 是平台级配置入口，普通租户下即使持有权限点也不可见
    expect(navChildAllowed(childOf("Admin LLM Config"), allowAll, "default")).toBe(false);
  });

  it("systemOnly 子项在系统租户下仍按权限点判定", () => {
    const child = childOf("Admin LLM Config");

    expect(navChildAllowed(child, allowOnly(Perm.admin.llm.modelList), SYSTEM_TENANT)).toBe(true);
    expect(navChildAllowed(child, allowNone, SYSTEM_TENANT)).toBe(false);
  });

  it("普通子项只按权限点判定，与租户无关", () => {
    const child = childOf("Traffic List");

    expect(navChildAllowed(child, allowOnly(Perm.traffic.ipv4Tcp.list), "default")).toBe(true);
    expect(navChildAllowed(child, allowNone, SYSTEM_TENANT)).toBe(false);
  });
});

describe("featureOfRoute", () => {
  it("子项未声明 feature 时继承所属分组", () => {
    // AI 分组声明了 feature，其子项 AI Knowledge List 自身未声明
    expect(featureOfRoute("AI Knowledge List")).toBe(FEATURE_AI);
  });

  it("子项自身声明的 feature 优先于所属分组", () => {
    // 真实导航中暂无子项级 feature 声明，临时追加一条声明覆盖优先级分支
    const probeRoute = "Test Feature Priority Route";
    navigationGroups.push({
      title: "navbar.test.group",
      icon: "mdi-test-tube",
      value: "test",
      feature: "groupFeature",
      childrens: [
        {
          title: "navbar.test.child",
          icon: "mdi-test-tube",
          routeName: probeRoute,
          feature: "childFeature",
        },
      ],
    });
    try {
      expect(featureOfRoute(probeRoute)).toBe("childFeature");
    } finally {
      navigationGroups.pop();
    }
  });

  it("分组未声明 feature 或路由未登记时返回 undefined", () => {
    // Traffic List 所在的 traffic 分组未声明 feature
    expect(featureOfRoute("Traffic List")).toBeUndefined();
    expect(featureOfRoute("Unregistered Route")).toBeUndefined();
  });
});

describe("navChildByRoute / permOfRoute", () => {
  it("返回导航声明中的子项与其权限点", () => {
    const child = childOf("AI Knowledge List");

    expect(child.title).toBe("navbar.ai.knowledge");
    expect(child.tenantScoped).toBe(true);
    expect(permOfRoute("AI Knowledge List")).toEqual([Perm.ai.doc.list, Perm.ai.doc.systemList]);
  });

  it("平台级子项可从声明中解析出 systemOnly 与权限点", () => {
    expect(childOf("Admin LLM Config").systemOnly).toBe(true);
    expect(permOfRoute("Admin LLM Config")).toBe(Perm.admin.llm.modelList);
  });

  it("未登记路由返回 undefined", () => {
    expect(navChildByRoute("Unregistered Route")).toBeUndefined();
    expect(permOfRoute("Unregistered Route")).toBeUndefined();
  });
});
