---
title: 命令行与配置项参考
version: 1.8.0
owner: 平台研发组
tags:
  - cli
  - config
---

# 命令行与配置项参考

本参考列出采集端与管理端共用的命令族、配置项键名与优先级规则，供部署与排障时查阅。命令统一以 zki 作为入口，所有子命令都支持 --help 与 --config 两个通用参数。

## 命令总览

| 命令 | 作用 | 常用参数 |
| --- | --- | --- |
| zki capture start | 启动采集进程 | --iface、--filter、--pcap |
| zki capture stop | 停止采集并落盘 | --grace |
| zki sync embeddings | 重算知识库与记忆的向量 | --tenant |
| zki sync docs | 同步叙述页到内置系统租户 | 无 |
| zki doctor | 检查端口占用与磁盘余量 | --verbose |

采集与同步命令都会先加载配置再执行；配置加载失败时进程以退出码 2 结束，不会进入业务逻辑。

## 采集命令参数

```bash
zki capture start --iface eth1 --filter "tcp or udp" --ring-size 4096
zki capture stop --grace 5
```

--iface 指定采集网口，可重复传入多个网口；--filter 使用与 libpcap 一致的过滤语法，含空格的表达式必须用引号包裹，否则会被 shell 拆分导致过滤失效。--ring-size 是环形缓冲的描述符数量，建议在万兆链路下不低于 4096。--grace 表示停止采集前等待在途报文落盘的秒数，默认值为 5 秒。

## 配置项与优先级

配置项的键名使用点号分层，与环境变量的对应关系是：环境变量把点号替换为下划线并统一大写，前缀固定为 ZKI。加载优先级从高到低依次为：命令行参数、环境变量、配置文件、出厂默认值。同一键在多个层级同时出现时，层级高的取值生效，进程启动日志会打印最终生效的键值对，便于排查配置漂移。

| 配置键 | 默认值 | 说明 |
| --- | --- | --- |
| capture.ringSize | 4096 | 环形缓冲描述符数量 |
| capture.workers | 2 | 单个采集网口的处理线程数 |
| capture.promiscuous | true | 是否开启混杂模式 |
| storage.pcapDir | /var/lib/zki/capture | pcap 落盘目录 |
| log.level | info | 日志级别，可选 debug、info、warn、error |

capture.workers 不建议超过 4：线程数超过物理队列数后，线程切换开销会抵消并行收益，表现为采集速率不再上升而 CPU 占用持续升高。storage.pcapDir 所在的文件系统需保留至少百分之二十的空闲空间，否则写满会导致采集进程主动降速并记录告警。

## 退出码

| 退出码 | 含义 | 处理建议 |
| --- | --- | --- |
| 0 | 正常结束 | 无需处理 |
| 2 | 配置加载失败 | 检查配置文件语法与必填项 |
| 3 | 采集网口不存在或权限不足 | 确认网口名与 CAP_NET_RAW 能力 |
| 4 | 磁盘余量不足 | 清理 pcap 目录或扩容 |
| 5 | 端口被占用 | 用 zki doctor 定位占用进程 |

退出码 3 最常见的原因是容器内缺少 CAP_NET_RAW 能力，或网口名与宿主机不一致；容器场景下请使用 host 网络模式并在编排文件中显式声明能力。退出码 5 通常由重复启动采集进程引起，zki doctor 会列出占用端口的进程号与启动时间。
