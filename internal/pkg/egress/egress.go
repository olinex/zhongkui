// Package egress 提供「服务端出网守卫」：约束由租户配置驱动的出网请求（当前为通知 Webhook），
// 避免租户借服务端之手发起 SSRF，访问环回、内网、链路本地（含云元数据 169.254.169.254）
// 等本不该被外部触达的地址。
//
// 守卫有两道：CheckURL 在发起请求前做整体校验；NewClient 返回的客户端在 Dial 阶段对实际要
// 拨号的地址再校验一次。后者不仅是重复保险——DNS 可以在两次解析之间返回不同结果（DNS
// 重绑定），只有「校验完直接用校验过的 IP 建连」才能保证连接不会落到内网。
//
// 超时等客户端参数由 Config 提供（见 config.go），缺省值内置、可经配置文件 [egress] 覆盖。
package egress

import (
	// 标准库
	"context"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// ErrAddressNotAllowed 表示目标地址属于禁止出网的类别（环回、私网、链路本地、未指定、组播、广播）。
// 以哨兵错误暴露，使上层能把「守卫拒绝」与「网络不可达」区分开，也避免调用方按错误字符串匹配。
var ErrAddressNotAllowed = errors.New("egress: target address is not allowed")

// addressNotAllowedError 具体地址的拒绝错误。
// 携带触发拒绝的 IP 便于用户修正配置，同时通过 Is 归一到 ErrAddressNotAllowed，
// 让调用方用 errors.Is 判定即可，不必解析文案。
type addressNotAllowedError struct {
	ip net.IP
}

// Error 实现 error。
func (e *addressNotAllowedError) Error() string {
	return "egress: target address " + e.ip.String() + " is not allowed"
}

// Is 使 errors.Is(err, ErrAddressNotAllowed) 成立。
func (e *addressNotAllowedError) Is(target error) bool {
	return target == ErrAddressNotAllowed
}

// allowLoopback 标记是否放行环回地址；默认关闭，只有测试可通过 AllowLoopbackForTest 打开。
var allowLoopback atomic.Bool

// AllowLoopbackForTest 放行环回地址，供测试访问本机（httptest）服务。
// 守卫默认一律拒绝环回地址；仓库内的端到端测试需要真实投递到本机端口，故保留这一进程内
// 显式开关。它会削弱守卫能力，因此只能出现在 _test.go 中，生产代码不得调用。
func AllowLoopbackForTest() {
	allowLoopback.Store(true)
}

// CheckMetadataAddress 校验目标 URL 不指向云元数据等链路本地地址。
//
// 与 CheckURL 的区别：这里只拦截链路本地（含 169.254.169.254）、未指定、组播与广播地址，
// 放行环回与私网。LLM 端点与 MCP 服务器通常就部署在 VPC / 集群内，若沿用 Webhook 的全私网
// 拒绝策略会把正常部署一并拦死；而元数据地址在任何部署形态下都不该被业务出网访问。
//
// 参数:
//   - ctx: 调用方上下文，用于约束 DNS 解析
//   - raw: 待校验的 URL
//
// 返回值:
//   - error: URL 非法、scheme 非 http/https 或解析结果命中元数据地址类别时返回错误
func CheckMetadataAddress(ctx context.Context, raw string) error {
	target, err := url.Parse(raw)
	if err != nil {
		return errors.New("egress: invalid url")
	}
	switch target.Scheme {
	case base.SchemeHTTP, base.SchemeHTTPS:
	default:
		return errors.Newf("egress: unsupported url scheme %q", target.Scheme)
	}
	host := target.Hostname()
	if host == "" {
		return errors.New("egress: url has no host")
	}
	ips, err := lookupIPs(ctx, host)
	if err != nil {
		return err
	}
	for _, ip := range ips {
		if restrictedMetadata(ip) {
			return &addressNotAllowedError{ip: ip}
		}
	}
	return nil
}

// MetadataGuardedDialContext 返回只拦截元数据地址的拨号函数：解析结果命中链路本地等类别即拒绝，
// 其余地址（含环回与私网）按校验过的 IP 建连，兼顾 VPC 内模型/工具服务器与 DNS 重绑定防护。
// 建连本身按地址族并行（见 dialResolvedIPs）：双栈域名在首选地址族不可达时不会逐个地址干等超时。
//
// 参数:
//   - dialer: 承载超时与保活参数的底层拨号器
func MetadataGuardedDialContext(dialer *net.Dialer) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, errors.Wrapf(err, "egress: invalid dial address %q", address)
		}
		ips, err := lookupIPs(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if restrictedMetadata(ip) {
				return nil, &addressNotAllowedError{ip: ip}
			}
		}
		conn, dialErr := dialResolvedIPs(ctx, dialer, network, port, ips)
		if dialErr != nil {
			return nil, errors.Wrapf(dialErr, "egress: dial %s", net.JoinHostPort(host, port))
		}
		return conn, nil
	}
}

