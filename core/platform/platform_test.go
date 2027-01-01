package platform

import (
	"errors"
	"fmt"
	"syscall"
	"testing"
)

func TestIsSOmarkPermissionError(t *testing.T) {
	if !IsSOmarkPermissionError(syscall.EPERM) {
		t.Errorf("EPERM should be treated as degradable SO_MARK permission error")
	}
	if !IsSOmarkPermissionError(syscall.EACCES) {
		t.Errorf("EACCES should be treated as degradable SO_MARK permission error")
	}
	if !IsSOmarkPermissionError(fmt.Errorf("setsockopt: %w", syscall.EPERM)) {
		t.Errorf("wrapped EPERM should be recognized")
	}
	if IsSOmarkPermissionError(errors.New("other error")) || IsSOmarkPermissionError(nil) {
		t.Errorf("unrelated errors must not be ignored")
	}
}
