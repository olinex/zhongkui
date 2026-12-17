package decrypt

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// keylogTestRandomA 是测试使用的固定 client random。
var keylogTestRandomA = bytes.Repeat([]byte{0x11}, 32)

// keylogTestRandomB 是第二个 client random，用于验证索引隔离。
var keylogTestRandomB = bytes.Repeat([]byte{0x22}, 32)

// keylogTestSecretHex 生成可预测且长度合法的测试 secret 十六进制文本。
func keylogTestSecretHex(fill byte, length int) string {
	return hex.EncodeToString(bytes.Repeat([]byte{fill}, length))
}

// keylogTestLine 生成一条 CLIENT_RANDOM 测试行。
func keylogTestLine(random []byte, fill byte, length int) string {
	return "CLIENT_RANDOM " + hex.EncodeToString(random) + " " + keylogTestSecretHex(fill, length) + "\n"
}

func TestParseKeyLogSupportedLabelsAndSkipsBadLines(t *testing.T) {
	randomHex := hex.EncodeToString(keylogTestRandomA)
	masterHex := keylogTestSecretHex(0xA0, 48)
	clientHandshakeHex := keylogTestSecretHex(0xA1, 32)
	serverHandshakeHex := keylogTestSecretHex(0xA2, 32)
	clientAppHex := keylogTestSecretHex(0xA3, 32)
	serverAppHex := keylogTestSecretHex(0xA4, 32)

	input := strings.Join([]string{
		"",
		"   # 注释行",
		"CLIENT_RANDOM " + randomHex + " " + masterHex,
		"CLIENT_HANDSHAKE_TRAFFIC_SECRET    " + randomHex + "\t" + clientHandshakeHex,
		"SERVER_HANDSHAKE_TRAFFIC_SECRET " + randomHex + " " + serverHandshakeHex,
		"CLIENT_TRAFFIC_SECRET_0 " + randomHex + " " + clientAppHex,
		"SERVER_TRAFFIC_SECRET_0 " + randomHex + " " + serverAppHex,
		"EXPORTER_SECRET " + randomHex + " " + keylogTestSecretHex(0xA5, 32),
		"UNKNOWN_LABEL " + randomHex + " " + keylogTestSecretHex(0xA6, 32),
		"CLIENT_RANDOM " + randomHex + " not-hex",
		"CLIENT_RANDOM " + "00" + " " + masterHex,
		"CLIENT_RANDOM " + randomHex,
		"CLIENT_RANDOM " + randomHex + " " + masterHex + " extra",
		"CLIENT_TRAFFIC_SECRET_0 " + randomHex + " " + keylogTestSecretHex(0xA7, 32),
	}, "\r\n")

	kl, err := ParseKeyLog(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseKeyLog() error = %v", err)
	}
	if kl.SupportedLines() != 6 {
		t.Fatalf("SupportedLines() = %d, want 6", kl.SupportedLines())
	}
	if kl.BadLines() != 4 {
		t.Fatalf("BadLines() = %d, want 4", kl.BadLines())
	}
	if kl.Len() != 5 {
		t.Fatalf("Len() = %d, want 5 after duplicate label overwrite", kl.Len())
	}

	assertSecret := func(name string, got []byte, ok bool, wantFill byte) {
		t.Helper()
		if !ok {
			t.Fatalf("%s lookup missing", name)
		}
		if len(got) != 32 && name != "master" {
			t.Fatalf("%s secret length = %d, want 32", name, len(got))
		}
		if !bytes.Equal(got, bytes.Repeat([]byte{wantFill}, len(got))) {
			t.Fatalf("%s returned unexpected secret", name)
		}
	}

	master, ok := kl.masterSecret(keylogTestRandomA)
	if !ok || len(master) != 48 || master[0] != 0xA0 {
		t.Fatalf("masterSecret() ok=%v len=%d, want 48-byte secret", ok, len(master))
	}
	for label, wantFill := range map[string]byte{
		labelClientHandshakeTrafficSecret: 0xA1,
		labelServerHandshakeTrafficSecret: 0xA2,
		labelClientTrafficSecret0:         0xA7,
		labelServerTrafficSecret0:         0xA4,
	} {
		secret, found := kl.trafficSecret(keylogTestRandomA, label)
		assertSecret(label, secret, found, wantFill)
	}
	if _, found := kl.trafficSecret(keylogTestRandomA, "EXPORTER_SECRET"); found {
		t.Fatal("EXPORTER_SECRET must be ignored")
	}
	if _, found := kl.masterSecret(keylogTestRandomB); found {
		t.Fatal("secret must be isolated by client random")
	}
	if _, found := kl.masterSecret(keylogTestRandomA[:31]); found {
		t.Fatal("invalid client random length must not match")
	}

	master[0] ^= 0xFF
	again, _ := kl.masterSecret(keylogTestRandomA)
	if again[0] != 0xA0 {
		t.Fatal("masterSecret() must return a copy")
	}
}