// restrictedMetadata 判定地址是否属于「任何部署形态下都不应被业务访问」的类别。
func restrictedMetadata(ip net.IP) bool {
	switch {
	case ip == nil:
		return true
	case ip.IsLinkLocalUnicast():
		// 169.254/16（含云元数据 169.254.169.254）、fe80::/10
		return true
	case ip.IsUnspecified():
		return true
	case ip.IsMulticast():
		return true
	case ip.Equal(net.IPv4bcast):
		return true
	}
	return false
}

// NewMetadataGuardedClient 返回仅拦截元数据地址的 HTTP 客户端，供 LLM / MCP 等「允许访问
// VPC 内私网服务」的出网场景使用。timeout 为整请求超时（非正数表示不限制，适用于长连接流）。
//
// 与 NewClient 的差别只在地址策略：这里放行环回与私网，但仍拒绝链路本地（云元数据）等地址，
// 并在拨号阶段按校验过的 IP 建连，避免 DNS 重绑定把请求导向元数据端点。
//
// 参数:
//   - timeout: 整请求超时；非正数表示不施加整体超时
func NewMetadataGuardedClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{KeepAlive: 30 * time.Second}
	if timeout > 0 {
		dialer.Timeout = timeout
	}
	return &http.Client{
		Transport: &http.Transport{
			DialContext:         MetadataGuardedDialContext(dialer),
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 8,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
		},
		Timeout: timeout,
	}
}

// CheckURL 校验待出网的 URL 是否允许访问。
// 只允许 http/https 且必须带 host；host 解析出的地址中只要有一个落在禁止范围就拒绝，
// 防止对端用多条 A/AAAA 记录把内网地址混进公网地址里。
//
// 参数:
//   - ctx: 调用方上下文，用于约束域名解析（请求取消或超时时 DNS 查询随之结束），不能为 nil
//   - raw: 待校验的 URL
func CheckURL(ctx context.Context, raw string) error {
	target, err := url.Parse(raw)
	if err != nil {
		// 不回显解析细节：该错误会作为接口详情返回给调用方，无需携带库内部信息
		return errors.New("egress: invalid url")
	}
	// net/url 在解析阶段已把 scheme 统一为小写，此处无需再转换
	switch target.Scheme {
	case base.SchemeHTTP, base.SchemeHTTPS:
	default:
		return errors.Newf("egress: unsupported url scheme %q", target.Scheme)
	}
	host := target.Hostname()
	if host == "" {
		return errors.New("egress: url has no host")
	}
	ips, err := lookupIPs(ctx, host)
	if err != nil {
		return err
	}
	return checkIPs(ips)
}

// NewClient 依据配置返回带出网守卫的 HTTP 客户端。
// Transport 在拨号前对解析出的地址再做一次类别校验，并只按校验通过的 IP 建连：即使 DNS
// 在校验与拨号之间改口（DNS 重绑定），连接也无法建立。各超时取自 cfg，非正取值回落到
// 内置默认值（见 Config.withDefaults），避免误配把超时退化为无限等待。
//
// 参数:
//   - cfg: 出网客户端参数（来自配置文件 [egress] 段或 DefaultConfig）
//
// 返回:
//   - *http.Client: 已挂载守卫拨号器的客户端
func NewClient(cfg Config) *http.Client {
	cfg = cfg.withDefaults()
	dialer := &net.Dialer{
		Timeout:   cfg.DialTimeout,
		KeepAlive: cfg.KeepAlive,
	}
	return &http.Client{
		Transport: &http.Transport{
			DialContext:           guardedDialContext(dialer),
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       cfg.IdleConnTimeout,
			TLSHandshakeTimeout:   cfg.TLSHandshakeTimeout,
			ResponseHeaderTimeout: cfg.ResponseHeaderTimeout,
		},
		Timeout: cfg.RequestTimeout,
	}
}

// guardedDialContext 返回「先校验解析结果、再按校验过的 IP 建连」的拨号函数。
// 建连本身按地址族并行（见 dialResolvedIPs）：双栈域名在首选地址族不可达时不会逐个地址干等超时。
func guardedDialContext(dialer *net.Dialer) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, errors.Wrapf(err, "egress: invalid dial address %q", address)
		}
		ips, err := lookupIPs(ctx, host)
		if err != nil {
			return nil, err
		}
		if err := checkIPs(ips); err != nil {
			return nil, err
		}
		// 只拨校验过的 IP：若改为把 host 交给 dialer 重新解析，DNS 重绑定就能让连接绕过上面的校验
		conn, dialErr := dialResolvedIPs(ctx, dialer, network, port, ips)
		if dialErr != nil {
			return nil, errors.Wrapf(dialErr, "egress: dial %s", net.JoinHostPort(host, port))
		}
		return conn, nil
	}
}

