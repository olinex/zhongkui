package ragbench

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// writeBEIR 在 dir 下写入一套最小的 BEIR 数据集文件。
func writeBEIR(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "qrels"), 0o755); err != nil {
		t.Fatalf("create qrels dir: %v", err)
	}
	files := map[string]string{
		corpusFile:                    "{\"_id\":\"d1\",\"title\":\"t\",\"text\":\"hello world\"}\n",
		queriesFile:                   "{\"_id\":\"q1\",\"text\":\"hello\"}\n",
		filepath.FromSlash(qrelsFile): "query-id\tcorpus-id\tscore\nq1\td1\t1\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
}

// TestAcquireLocal 校验 --dir 模式只读本地目录。
func TestAcquireLocal(t *testing.T) {
	dir := t.TempDir()
	writeBEIR(t, dir)
	ds, source, err := Acquire(context.Background(), AcquireOptions{Dir: dir}, nil)
	if err != nil {
		t.Fatalf("Acquire() error = %v", err)
	}
	if source.Source != SourceLocal || source.Dir != dir {
		t.Fatalf("Acquire() source = %+v, want local %s", source, dir)
	}
	if len(ds.Documents) != 1 || len(ds.Queries) != 1 {
		t.Fatalf("Acquire() dataset = %d docs / %d queries", len(ds.Documents), len(ds.Queries))
	}
}

// TestAcquireMissingLocal 校验本地目录缺文件时报错。
func TestAcquireMissingLocal(t *testing.T) {
	if _, _, err := Acquire(context.Background(), AcquireOptions{Dir: t.TempDir()}, nil); err == nil {
		t.Fatal("Acquire() error = nil, want an error")
	}
}

// TestAcquireCache 校验缓存命中时不再下载。
func TestAcquireCache(t *testing.T) {
	cache := t.TempDir()
	writeBEIR(t, filepath.Join(cache, "smoke"))
	_, source, err := Acquire(context.Background(), AcquireOptions{Dataset: "smoke", CacheDir: cache}, nil)
	if err != nil {
		t.Fatalf("Acquire() error = %v", err)
	}
	if source.Source != SourceCache {
		t.Fatalf("Acquire() source = %q, want %q", source.Source, SourceCache)
	}
}

// TestAcquireNoDownload 校验禁用下载且缓存缺失时报错。
func TestAcquireNoDownload(t *testing.T) {
	_, _, err := Acquire(context.Background(), AcquireOptions{
		Dataset:    "absent",
		CacheDir:   t.TempDir(),
		NoDownload: true,
	}, nil)
	if err == nil {
		t.Fatal("Acquire() error = nil, want an error")
	}
}

// TestExtractZipStripsDatasetDir 校验解压会剥离数据集同名顶层目录并跳过 __MACOSX。
func TestExtractZipStripsDatasetDir(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "smoke.zip")
	buildZip(t, zipPath, map[string]string{
		"smoke/corpus.jsonl":   "{\"_id\":\"d1\",\"title\":\"t\",\"text\":\"hello\"}\n",
		"smoke/queries.jsonl":  "{\"_id\":\"q1\",\"text\":\"hello\"}\n",
		"smoke/qrels/test.tsv": "query-id\tcorpus-id\tscore\nq1\td1\t1\n",
		"__MACOSX/._junk":      "junk",
		"smoke/README.md":      "readme",
	})
	dest := t.TempDir()
	if err := extractZip(zipPath, dest, "smoke"); err != nil {
		t.Fatalf("extractZip() error = %v", err)
	}
	if !beirReady(dest) {
		t.Fatalf("extractZip() did not produce a ready BEIR directory at %s", dest)
	}
	if _, err := os.Stat(filepath.Join(dest, "__MACOSX")); !os.IsNotExist(err) {
		t.Fatalf("extractZip() should skip __MACOSX, stat error = %v", err)
	}
}

// TestExtractZipRejectsTraversal 校验目录穿越条目被拒绝。
func TestExtractZipRejectsTraversal(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "evil.zip")
	buildZip(t, zipPath, map[string]string{"../evil.txt": "boom"})
	if err := extractZip(zipPath, t.TempDir(), "evil"); err == nil {
		t.Fatal("extractZip() error = nil, want an error")
	}
}

// buildZip 在 path 生成包含给定条目的 zip 文件。
func buildZip(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	writer := zip.NewWriter(file)
	for name, content := range entries {
		entry, createErr := writer.Create(name)
		if createErr != nil {
			t.Fatalf("create zip entry %s: %v", name, createErr)
		}
		if _, writeErr := entry.Write([]byte(content)); writeErr != nil {
			t.Fatalf("write zip entry %s: %v", name, writeErr)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close zip file: %v", err)
	}
}