func TestParseKeyLogDuplicateLastValueWins(t *testing.T) {
	randomHex := hex.EncodeToString(keylogTestRandomA)
	first := keylogTestSecretHex(0x10, 32)
	second := keylogTestSecretHex(0x20, 32)
	input := "CLIENT_HANDSHAKE_TRAFFIC_SECRET " + randomHex + " " + first + "\n" +
		"CLIENT_HANDSHAKE_TRAFFIC_SECRET " + randomHex + " " + second + "\n"

	kl, err := ParseKeyLog(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseKeyLog() error = %v", err)
	}
	got, ok := kl.trafficSecret(keylogTestRandomA, labelClientHandshakeTrafficSecret)
	if !ok || !bytes.Equal(got, bytes.Repeat([]byte{0x20}, 32)) {
		t.Fatal("duplicate label did not use the last value")
	}
}

func TestParseKeyLogEmptyAndNoSupportedEntries(t *testing.T) {
	for name, input := range map[string]string{
		"empty":             "",
		"blank and comment": "\n\r\n  # only comment\n",
		"unknown":           "EXPORTER_SECRET " + hex.EncodeToString(keylogTestRandomA) + " " + keylogTestSecretHex(1, 32) + "\n",
		"bad hex":           "CLIENT_RANDOM " + hex.EncodeToString(keylogTestRandomA) + " xyz\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseKeyLog(strings.NewReader(input))
			if !errors.Is(err, errNoKeyLogEntries) {
				t.Fatalf("ParseKeyLog() error = %v, want errNoKeyLogEntries", err)
			}
			if strings.Contains(err.Error(), keylogTestSecretHex(1, 32)) || strings.Contains(err.Error(), "xyz") {
				t.Fatal("parse error leaked key material or rejected line content")
			}
		})
	}
}

