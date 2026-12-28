import { describe, expect, it, vi } from "vitest";

import { createAssistantLineConsumer, parseEventBlock } from "./ai";

// ai.ts 经 ./base 依赖 app store（会拉入 i18n / localStorage 依赖链，node 环境下无法加载），
// 此处替换为最小替身；被测的两个解析函数不读取语言与租户。
vi.mock("@/stores/app", () => ({
  useAppStore: () => ({ language: "en", tenant: "default" }),
}));

// 调试日志与请求地址构造无关本次断言，替换后避免污染测试输出。
vi.mock("consola", () => ({
  default: { error: vi.fn(), debug: vi.fn() },
}));

describe("parseEventBlock", () => {
  it("解析 id / event / data 三行", () => {
    const block = 'id: 7\nevent: delta\ndata: {"stage":"embed","delta":"x"}';

    expect(parseEventBlock(block)).toEqual({
      type: "delta",
      id: 7,
      data: { stage: "embed", delta: "x" },
    });
  });

  it("缺少 event 行时返回 null", () => {
    expect(parseEventBlock('id: 1\ndata: {"a":1}')).toBeNull();
  });

  it("缺少 data 行（ping 保活）时返回 null", () => {
    expect(parseEventBlock("id: 1\nevent: ping")).toBeNull();
  });

  it("负载非 JSON 时抛错，由块解析器吞掉", () => {
    expect(() => parseEventBlock("event: delta\ndata: not-json")).toThrow();
  });
});

describe("createAssistantLineConsumer", () => {
  it("正常事件先上报序号再下发事件", () => {
    const calls: string[] = [];
    const consumer = createAssistantLineConsumer({
      onSeq: (seq) => {
        calls.push(`seq:${seq}`);
      },
      onEvent: () => {
        calls.push("event");
      },
    });

    consumer.consume("id: 42");
    consumer.consume('data: {"type":"run.idle","payload":{"phase":"done"}}');

    expect(calls).toEqual(["seq:42", "event"]);
  });

  it("[DONE] 与空载荷不触发任何回调", () => {
    const onSeq = vi.fn();
    const onEvent = vi.fn();
    const consumer = createAssistantLineConsumer({ onSeq, onEvent });

    consumer.consume("id: 5");
    consumer.consume("data: [DONE]");
    consumer.consume("id: 6");
    consumer.consume("data:");

    expect(onSeq).not.toHaveBeenCalled();
    expect(onEvent).not.toHaveBeenCalled();
  });

  it("非法 JSON 不触发事件，且重置待发游标", () => {
    const onSeq = vi.fn();
    const onEvent = vi.fn();
    const consumer = createAssistantLineConsumer({ onSeq, onEvent });

    consumer.consume("id: 5");
    consumer.consume("data: {oops");
    // 解析失败已丢弃 id: 5，随后的合法负载不再携带游标
    consumer.consume('data: {"type":"run.idle","payload":{"phase":"done"}}');

    expect(onEvent).toHaveBeenCalledTimes(1);
    expect(onSeq).not.toHaveBeenCalled();
  });

  it("注释行、event: 与 retry: 行被忽略", () => {
    const onSeq = vi.fn();
    const onEvent = vi.fn();
    const consumer = createAssistantLineConsumer({ onSeq, onEvent });

    consumer.consume(": keep-alive");
    consumer.consume("event: assistant");
    consumer.consume("retry: 3000");
    consumer.consume("");

    expect(onSeq).not.toHaveBeenCalled();
    expect(onEvent).not.toHaveBeenCalled();
  });
});
