//go:build unix

package iac

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRunTimeoutStopsTheCommand(t *testing.T) {
	t.Setenv("TOWERCRANE_RUN_TIMEOUT", "200ms")
	s := &localSession{}
	start := time.Now()
	err := s.Run(context.Background(), Command{Binary: "sh", Args: []string{"-c", "sleep 30 & wait"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "TOWERCRANE_RUN_TIMEOUT") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the command was not stopped")
	}
}