func TestLoadKeyLogMissingAndUnreadable(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.keys")
	if _, err := LoadKeyLog(missing); err == nil {
		t.Fatal("LoadKeyLog() missing file error = nil")
	}

	path := filepath.Join(dir, "empty.keys")
	if err := os.WriteFile(path, []byte("# empty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKeyLog(path); !errors.Is(err, errNoKeyLogEntries) {
		t.Fatalf("LoadKeyLog(empty) error = %v, want errNoKeyLogEntries", err)
	}
}

func TestKeyLogFileIncrementalAppendWithPartialLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	randomHex := hex.EncodeToString(keylogTestRandomA)
	firstLine := "CLIENT_RANDOM " + randomHex + " " + keylogTestSecretHex(0x31, 48) + "\n"
	if err := os.WriteFile(path, []byte(firstLine), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := NewKeyLogFile(path)
	first, err := loader.Load()
	if err != nil {
		t.Fatalf("initial Load() error = %v", err)
	}
	if first.Len() != 1 || loader.offset != int64(len(firstLine)) {
		t.Fatalf("initial index/offset = %d/%d, want 1/%d", first.Len(), loader.offset, len(firstLine))
	}

	secondLine := "CLIENT_HANDSHAKE_TRAFFIC_SECRET " + randomHex + " " + keylogTestSecretHex(0x32, 32) + "\n"
	partial := secondLine[:len(secondLine)-10]
	keylogTestAppendFile(t, path, partial)

	kl, err := loader.MergeIncremental()
	if err != nil {
		t.Fatalf("MergeIncremental(partial) error = %v", err)
	}
	if _, ok := kl.trafficSecret(keylogTestRandomA, labelClientHandshakeTrafficSecret); ok {
		t.Fatal("partial line must not be parsed before newline")
	}
	if loader.offset != int64(len(firstLine)) {
		t.Fatalf("complete offset = %d, want %d", loader.offset, len(firstLine))
	}
	if string(loader.pending) != partial {
		t.Fatalf("pending bytes = %q, want partial line", loader.pending)
	}

	keylogTestAppendFile(t, path, secondLine[len(partial):])
	kl, err = loader.MergeIncremental()
	if err != nil {
		t.Fatalf("MergeIncremental(complete) error = %v", err)
	}
	secret, ok := kl.trafficSecret(keylogTestRandomA, labelClientHandshakeTrafficSecret)
	if !ok || secret[0] != 0x32 {
		t.Fatal("completed partial line was not merged exactly once")
	}
	if kl.SupportedLines() != 2 || kl.BadLines() != 0 {
		t.Fatalf("lines = supported:%d bad:%d, want 2/0", kl.SupportedLines(), kl.BadLines())
	}

	// 无变化时重复调用不得重复计数或重复覆盖。
	kl, err = loader.Load()
	if err != nil {
		t.Fatalf("Load(unchanged) error = %v", err)
	}
	if kl.SupportedLines() != 2 {
		t.Fatalf("unchanged reload counted lines again: %d", kl.SupportedLines())
	}

	// 跨多次追加的半行也必须保留。
	thirdLine := "SERVER_TRAFFIC_SECRET_0 " + randomHex + " " + keylogTestSecretHex(0x33, 32) + "\n"
	for _, chunk := range []string{thirdLine[:12], thirdLine[12:40], thirdLine[40:]} {
		keylogTestAppendFile(t, path, chunk)
		if _, err := loader.MergeIncremental(); err != nil {
			t.Fatalf("chunked MergeIncremental() error = %v", err)
		}
	}
	if _, ok := kl.trafficSecret(keylogTestRandomA, labelServerTrafficSecret0); !ok {
		t.Fatal("chunked line missing after final newline")
	}
	if kl.SupportedLines() != 3 || kl.BadLines() != 0 {
		t.Fatalf("final lines = supported:%d bad:%d, want 3/0", kl.SupportedLines(), kl.BadLines())
	}
}

func TestKeyLogFileInitialPartialLineCanGrow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	line := "CLIENT_TRAFFIC_SECRET_0 " + hex.EncodeToString(keylogTestRandomA) + " " + keylogTestSecretHex(0x41, 32)
	if err := os.WriteFile(path, []byte(line[:30]), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFile(path)
	if _, err := loader.Load(); !errors.Is(err, errNoKeyLogEntries) {
		t.Fatalf("Load(short initial tail) error = %v, want no entries", err)
	}

	// 首次没有完整有效条目时加载失败；半行后续补齐并换行后，同一加载器全量恢复。
	keylogTestAppendFile(t, path, line[30:]+"\n")
	kl, err := loader.Load()
	if err != nil {
		t.Fatalf("Load(completed initial tail) error = %v", err)
	}
	if _, ok := kl.trafficSecret(keylogTestRandomA, labelClientTrafficSecret0); !ok {
		t.Fatal("completed initial tail was not parsed")
	}
	if kl.SupportedLines() != 1 {
		t.Fatalf("completed initial tail counted %d lines, want 1", kl.SupportedLines())
	}
}

func TestLoadKeyLogAcceptsFinalLineWithoutNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	line := "CLIENT_RANDOM " + hex.EncodeToString(keylogTestRandomA) + " " + keylogTestSecretHex(0x42, 48)
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	kl, err := LoadKeyLog(path)
	if err != nil {
		t.Fatalf("LoadKeyLog(EOF final line) error = %v", err)
	}
	if _, ok := kl.masterSecret(keylogTestRandomA); !ok {
		t.Fatal("one-shot parser did not accept EOF final line")
	}
}

