import type { AxiosPromise } from "axios";
import { request } from "./base";
import type {
  InspectorDailyStatIn,
  InspectorStateTaskIn,
  InspectorTaskListIn,
  SchedulerTaskIn,
  SchedulerTaskKeyIn,
  SchedulerTaskToggleIn,
} from "./@types/etl";

export function inspectorServerListGet(): AxiosPromise {
  return request.post("/etl/inspector/server/list", null);
}

export function inspectorSchedulerListGet(): AxiosPromise {
  return request.post("/etl/inspector/scheduler/list", null);
}

export function inspectorQueueListGet(): AxiosPromise {
  return request.post("/etl/inspector/queue/list", null);
}

export function inspectorQueuePauseToggle(name: string, running: boolean): AxiosPromise {
  return request.post(`/etl/inspector/queue/${name}/${running ? "pause" : "unpause"}`, null);
}

export function inspectorDailyStatListGet(data: InspectorDailyStatIn): AxiosPromise {
  return request.post("/etl/inspector/queue/daily-stat/list", data);
}

export function inspectorTaskListGet(data: InspectorTaskListIn): AxiosPromise {
  return request.post("/etl/inspector/task/list", data);
}

export function inspectorStateTaskDelete(data: InspectorStateTaskIn): AxiosPromise {
  return request.post("/etl/inspector/task/state/delete", data);
}

export function inspectorStateTaskArchive(data: InspectorStateTaskIn): AxiosPromise {
  return request.post("/etl/inspector/task/state/archive", data);
}

export function inspectorStateTaskRun(data: InspectorStateTaskIn): AxiosPromise {
  return request.post("/etl/inspector/task/state/run", data);
}

export function inspectorTaskDelete(id: string, queue: string): AxiosPromise {
  return request.post(`/etl/inspector/task/${id}/delete`, { queue: queue });
}

export function inspectorTaskArchive(id: string, queue: string): AxiosPromise {
  return request.post(`/etl/inspector/task/${id}/archive`, { queue: queue });
}

export function inspectorTaskRun(id: string, queue: string): AxiosPromise {
  return request.post(`/etl/inspector/task/${id}/run`, { queue: queue });
}

export function inspectorTaskCancelProcessing(id: string): AxiosPromise {
  return request.post(`/etl/inspector/task/${id}/cancel-processing`, null);
}

export function schedulerTaskCreate(data: SchedulerTaskIn): AxiosPromise {
  return request.post("/etl/scheduler/task/create", data);
}

export function schedulerTaskUpdate(data: SchedulerTaskIn): AxiosPromise {
  return request.post("/etl/scheduler/task/update", data);
}

export function schedulerTaskToggle(data: SchedulerTaskToggleIn): AxiosPromise {
  return request.post("/etl/scheduler/task/toggle", data);
}

export function schedulerTaskDelete(data: SchedulerTaskKeyIn): AxiosPromise {
  return request.post("/etl/scheduler/task/delete", data);
}

export function schedulerTaskRun(data: SchedulerTaskKeyIn): AxiosPromise {
  return request.post("/etl/scheduler/task/run", data);
}
