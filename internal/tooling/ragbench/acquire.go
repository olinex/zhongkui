// 本文件负责外部 BEIR 数据集的获取：优先使用调用方指定的本地目录，其次使用本地缓存，
// 缓存缺失时从 BEIR 官方公开地址下载 zip 并解压到缓存目录。下载走带出网守卫的 HTTP 客户端，
// 解压拒绝绝对路径与目录穿越条目，落盘使用临时目录 + 原子改名。

package ragbench

import (
	// 标准库
	"archive/zip"
	"context"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/egress"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/ragquality"
)

const (
	// DefaultDataset 是未显式指定时使用的数据集名称。
	DefaultDataset = "scifact"
	// DefaultBaseURL 是 BEIR 官方公开数据集目录的基地址，实际下载地址为 <基地址>/<名称>.zip。
	DefaultBaseURL = "https://public.ukp.informatik.tu-darmstadt.de/thakur/BEIR/datasets"
	// cacheSubdir 是用户缓存目录下存放 BEIR 数据集的子目录。
	cacheSubdir = "zhongkui/beir"
	// corpusFile 是 BEIR 语料文件名。
	corpusFile = "corpus.jsonl"
	// queriesFile 是 BEIR 查询文件名。
	queriesFile = "queries.jsonl"
	// qrelsFile 是 BEIR 相关性标注文件名（相对数据集目录）。
	qrelsFile = "qrels/test.tsv"
)

// Source 标识数据集的实际来源。
type Source string

// 数据集来源取值。
const (
	// SourceLocal 来自调用方指定的本地目录。
	SourceLocal Source = "local"
	// SourceCache 来自本地缓存目录。
	SourceCache Source = "cache"
	// SourceDownload 本次运行刚从远端下载。
	SourceDownload Source = "download"
)

// AcquireOptions 是数据集获取选项。
type AcquireOptions struct {
	// Dataset BEIR 数据集名称（如 scifact）
	Dataset string
	// Dir 已下载的 BEIR 目录；非空时只读本地，不联网
	Dir string
	// CacheDir 缓存根目录；为空时取用户缓存目录下的 zhongkui/beir
	CacheDir string
	// BaseURL 下载基地址；为空时取 DefaultBaseURL
	BaseURL string
	// NoDownload 禁止联网下载，缓存缺失时直接报错
	NoDownload bool
}

// DatasetSource 描述数据集的实际来源与落地目录。
type DatasetSource struct {
	// Source 来源：local / cache / download
	Source Source
	// Dir 实际读取的 BEIR 目录
	Dir string
}

// DownloadProgress 是下载进度回调：done 为已下载字节数，total 为总字节数（未知时为 0）。
type DownloadProgress func(done, total int64)

// Acquire 获取并加载 BEIR 数据集：Dir 非空时只读本地；否则先查缓存目录，缓存缺失且在允许
// 下载时从 BaseURL 下载 zip 到缓存目录再加载。缓存目录按数据集名称隔离。
func Acquire(ctx context.Context, opts AcquireOptions, progress DownloadProgress) (ragquality.Dataset, DatasetSource, error) {
	if dir := strings.TrimSpace(opts.Dir); dir != "" {
		ds, err := ragquality.LoadBEIR(dir)
		if err != nil {
			return ragquality.Dataset{}, DatasetSource{}, errors.Wrapf(err, "ragbench: load local dataset %s", dir)
		}
		return ds, DatasetSource{Source: SourceLocal, Dir: dir}, nil
	}
	name := strings.TrimSpace(opts.Dataset)
	if name == "" {
		name = DefaultDataset
	}
	cacheDir, err := resolveCacheDir(opts.CacheDir)
	if err != nil {
		return ragquality.Dataset{}, DatasetSource{}, err
	}
	dir := filepath.Join(cacheDir, name)
	if beirReady(dir) {
		ds, loadErr := ragquality.LoadBEIR(dir)
		if loadErr != nil {
			return ragquality.Dataset{}, DatasetSource{}, errors.Wrapf(loadErr, "ragbench: load cached dataset %s", dir)
		}
		return ds, DatasetSource{Source: SourceCache, Dir: dir}, nil
	}
	if opts.NoDownload {
		return ragquality.Dataset{}, DatasetSource{}, errors.Newf(
			"ragbench: dataset %q is not cached at %s and downloading is disabled; pass --dir or drop --no-download", name, dir)
	}
	baseURL := strings.TrimSpace(opts.BaseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if err := downloadAndExtract(ctx, baseURL, name, dir, progress); err != nil {
		return ragquality.Dataset{}, DatasetSource{}, err
	}
	ds, err := ragquality.LoadBEIR(dir)
	if err != nil {
		return ragquality.Dataset{}, DatasetSource{}, errors.Wrapf(err, "ragbench: load downloaded dataset %s", dir)
	}
	return ds, DatasetSource{Source: SourceDownload, Dir: dir}, nil
}

// resolveCacheDir 返回缓存根目录：显式指定优先，否则取用户缓存目录下的 zhongkui/beir。
func resolveCacheDir(explicit string) (string, error) {
	if dir := strings.TrimSpace(explicit); dir != "" {
		return dir, nil
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return "", errors.Wrapf(err, "ragbench: resolve user cache directory")
	}
	return filepath.Join(root, filepath.FromSlash(cacheSubdir)), nil
}

// beirReady 报告目录是否已具备 BEIR 的三个必需文件。
func beirReady(dir string) bool {
	for _, name := range []string{corpusFile, queriesFile, filepath.FromSlash(qrelsFile)} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.IsDir() {
			return false
		}
	}
	return true
}