func TestKeyLogFileReloadFailureKeepsPreviousIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	randomHex := hex.EncodeToString(keylogTestRandomA)
	line := "CLIENT_RANDOM " + randomHex + " " + keylogTestSecretHex(0x61, 48) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFile(path)
	old, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	kl, err := loader.MergeIncremental()
	if err == nil {
		t.Fatal("MergeIncremental(missing file) error = nil")
	}
	if kl != old {
		t.Fatal("failed reload did not return the previous valid index")
	}
	if _, ok := kl.masterSecret(keylogTestRandomA); !ok {
		t.Fatal("previous index lost after failed reload")
	}
}

func TestKeyLogFileIncrementalDuplicateOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	randomHex := hex.EncodeToString(keylogTestRandomA)
	first := "SERVER_TRAFFIC_SECRET_0 " + randomHex + " " + keylogTestSecretHex(0x71, 32) + "\n"
	if err := os.WriteFile(path, []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFile(path)
	if _, err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	second := "SERVER_TRAFFIC_SECRET_0 " + randomHex + " " + keylogTestSecretHex(0x72, 32) + "\n"
	keylogTestAppendFile(t, path, second)
	kl, err := loader.MergeIncremental()
	if err != nil {
		t.Fatal(err)
	}
	secret, ok := kl.trafficSecret(keylogTestRandomA, labelServerTrafficSecret0)
	if !ok || secret[0] != 0x72 {
		t.Fatal("incremental duplicate did not overwrite with last value")
	}
	if kl.SupportedLines() != 2 {
		t.Fatalf("SupportedLines() = %d, want 2", kl.SupportedLines())
	}
}

