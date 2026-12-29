package capture

import (
	"context"
	"fmt"
	"testing"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// TestFatalErrorReason 验证致命错误经错误链包装后仍可识别，并保留分类。
func TestFatalErrorReason(t *testing.T) {
	err := newFatalError(FatalReasonHeartbeatTimeout, "interval %s too long", "5m")
	wrapped := fmt.Errorf("[watch]: %w", err)

	if !IsFatal(wrapped) {
		t.Fatal("IsFatal(wrapped) = false, want true")
	}
	var fatal *FatalError
	if !errors.As(wrapped, &fatal) {
		t.Fatal("errors.As did not find *FatalError in the chain")
	}
	if fatal.Reason != FatalReasonHeartbeatTimeout {
		t.Fatalf("Reason = %q, want %q", fatal.Reason, FatalReasonHeartbeatTimeout)
	}
	if got, want := err.Error(), "heartbeat_timeout: interval 5m too long"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	if IsFatal(errors.New("plain failure")) {
		t.Fatal("IsFatal(plain error) = true, want false")
	}
}

// TestRunWithRetryStopsOnFatal 验证致命错误不进入退避重试：只调用一次即上抛。
func TestRunWithRetryStopsOnFatal(t *testing.T) {
	attempts := 0
	client := &CaptureClient{}
	err := client.runWithRetry(context.Background(), 5, func(context.Context) error {
		attempts++
		return newFatalError(FatalReasonConfigVersion, "config version not match")
	})

	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
	if !IsFatal(err) {
		t.Fatalf("runWithRetry returned %v, want a fatal error", err)
	}
}

// TestRunWithRetryPropagatesPlainError 验证非致命错误不被标记为致命，仍走上抛路径。
func TestRunWithRetryPropagatesPlainError(t *testing.T) {
	client := &CaptureClient{}
	err := client.runWithRetry(context.Background(), 1, func(context.Context) error {
		return errors.New("stream closed")
	})

	if err == nil {
		t.Fatal("runWithRetry = nil, want error")
	}
	if IsFatal(err) {
		t.Fatalf("runWithRetry returned fatal error %v, want plain error", err)
	}
}
