import { AxiosError, HttpStatusCode, type AxiosResponse } from "axios";
import { describe, expect, it, vi } from "vitest";

import { Status } from "./@types/base";
import { getResponse } from "./base";

// 拦截器依赖的 app store 会拉入 i18n / localStorage 依赖链，在 node 环境下无法加载，
// 且与 getResponse 的分支语义无关，故替换为最小替身。
vi.mock("@/stores/app", () => ({
  useAppStore: () => ({ language: "en", tenant: "default" }),
}));

// 错误日志只用于断言「回调异常被记录后抛出」，替换后既可控也避免污染测试输出。
const { errorLog } = vi.hoisted(() => ({ errorLog: vi.fn() }));
vi.mock("consola", () => ({
  default: { error: errorLog, debug: vi.fn() },
}));

// fakeResponse 构造最小响应：只填 getResponse 读取的 status / data / headers。
function fakeResponse<T>(status: number, data: T): AxiosResponse<T> {
  return {
    status,
    statusText: String(status),
    data,
    headers: {},
  } as unknown as AxiosResponse<T>;
}

describe("getResponse", () => {
  it("2xx 响应返回 Success，且在返回前等到 success 回调结束", async () => {
    let callbackFinished = false;
    const status = await getResponse<{ value: string }>(
      Promise.resolve(
        fakeResponse(HttpStatusCode.Ok, { code: 0, summary: "ok", data: { value: "ok" } }),
      ),
      async (rsp) => {
        // 用宏任务等待：若实现未 await 回调，标志在断言时必然仍未置位
        await new Promise<void>((resolve) => setTimeout(resolve, 0));
        expect(rsp.data.value).toBe("ok");
        callbackFinished = true;
      },
    );

    expect(callbackFinished).toBe(true);
    expect(status).toBe(Status.Success);
  });

  it("非 2xx 响应调用 failed 并返回 Fail", async () => {
    const failed = vi.fn(async () => {});
    const status = await getResponse(
      Promise.resolve(fakeResponse(HttpStatusCode.NotFound, { code: 1000, summary: "not found" })),
      vi.fn(async () => {}),
      failed,
    );

    expect(failed).toHaveBeenCalledTimes(1);
    expect(status).toBe(Status.Fail);
  });

  it("success 回调内部抛错时向上抛出原错误，不归类为 NoRequest", async () => {
    const callbackErr = new Error("回调内部错误");
    const noRequest = vi.fn(async () => {});
    errorLog.mockClear();

    await expect(
      getResponse(
        Promise.resolve(fakeResponse(HttpStatusCode.Ok, { code: 0, summary: "ok", data: null })),
        async () => {
          throw callbackErr;
        },
        undefined,
        undefined,
        noRequest,
      ),
    ).rejects.toBe(callbackErr);

    expect(noRequest).not.toHaveBeenCalled();
    expect(errorLog).toHaveBeenCalledTimes(1);
  });

  it("传输层错误且提供 noResponse 时返回 NoResponse", async () => {
    const fakeRequest = {} as XMLHttpRequest;
    const noResponse = vi.fn(async () => {});
    const status = await getResponse(
      Promise.reject(new AxiosError("boom", undefined, undefined, fakeRequest)),
      vi.fn(async () => {}),
      undefined,
      noResponse,
    );

    expect(noResponse).toHaveBeenCalledWith(fakeRequest);
    expect(status).toBe(Status.NoResponse);
  });

  it("final 在成功与失败路径都执行，且早于返回", async () => {
    const order: string[] = [];
    const final = vi.fn(async () => {
      order.push("final");
    });

    const okStatus = await getResponse(
      Promise.resolve(fakeResponse(HttpStatusCode.Ok, { code: 0, summary: "ok", data: null })),
      async () => {
        order.push("success");
      },
      undefined,
      undefined,
      undefined,
      final,
    );
    expect(order).toEqual(["success", "final"]);
    expect(okStatus).toBe(Status.Success);

    order.length = 0;
    const failStatus = await getResponse(
      Promise.resolve(
        fakeResponse(HttpStatusCode.InternalServerError, { code: 1000, summary: "boom" }),
      ),
      async () => {
        order.push("success");
      },
      async () => {
        order.push("failed");
      },
      undefined,
      undefined,
      final,
    );
    expect(order).toEqual(["failed", "final"]);
    expect(failStatus).toBe(Status.Fail);
  });
});
