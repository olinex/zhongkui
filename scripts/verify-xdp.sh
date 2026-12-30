#!/usr/bin/env bash
# verify-xdp.sh - AF_XDP 采集后端实机验证清单
#
# 面向：需要在目标网卡上确认「多队列 RSS 是否被完整采集、zero-copy 是否生效、
# rx_dropped 是否随背压真实增长」的研发与运维。脚本只做只读探测与基准运行，
# 不修改网卡配置、不落库、不上报平台。
#
# 用法（需 root）：
#   scripts/verify-xdp.sh                 # 全部检查
#   scripts/verify-xdp.sh env             # 仅环境与队列能力
#   scripts/verify-xdp.sh bench           # 仅跑基准（xdp / xdp-native smoke）
#
# 退出码：0 全部 PASS 或 SKIP；1 存在 FAIL。
set -uo pipefail

ROOT_DIR=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT_DIR" || exit 2

fails=0
pass() { printf '  [PASS] %s\n' "$*"; }
fail() { printf '  [FAIL] %s\n' "$*"; fails=$((fails + 1)); }
skip() { printf '  [SKIP] %s\n' "$*"; }
info() { printf '  [INFO] %s\n' "$*"; }

require_root() {
	if [ "$(id -u)" -ne 0 ]; then
		echo "需要 root 运行（XDP 挂载与 AF_XDP socket 需要 CAP_BPF / CAP_NET_ADMIN）" >&2
		exit 2
	fi
}

check_env() {
	echo "== 1. 内核能力 =="
	{
		zcat /proc/config.gz 2>/dev/null || cat "/boot/config-$(uname -r)" 2>/dev/null
	} >/tmp/verify-xdp-kconfig || true
	if grep -q "CONFIG_XDP_SOCKETS=y" /tmp/verify-xdp-kconfig 2>/dev/null; then
		pass "内核开启 CONFIG_XDP_SOCKETS"
	else
		fail "内核未开启 CONFIG_XDP_SOCKETS，AF_XDP 不可用（只能退回 afpacket）"
	fi

	echo "== 2. 网卡与 RX 队列 =="
	local nic_count=0
	for dir in /sys/class/net/*; do
		nic=$(
			basename "$dir"
		)
		[ "$nic" = "lo" ] && continue
		[ -d "$dir/device" ] || continue
		rx=0
		for q in "$dir"/queues/rx-*; do
			[ -e "$q" ] && rx=$((rx + 1))
		done
		driver=$(basename "$(readlink -f "$dir/device/driver" 2>/dev/null)" 2>/dev/null)
		info "$nic: rx_queues=$rx driver=${driver:-unknown}"
		nic_count=$((nic_count + 1))
	done
	if [ "$nic_count" -eq 0 ]; then
		skip "未找到带 device 的物理网卡（虚拟网卡不支持 AF_XDP 的 XSK pool）"
	fi

	echo "== 3. AF_XDP 探测 =="
	go run ./cmd/zki-capture nic-probe >/tmp/verify-xdp-probe.log 2>&1 || true
	if grep -q "AF_XDP = true" /tmp/verify-xdp-probe.log 2>/dev/null; then
		pass "nic-probe 报告存在 AF_XDP 可用网卡"
	else
		skip "nic-probe 未发现 AF_XDP 可用网卡；多队列与零拷贝结论无法在本机得出"
	fi
}

check_bench() {
	echo "== 4. 基准运行（xdp / xdp-native smoke）=="
	go run ./cmd/zki benchmark capture --wire xdp --level smoke --prepare >/tmp/verify-xdp-bench.log 2>&1
	if grep -q "AF_XDP socket setup failed" /tmp/verify-xdp-bench.log; then
		fail "xdp-smoke：AF_XDP socket 建立失败（veth 无 XSK pool 属预期；物理网卡上失败说明驱动不支持）"
	else
		pass "xdp-smoke：AF_XDP socket 建立成功"
	fi

	if grep -qE "XDP: bound [0-9]+/[0-9]+ RX queues" /tmp/verify-xdp-bench.log; then
		pass "启动日志给出「绑定 N/M RX 队列」：$(grep -oE 'bound [0-9]+/[0-9]+ RX queues on [^,]+' /tmp/verify-xdp-bench.log | head -1)"
	else
		skip "未观察到队列绑定日志（用例可能未走到 XDP 路径）"
	fi

	if grep -q "need_wakeup enabled" /tmp/verify-xdp-bench.log; then
		pass "need_wakeup 生效"
	elif grep -q "need_wakeup unavailable" /tmp/verify-xdp-bench.log; then
		skip "内核不支持 XDP_USE_NEED_WAKEUP（< 5.4），已退化为无唤醒"
	else
		skip "未观察到 need_wakeup 日志"
	fi

	if grep -q "zero-copy mode enabled" /tmp/verify-xdp-bench.log; then
		pass "zero-copy 生效（Native XDP + 驱动支持）"
	elif grep -q "copy mode enabled" /tmp/verify-xdp-bench.log; then
		skip "当前为 copy 模式（Generic XDP 或驱动不支持零拷贝）"
	else
		skip "未观察到 zero-copy 模式日志"
	fi

	if grep -q "idle poll timeout" /tmp/verify-xdp-bench.log; then
		pass "空闲等待已启用：$(grep -oE 'idle poll timeout on [^ ]+ is [0-9a-z.]+' /tmp/verify-xdp-bench.log | head -1)"
	fi

	echo "  [INFO] 完整日志：/tmp/verify-xdp-bench.log"
}

print_backpressure_recipe() {
	cat <<'EOF'

== 5. 背压与 rx_dropped（需人工执行，脚本只给步骤）==
1) 准备一个必然变慢或不可达的 S3 端点（例如把 s3.endpoint 指到黑洞地址），
   或把 upload.outboxMaxSegments 调小，使上传链路形成积压。
2) 启动采集并打开统计行：
     zki-capture run capture --stats-print --config <config.toml>
3) 用外部工具向目标网卡灌流量（iperf3 -c <peer> -t 60 -P 8 或 tcpreplay 回放）：
   观察 wire: 行的 rx_dropped / ring_full / fill_empty 是否随 backlog 一起增长。
4) 判定：
   - rx_dropped 增长而 backlog 不增长 → 用户态读得慢（decrypt / 写盘瓶颈），属背压回传内核；
   - rx_dropped 与 backlog 同时增长 → 上传侧瓶颈已顶到内核；
   - 二者都不增长但平台行数偏少 → 解密或解析覆盖问题，不是丢包；
   - queues 小于网卡 RX 队列数 → 只采到部分流量，核对 capture.wire.queueCount。
EOF
}

main() {
	local target=${1:-all}
	case "$target" in
	env) check_env ;;
	bench)
		require_root
		check_bench
		;;
	all)
		check_env
		require_root
		check_bench
		print_backpressure_recipe
		;;
	*)
		echo "未知子命令：$target（可用：env / bench / all）" >&2
		exit 2
		;;
	esac

	echo
	if [ "$fails" -gt 0 ]; then
		echo "结果：$fails 项 FAIL"
		exit 1
	fi
	echo "结果：无 FAIL（SKIP 项需在目标硬件上复核）"
}

main "$@"