func TestKeyLogFileRecoversAfterEmptyTruncate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	randomHex := hex.EncodeToString(keylogTestRandomA)
	oldLine := "CLIENT_RANDOM " + randomHex + " " + keylogTestSecretHex(0x81, 48) + "\n"
	if err := os.WriteFile(path, []byte(oldLine), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFile(path)
	if _, err := loader.Load(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loader.MergeIncremental(); !errors.Is(err, errNoKeyLogEntries) {
		t.Fatalf("empty truncate error = %v, want errNoKeyLogEntries", err)
	}

	newRandomHex := hex.EncodeToString(keylogTestRandomB)
	newLine := "CLIENT_RANDOM " + newRandomHex + " " + keylogTestSecretHex(0x82, 48) + "\n"
	if err := os.WriteFile(path, []byte(newLine), 0o600); err != nil {
		t.Fatal(err)
	}
	kl, err := loader.MergeIncremental()
	if err != nil {
		t.Fatalf("MergeIncremental(recovered) error = %v", err)
	}
	// 轮转前加载的密钥用于仍在传输的连接，恢复后必须保留。
	if _, ok := kl.masterSecret(keylogTestRandomA); !ok {
		t.Fatal("old secret lost after empty truncate and rewrite")
	}
	if _, ok := kl.masterSecret(keylogTestRandomB); !ok {
		t.Fatal("new secret missing after recovery")
	}
	if kl.Len() != 2 || kl.SupportedLines() != 2 {
		t.Fatalf("index after recovery = len:%d lines:%d, want 2/2", kl.Len(), kl.SupportedLines())
	}
}

// TestKeyLogFileRotationKeepsHistory 验证 create 模式轮转（inode 变化）后新旧密钥同时可用。
func TestKeyLogFileRotationKeepsHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sslkeylog")
	oldLine := "CLIENT_RANDOM " + hex.EncodeToString(keylogTestRandomA) + " " + keylogTestSecretHex(0x83, 48) + "\n"
	if err := os.WriteFile(path, []byte(oldLine), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFile(path)
	if _, err := loader.Load(); err != nil {
		t.Fatal(err)
	}

	// 轮转：旧文件改名归档，原路径由写入侧创建新文件。
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	newLine := "CLIENT_RANDOM " + hex.EncodeToString(keylogTestRandomB) + " " + keylogTestSecretHex(0x84, 48) + "\n"
	if err := os.WriteFile(path, []byte(newLine), 0o600); err != nil {
		t.Fatal(err)
	}
	kl, err := loader.MergeIncremental()
	if err != nil {
		t.Fatalf("MergeIncremental(rotated) error = %v", err)
	}
	if _, ok := kl.masterSecret(keylogTestRandomA); !ok {
		t.Fatal("secret from rotated file was dropped")
	}
	if _, ok := kl.masterSecret(keylogTestRandomB); !ok {
		t.Fatal("secret from new file missing")
	}
	if kl.Len() != 2 || kl.SupportedLines() != 2 {
		t.Fatalf("index after rotation = len:%d lines:%d, want 2/2", kl.Len(), kl.SupportedLines())
	}
}

// TestKeyLogCapacityEvictsOldest 验证超过条目上限时按插入顺序淘汰最旧密钥。
func TestKeyLogCapacityEvictsOldest(t *testing.T) {
	kl := newKeyLog()
	kl.maxEntries = 2
	lines := map[byte]string{
		0x71: "CLIENT_RANDOM " + hex.EncodeToString(bytes.Repeat([]byte{0x71}, 32)) + " " + keylogTestSecretHex(0x91, 48) + "\n",
		0x72: "CLIENT_RANDOM " + hex.EncodeToString(bytes.Repeat([]byte{0x72}, 32)) + " " + keylogTestSecretHex(0x92, 48) + "\n",
		0x73: "CLIENT_RANDOM " + hex.EncodeToString(bytes.Repeat([]byte{0x73}, 32)) + " " + keylogTestSecretHex(0x93, 48) + "\n",
		0x74: "CLIENT_RANDOM " + hex.EncodeToString(bytes.Repeat([]byte{0x74}, 32)) + " " + keylogTestSecretHex(0x94, 48) + "\n",
	}
	randomOf := func(fill byte) []byte { return bytes.Repeat([]byte{fill}, 32) }
	for _, fill := range []byte{0x71, 0x72, 0x73} {
		kl.parseLine([]byte(lines[fill]))
	}
	if kl.Len() != 2 {
		t.Fatalf("Len() = %d, want 2 after capacity trim", kl.Len())
	}
	if _, ok := kl.masterSecret(randomOf(0x71)); ok {
		t.Fatal("oldest entry was not evicted")
	}
	if _, ok := kl.masterSecret(randomOf(0x72)); !ok {
		t.Fatal("second entry unexpectedly evicted")
	}

	// 覆盖已有条目不应改变淘汰顺序。
	kl.parseLine([]byte(lines[0x72]))
	if _, ok := kl.masterSecret(randomOf(0x72)); !ok {
		t.Fatal("overwritten entry was evicted early")
	}
	kl.parseLine([]byte(lines[0x74]))
	if _, ok := kl.masterSecret(randomOf(0x72)); ok {
		t.Fatal("oldest remaining entry was not evicted after new insert")
	}
	if _, ok := kl.masterSecret(randomOf(0x73)); !ok {
		t.Fatal("newer entry was evicted")
	}
	if _, ok := kl.masterSecret(randomOf(0x74)); !ok {
		t.Fatal("newest entry missing")
	}
}

// TestKeyLogFileTruncateKeepsLoadedSecrets 验证裁剪后已加载的密钥仍然保留。
func TestKeyLogFileTruncateKeepsLoadedSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	randomHex := hex.EncodeToString(keylogTestRandomA)
	first := "CLIENT_RANDOM " + randomHex + " " + keylogTestSecretHex(0x51, 48) + "\n"
	second := "SERVER_TRAFFIC_SECRET_0 " + randomHex + " " + keylogTestSecretHex(0x52, 32) + "\n"
	if err := os.WriteFile(path, []byte(first+second), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFile(path)
	if _, err := loader.Load(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}
	kl, err := loader.Reload()
	if err != nil {
		t.Fatalf("Reload(truncated) error = %v", err)
	}
	if _, ok := kl.trafficSecret(keylogTestRandomA, labelServerTrafficSecret0); !ok {
		t.Fatal("truncated-away secret missing: history must survive rotation")
	}
	if _, ok := kl.masterSecret(keylogTestRandomA); !ok {
		t.Fatal("master secret missing after truncate")
	}
	if kl.Len() != 2 || kl.SupportedLines() != 3 {
		t.Fatalf("index after truncate = len:%d lines:%d, want 2/3", kl.Len(), kl.SupportedLines())
	}
}

// keylogTestAppendFile 以追加方式写入测试 keylog。
func keylogTestAppendFile(t *testing.T, path, data string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(data); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestKeyLogFileFollowsRotatedArchive 验证 create 模式轮转后可从归档补读未读尾部密钥。
func TestKeyLogFileFollowsRotatedArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	randomC := bytes.Repeat([]byte{0x33}, 32)
	if err := os.WriteFile(path, []byte(keylogTestLine(keylogTestRandomA, 0x71, 48)), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFileWithArchive(path, KeyLogArchiveConfig{Glob: path + ".*"})
	if _, err := loader.Load(); err != nil {
		t.Fatal(err)
	}

	// 轮转前写入但尚未被读取的尾部密钥会随归档保留。
	keylogTestAppendFile(t, path, keylogTestLine(keylogTestRandomB, 0x72, 48))
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(keylogTestLine(randomC, 0x73, 48)), 0o600); err != nil {
		t.Fatal(err)
	}

	kl, err := loader.MergeIncremental()
	if err != nil {
		t.Fatalf("MergeIncremental(rotated) error = %v", err)
	}
	cases := []struct {
		name   string
		random []byte
	}{
		{"loaded-before-rotation", keylogTestRandomA},
		{"unread-tail-in-archive", keylogTestRandomB},
		{"current-file", randomC},
	}
	for _, tc := range cases {
		if _, ok := kl.masterSecret(tc.random); !ok {
			t.Fatalf("%s secret missing after rotation", tc.name)
		}
	}
	if kl.Len() != len(cases) {
		t.Fatalf("Len() = %d, want %d", kl.Len(), len(cases))
	}
	// 归档包含轮转前已加载的 A 行，重读会再计一次解析行数。
	if kl.SupportedLines() != len(cases)+1 {
		t.Fatalf("SupportedLines() = %d, want %d", kl.SupportedLines(), len(cases)+1)
	}
}

// TestKeyLogFileArchiveNotRepeated 验证同一归档不会被重复合并。
func TestKeyLogFileArchiveNotRepeated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	randomC := bytes.Repeat([]byte{0x34}, 32)
	if err := os.WriteFile(path, []byte(keylogTestLine(keylogTestRandomA, 0x74, 48)), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFileWithArchive(path, KeyLogArchiveConfig{Glob: path + ".*"})
	if _, err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	keylogTestAppendFile(t, path, keylogTestLine(keylogTestRandomB, 0x75, 48))
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(keylogTestLine(randomC, 0x76, 48)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loader.MergeIncremental(); err != nil {
		t.Fatalf("MergeIncremental(rotated) error = %v", err)
	}
	before := loader.keys.SupportedLines()

	// 再次触发归档跟随不得重复合并同一文件。
	loader.followArchives(time.Time{})
	if after := loader.keys.SupportedLines(); after != before {
		t.Fatalf("archive merged twice: supported lines %d -> %d", before, after)
	}
	if loader.keys.Len() != 3 {
		t.Fatalf("Len() = %d, want 3", loader.keys.Len())
	}
}

// TestReadKeyLogArchiveTruncatesToTail 验证超过上限时只读尾部并丢弃首个不完整行。
func TestReadKeyLogArchiveTruncatesToTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog.1")
	lineA := keylogTestLine(keylogTestRandomA, 0x77, 48)
	lineB := keylogTestLine(keylogTestRandomB, 0x78, 48)
	if err := os.WriteFile(path, []byte(lineA+lineB), 0o600); err != nil {
		t.Fatal(err)
	}

	data, err := readKeyLogArchive(path, int64(len(lineB)+10))
	if err != nil {
		t.Fatalf("readKeyLogArchive() error = %v", err)
	}
	parsed, _, _ := parseCompleteLines(data)
	if _, ok := parsed.masterSecret(keylogTestRandomA); ok {
		t.Fatal("partial leading line must be dropped")
	}
	if _, ok := parsed.masterSecret(keylogTestRandomB); !ok {
		t.Fatal("tail line missing after truncated read")
	}
}

// TestKeyLogFileArchiveDisabledByDefault 验证未配置通配符时不跟随归档。
func TestKeyLogFileArchiveDisabledByDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	randomC := bytes.Repeat([]byte{0x35}, 32)
	if err := os.WriteFile(path, []byte(keylogTestLine(keylogTestRandomA, 0x79, 48)), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFile(path)
	if _, err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	keylogTestAppendFile(t, path, keylogTestLine(keylogTestRandomB, 0x7A, 48))
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(keylogTestLine(randomC, 0x7B, 48)), 0o600); err != nil {
		t.Fatal(err)
	}

	kl, err := loader.MergeIncremental()
	if err != nil {
		t.Fatalf("MergeIncremental(rotated) error = %v", err)
	}
	if _, ok := kl.masterSecret(keylogTestRandomA); !ok {
		t.Fatal("secret loaded before rotation was lost")
	}
	if _, ok := kl.masterSecret(randomC); !ok {
		t.Fatal("secret from current file missing")
	}
	if _, ok := kl.masterSecret(keylogTestRandomB); ok {
		t.Fatal("archive must not be followed when glob is empty")
	}
}
func TestKeyLogFileAnchorDetectsCopyTruncateRegrow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	oldLine := "CLIENT_RANDOM " + hex.EncodeToString(keylogTestRandomA) + " " + keylogTestSecretHex(0x61, 48) + "\n"
	if err := os.WriteFile(path, []byte(oldLine), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFile(path)
	if _, err := loader.Load(); err != nil {
		t.Fatal(err)
	}

	randomHex := hex.EncodeToString(keylogTestRandomB)
	newContent := "CLIENT_RANDOM " + randomHex + " " + keylogTestSecretHex(0x62, 48) + "\n" +
		"SERVER_TRAFFIC_SECRET_0 " + randomHex + " " + keylogTestSecretHex(0x63, 32) + "\n"
	if len(newContent) <= len(oldLine) {
		t.Fatalf("test content must exceed previous size: %d <= %d", len(newContent), len(oldLine))
	}
	// 同一 inode 截断后写入更长内容，模拟 copytruncate 后快速重新增长。
	if err := os.WriteFile(path, []byte(newContent), 0o600); err != nil {
		t.Fatal(err)
	}

	kl, err := loader.MergeIncremental()
	if err != nil {
		t.Fatalf("MergeIncremental(copytruncate) error = %v", err)
	}
	if _, ok := kl.masterSecret(keylogTestRandomA); !ok {
		t.Fatal("secret loaded before rotation was lost")
	}
	if _, ok := kl.masterSecret(keylogTestRandomB); !ok {
		t.Fatal("new master secret before stale offset was not parsed")
	}
	if _, ok := kl.trafficSecret(keylogTestRandomB, labelServerTrafficSecret0); !ok {
		t.Fatal("new traffic secret was not parsed")
	}
	if loader.offset != int64(len(newContent)) || len(loader.pending) != 0 {
		t.Fatalf("loader state after copytruncate: offset=%d pending=%d, want %d/0", loader.offset, len(loader.pending), len(newContent))
	}
	if loader.anchorOffset+int64(len(loader.anchor)) != loader.readOffset {
		t.Fatalf("anchor invariant broken: %d+%d != %d", loader.anchorOffset, len(loader.anchor), loader.readOffset)
	}
}