// downloadAndExtract 下载 <baseURL>/<dataset>.zip 并解压到 targetDir：先写入临时 zip 与临时
// 解压目录，校验必需文件后再原子改名，避免中途失败留下半成品缓存。
func downloadAndExtract(ctx context.Context, baseURL, dataset, targetDir string, progress DownloadProgress) error {
	parent := filepath.Dir(targetDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return errors.Wrapf(err, "ragbench: create cache directory %s", parent)
	}
	zipPath := targetDir + ".zip"
	if err := download(ctx, strings.TrimRight(baseURL, "/")+"/"+dataset+".zip", zipPath, progress); err != nil {
		return err
	}
	extractRoot, err := os.MkdirTemp(parent, dataset+"-extract-*")
	if err != nil {
		return errors.Wrapf(err, "ragbench: create temporary extract directory")
	}
	defer func() {
		_ = os.RemoveAll(extractRoot)
	}()
	if err := extractZip(zipPath, extractRoot, dataset); err != nil {
		return err
	}
	if !beirReady(extractRoot) {
		return errors.Newf("ragbench: downloaded archive for %q does not contain corpus.jsonl, queries.jsonl and qrels/test.tsv", dataset)
	}
	if err := os.RemoveAll(targetDir); err != nil {
		return errors.Wrapf(err, "ragbench: clear stale dataset directory %s", targetDir)
	}
	if err := os.Rename(extractRoot, targetDir); err != nil {
		return errors.Wrapf(err, "ragbench: move dataset into %s", targetDir)
	}
	if err := os.Remove(zipPath); err != nil {
		return errors.Wrapf(err, "ragbench: remove downloaded archive %s", zipPath)
	}
	return nil
}

// download 把 url 下载到 dst：使用带出网守卫的客户端，按块回调进度。
func download(ctx context.Context, url, dst string, progress DownloadProgress) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errors.Wrapf(err, "ragbench: build download request %s", url)
	}
	resp, err := egress.NewMetadataGuardedClient(0).Do(req)
	if err != nil {
		return errors.Wrapf(err, "ragbench: download %s", url)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return errors.Newf("ragbench: download %s: unexpected status %s", url, resp.Status)
	}
	file, err := os.Create(dst)
	if err != nil {
		return errors.Wrapf(err, "ragbench: create archive file %s", dst)
	}
	writer := &progressWriter{writer: file, total: resp.ContentLength, progress: progress}
	if _, err := io.Copy(writer, resp.Body); err != nil {
		_ = file.Close()
		return errors.Wrapf(err, "ragbench: write archive file %s", dst)
	}
	if err := file.Close(); err != nil {
		return errors.Wrapf(err, "ragbench: close archive file %s", dst)
	}
	return nil
}

// progressWriter 在写入的同时上报累计字节数。
type progressWriter struct {
	// writer 实际落盘的写入目标
	writer io.Writer
	// total 期望总字节数，未知时为 0
	total int64
	// progress 进度回调，可空
	progress DownloadProgress
	// done 已写入字节数
	done int64
}

// Write 写入数据并回调累计进度。
func (w *progressWriter) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	w.done += int64(n)
	if w.progress != nil {
		w.progress(w.done, w.total)
	}
	return n, err
}

// extractZip 把 zipPath 解压到 destRoot：拒绝绝对路径与目录穿越条目，剥离与数据集同名的
// 顶层目录，跳过目录项与 __MACOSX 元数据。
func extractZip(zipPath, destRoot, dataset string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return errors.Wrapf(err, "ragbench: open archive %s", zipPath)
	}
	defer func() {
		_ = reader.Close()
	}()
	for _, file := range reader.File {
		name := path.Clean(strings.TrimPrefix(file.Name, "./"))
		if name == "." || name == "" || strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return errors.Newf("ragbench: archive entry %q escapes the destination directory", file.Name)
		}
		if first, rest, found := strings.Cut(name, "/"); found && first == dataset {
			name = rest
		}
		if name == "" {
			continue
		}
		target := filepath.Join(destRoot, filepath.FromSlash(name))
		rel, relErr := filepath.Rel(destRoot, target)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return errors.Newf("ragbench: archive entry %q escapes the destination directory", file.Name)
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return errors.Wrapf(err, "ragbench: create directory %s", target)
			}
			continue
		}
		if err := extractZipFile(file, target); err != nil {
			return err
		}
	}
	return nil
}

// extractZipFile 解压单个文件（自动创建父目录）。
func extractZipFile(file *zip.File, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return errors.Wrapf(err, "ragbench: create directory for %s", target)
	}
	src, err := file.Open()
	if err != nil {
		return errors.Wrapf(err, "ragbench: open archive entry %s", file.Name)
	}
	defer func() {
		_ = src.Close()
	}()
	dst, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return errors.Wrapf(err, "ragbench: create file %s", target)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return errors.Wrapf(err, "ragbench: write file %s", target)
	}
	if err := dst.Close(); err != nil {
		return errors.Wrapf(err, "ragbench: close file %s", target)
	}
	return nil
}
