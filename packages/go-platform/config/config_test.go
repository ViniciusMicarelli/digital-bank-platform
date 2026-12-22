package config_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/config"
)

func TestString(t *testing.T) {
	const key = "DBP_TEST_STRING"
	t.Setenv(key, "configured")
	if got := config.String(key, "fallback"); got != "configured" {
		t.Fatalf("String = %q", got)
	}
	t.Setenv(key, "")
	if got := config.String(key, "fallback"); got != "fallback" {
		t.Fatalf("empty String = %q", got)
	}
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	if got := config.String(key, "fallback"); got != "fallback" {
		t.Fatalf("absent String = %q", got)
	}
}

func TestDuration(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"5s", 5 * time.Second}, {"1m", time.Minute}, {"abc", 9 * time.Second}, {"", 9 * time.Second},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("DBP_TEST_DURATION", tc.value)
			if got := config.Duration("DBP_TEST_DURATION", 9*time.Second); got != tc.want {
				t.Fatalf("Duration = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInt(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{
		{"42", 42}, {"x", 7}, {"1.5", 7}, {"", 7},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("DBP_TEST_INT", tc.value)
			if got := config.Int("DBP_TEST_INT", 7); got != tc.want {
				t.Fatalf("Int = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLogger(t *testing.T) {
	for _, tc := range []struct {
		level string
		debug bool
	}{{"debug", true}, {"invalid-level", false}} {
		t.Run(tc.level, func(t *testing.T) {
			t.Setenv("LOG_LEVEL", tc.level)
			output, err := os.Create(filepath.Join(t.TempDir(), "logger.json"))
			if err != nil {
				t.Fatal(err)
			}
			// Logger writes to os.Stdout, read at call time and not injectable
			// without changing production code. Register the restore before the
			// swap so it runs even on failure; this test must not use t.Parallel.
			original := os.Stdout
			t.Cleanup(func() { os.Stdout = original; output.Close() })
			os.Stdout = output
			logger := config.Logger("config-test")
			ctx := context.Background()
			if got := logger.Enabled(ctx, slog.LevelDebug); got != tc.debug {
				t.Fatalf("Debug enabled = %v", got)
			}
			if !logger.Enabled(ctx, slog.LevelInfo) {
				t.Fatal("Info disabled")
			}
			logger.Info("test message")
			data, err := os.ReadFile(output.Name())
			if err != nil {
				t.Fatal(err)
			}
			var record map[string]any
			if err := json.Unmarshal(data, &record); err != nil {
				t.Fatalf("invalid JSON: %v", err)
			}
			if record["service"] != "config-test" || record["level"] != "INFO" || record["msg"] != "test message" {
				t.Fatalf("unexpected record: %v", record)
			}
		})
	}
}