// TestKeyLogFileAnchorResetsPendingAfterRewrite 验证改写后旧半行被丢弃，新内容从行首解析。
func TestKeyLogFileAnchorResetsPendingAfterRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	firstLine := "CLIENT_RANDOM " + hex.EncodeToString(keylogTestRandomA) + " " + keylogTestSecretHex(0x64, 48) + "\n"
	partial := "SERVER_TRAFFIC_SECRET_0 " + hex.EncodeToString(keylogTestRandomA) + " "
	if err := os.WriteFile(path, []byte(firstLine+partial), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := NewKeyLogFile(path)
	if _, err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	if string(loader.pending) != partial {
		t.Fatalf("initial pending = %q, want partial line", loader.pending)
	}

	randomHex := hex.EncodeToString(keylogTestRandomB)
	newContent := "CLIENT_RANDOM " + randomHex + " " + keylogTestSecretHex(0x65, 48) + "\n" +
		"SERVER_TRAFFIC_SECRET_0 " + randomHex + " " + keylogTestSecretHex(0x66, 32) + "\n"
	if err := os.WriteFile(path, []byte(newContent), 0o600); err != nil {
		t.Fatal(err)
	}
	kl, err := loader.MergeIncremental()
	if err != nil {
		t.Fatalf("MergeIncremental(rewrite) error = %v", err)
	}
	if len(loader.pending) != 0 || loader.offset != int64(len(newContent)) {
		t.Fatalf("pending/offset after rewrite = %d/%d, want 0/%d", len(loader.pending), loader.offset, len(newContent))
	}
	if _, ok := kl.masterSecret(keylogTestRandomB); !ok {
		t.Fatal("new master secret missing after rewrite")
	}
	if _, ok := kl.trafficSecret(keylogTestRandomB, labelServerTrafficSecret0); !ok {
		t.Fatal("new traffic secret missing after rewrite")
	}
}

