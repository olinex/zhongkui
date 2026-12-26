// 本文件负责抓包基准的数据准备：下载 tcpreplay 采样流量（test / smallFlows / bigFlows）
// 并按需生成 fallback.pcap。已存在的文件不重复下载或生成，命令与
// zki benchmark capture --prepare 共用同一条实现。

package bench

import (
	// 标准库
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/egress"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// testPcapURL 是 tcpreplay 采样流量 test.pcap 的下载地址（141 包）。
	testPcapURL = "https://s3.amazonaws.com/tcpreplay-pcap-files/test.pcap"
	// smallFlowsPcapURL 是 tcpreplay 采样流量 smallFlows.pcap 的下载地址（约 14k 包）。
	smallFlowsPcapURL = "https://s3.amazonaws.com/tcpreplay-pcap-files/smallFlows.pcap"
	// bigFlowsPcapURL 是 tcpreplay 采样流量 bigFlows.pcap 的下载地址（约 790k 包）。
	bigFlowsPcapURL = "https://s3.amazonaws.com/tcpreplay-pcap-files/bigFlows.pcap"
	// fallbackPackets 是生成的 fallback.pcap 包数。
	fallbackPackets = 10000
)

// PrepareProgress 是准备进度回调：file 为文件名，done / total 为字节数（total 未知时为 0）。
type PrepareProgress func(file string, done, total int64)

// Prepare 准备基准流量：缺失的采样 pcap 从 tcpreplay 公开地址下载，缺失的 fallback.pcap
// 由 GenerateFallbackPcap 生成；已存在的文件跳过。任一失败立即返回错误。
func Prepare(ctx context.Context, dataDir string, progress PrepareProgress) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return errors.Wrapf(err, "bench: create data directory %s", dataDir)
	}
	downloads := []struct {
		name string
		url  string
	}{
		{name: "test.pcap", url: testPcapURL},
		{name: "smallFlows.pcap", url: smallFlowsPcapURL},
		{name: "bigFlows.pcap", url: bigFlowsPcapURL},
	}
	for _, item := range downloads {
		target := filepath.Join(dataDir, item.name)
		if fileReady(target) {
			continue
		}
		if err := downloadFile(ctx, item.url, target, item.name, progress); err != nil {
			return err
		}
	}
	fallback := filepath.Join(dataDir, "fallback.pcap")
	if fileReady(fallback) {
		return nil
	}
	if err := GenerateFallbackPcap(fallback, fallbackPackets); err != nil {
		return errors.Wrapf(err, "bench: generate %s", fallback)
	}
	return nil
}

// fileReady 报告文件是否存在且非空。
func fileReady(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

// downloadFile 下载 url 到 dst：写入临时文件后原子改名，按块回调进度。
func downloadFile(ctx context.Context, url, dst, name string, progress PrepareProgress) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errors.Wrapf(err, "bench: build download request %s", url)
	}
	resp, err := egress.NewMetadataGuardedClient(0).Do(req)
	if err != nil {
		return errors.Wrapf(err, "bench: download %s", url)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return errors.Newf("bench: download %s: unexpected status %s", url, resp.Status)
	}
	tmp := dst + ".tmp"
	file, err := os.Create(tmp)
	if err != nil {
		return errors.Wrapf(err, "bench: create temporary file %s", tmp)
	}
	writer := &prepareProgressWriter{writer: file, name: name, total: resp.ContentLength, progress: progress}
	if _, err := io.Copy(writer, resp.Body); err != nil {
		_ = file.Close()
		return errors.Wrapf(err, "bench: write %s", tmp)
	}
	if err := file.Close(); err != nil {
		return errors.Wrapf(err, "bench: close %s", tmp)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return errors.Wrapf(err, "bench: move %s into place", dst)
	}
	return nil
}

// prepareProgressWriter 在写入的同时上报累计字节数。
type prepareProgressWriter struct {
	// writer 实际落盘的写入目标
	writer io.Writer
	// name 当前文件名，供进度展示
	name string
	// total 期望总字节数，未知时为 0
	total int64
	// progress 进度回调，可空
	progress PrepareProgress
	// done 已写入字节数
	done int64
}

// Write 写入数据并回调累计进度。
func (w *prepareProgressWriter) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	w.done += int64(n)
	if w.progress != nil {
		w.progress(w.name, w.done, w.total)
	}
	return n, err
}