// dualStackFallbackDelay 是双栈并行拨号的族间回退延迟：解析顺序给出的首选地址族先开拨，超过该
// 延迟仍无结果时并行开拨另一族，先连通者获胜。取值与 Go 内置拨号器的 RFC 8305 回退延迟一致。
// 逐个地址串行拨号时，首选族不可达（例如本机持有 IPv6 地址但没有 IPv6 出口）会让每次新建连接
// 都白等一整轮拨号超时，表现为请求长时间无响应后才突然成功。
const dualStackFallbackDelay = 300 * time.Millisecond

// dialResult 是一路地址族拨号的结果。
type dialResult struct {
	// conn 是成功建立的连接；失败时为 nil。
	conn net.Conn
	// err 是本次拨号的错误；成功时为 nil。
	err error
}

// dialResolvedIPs 在已校验的地址上建连：按地址族分组，首选族立即开拨、另一族在
// dualStackFallbackDelay 后并行开拨，同族内按解析顺序串行；返回首个成功的连接，落败一路随后
// 才建成的连接由后台协程关闭。两路全部失败时返回后一次的错误。
func dialResolvedIPs(ctx context.Context, dialer *net.Dialer, network, port string, ips []net.IP) (net.Conn, error) {
	primary, secondary := splitDialFamilies(ips)
	if len(secondary) == 0 {
		return dialIPSequence(ctx, dialer, network, port, primary)
	}

	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan dialResult, 2)
	go func() {
		conn, err := dialIPSequence(dctx, dialer, network, port, primary)
		results <- dialResult{conn: conn, err: err}
	}()
	go func() {
		select {
		case <-time.After(dualStackFallbackDelay):
		case <-dctx.Done():
			results <- dialResult{err: dctx.Err()}
			return
		}
		conn, err := dialIPSequence(dctx, dialer, network, port, secondary)
		results <- dialResult{conn: conn, err: err}
	}()

	first := <-results
	if first.err == nil {
		// 已有一路连通：取消落败一路，并让后台协程收尾关闭它可能建成的连接（避免连接泄漏）
		cancel()
		go closeLateDialResult(results)
		return first.conn, nil
	}
	second := <-results
	if second.err == nil {
		return second.conn, nil
	}
	return nil, second.err
}

// closeLateDialResult 接收并关闭被取消一路在取消生效前已建成的连接。
func closeLateDialResult(results <-chan dialResult) {
	if late := <-results; late.conn != nil {
		_ = late.conn.Close()
	}
}

// splitDialFamilies 按解析顺序把地址拆成首选族与另一族：首选族取首个地址所在的地址族。
func splitDialFamilies(ips []net.IP) (primary []net.IP, secondary []net.IP) {
	primaryV6 := ips[0].To4() == nil
	for _, ip := range ips {
		if (ip.To4() == nil) == primaryV6 {
			primary = append(primary, ip)
			continue
		}
		secondary = append(secondary, ip)
	}
	return primary, secondary
}

// dialIPSequence 按给定顺序串行拨同一族的地址，返回首个成功的连接；全部失败时返回最后一次错误。
func dialIPSequence(ctx context.Context, dialer *net.Dialer, network, port string, ips []net.IP) (net.Conn, error) {
	var lastErr error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("egress: no address to dial")
	}
	return nil, lastErr
}

// lookupIPs 解析 host 的全部地址；host 本身是 IP 字面量时直接使用，不再走 DNS。
// ctx 由调用方传入（HTTP 请求或拨号上下文），使 DNS 查询随请求取消/超时一起结束，
// 而不是在包内自建一个脱离调用链的 Background 上下文。
func lookupIPs(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, errors.Wrapf(err, "egress: resolve host %q", host)
	}
	if len(addrs) == 0 {
		return nil, errors.Newf("egress: host %q resolved to no address", host)
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		ips = append(ips, addr.IP)
	}
	return ips, nil
}

// checkIPs 对一组地址逐一判定，任一命中禁止范围即拒绝。
func checkIPs(ips []net.IP) error {
	for _, ip := range ips {
		if restricted(ip) {
			return &addressNotAllowedError{ip: ip}
		}
	}
	return nil
}

// restricted 判定单个 IP 是否属于禁止出网访问的类别。
// CheckURL 与 NewClient 的拨号守卫共用这一判定，避免两处规则各写一套而漂移出绕过路径。
func restricted(ip net.IP) bool {
	switch {
	case ip == nil:
		return true
	case ip.IsLoopback():
		// 环回只对测试放行（见 AllowLoopbackForTest），生产恒为拒绝
		return !allowLoopback.Load()
	case ip.IsPrivate():
		// 10/8、172.16/12、192.168/16、fc00::/7
		return true
	case ip.IsLinkLocalUnicast():
		// 169.254/16（含云元数据 169.254.169.254）、fe80::/10
		return true
	case ip.IsUnspecified():
		// 0.0.0.0、::——交给内核选地址可能落到本机
		return true
	case ip.IsMulticast():
		return true
	case ip.Equal(net.IPv4bcast):
		// 255.255.255.255 是 IPv4 广播地址，不属于上面的任何类别
		return true
	}
	return false
}