// TestParseKeyLogClientEarlyTrafficSecret 验证 0-RTT 早期密钥标签被解析并可按 random 取回。
func TestParseKeyLogClientEarlyTrafficSecret(t *testing.T) {
	line := "CLIENT_EARLY_TRAFFIC_SECRET " + hex.EncodeToString(keylogTestRandomA) + " " +
		keylogTestSecretHex(0x42, 32) + "\n"
	kl, err := ParseKeyLog(strings.NewReader(line))
	if err != nil {
		t.Fatalf("ParseKeyLog() error = %v", err)
	}
	secret, ok := kl.trafficSecret(keylogTestRandomA, labelClientEarlyTrafficSecret)
	if !ok {
		t.Fatal("early traffic secret not found")
	}
	if len(secret) != 32 {
		t.Fatalf("early traffic secret length = %d, want 32", len(secret))
	}
}

// TestKeyLogFileAnchorShortRegionIsMismatch 验证锚点区间不足时判定为不匹配而不是读取错误。
func TestKeyLogFileAnchorShortRegionIsMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sslkeylog")
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = file.Close()
	}()

	loader := NewKeyLogFile(path)
	loader.anchor = bytes.Repeat([]byte{0xEE}, keylogAnchorBytes)
	loader.anchorOffset = 0
	matched, err := loader.anchorMatches(file)
	if err != nil {
		t.Fatalf("anchorMatches() error = %v", err)
	}
	if matched {
		t.Fatal("short anchor region must be treated as mismatch")
	}
}
