package dx_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yowainwright/diu/internal/dx"
)

func TestRunRequiresDeadline(t *testing.T) {
	runner := dx.NewRunner(strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	err := runner.Run(context.Background(), "true")
	if !errors.Is(err, dx.ErrDeadlineRequired) {
		t.Fatalf("Run error = %v, want ErrDeadlineRequired", err)
	}
}

func TestRunRejectsEmptyCommandName(t *testing.T) {
	runner := dx.NewRunner(nil, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	err := runner.Run(ctx, "   ")
	rejectedEmptyName := err != nil && strings.Contains(err.Error(), "cannot be empty")
	if !rejectedEmptyName {
		t.Fatalf("Run error = %v", err)
	}
}

func TestRunReturnsPreexistingContextError(t *testing.T) {
	runner := dx.NewRunner(nil, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	cancel()

	err := runner.Run(ctx, "true")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}
}

func TestRunStopsCommandAtDeadline(t *testing.T) {
	runner := dx.NewRunner(nil, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	err := runner.Run(ctx, "sleep", "1")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run error = %v, want deadline exceeded", err)
	}
	if _, ok := dx.ExitCode(err); ok {
		t.Fatalf("deadline error reported as command exit: %v", err)
	}
}

func TestRunExecutesArgvWithoutShell(t *testing.T) {
	var stdout bytes.Buffer
	runner := dx.NewRunner(strings.NewReader(""), &stdout, &bytes.Buffer{})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if err := runner.Run(ctx, "printf", "%s", "; echo injected"); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if stdout.String() != "; echo injected" {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRunPreservesExitCode(t *testing.T) {
	runner := dx.NewRunner(strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	err := runner.Run(ctx, "false")
	code, ok := dx.ExitCode(err)
	gotExitCode := ok && code == 1
	if !gotExitCode {
		t.Fatalf("ExitCode = %d, %v for %v", code, ok, err)
	}
}

func TestRunReportsCommandStartFailure(t *testing.T) {
	runner := dx.NewRunner(nil, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	name := filepath.Join(t.TempDir(), "missing")

	err := runner.Run(ctx, name)
	commandErr := assertCommandStartFailure(t, err)
	assertCommandStartError(t, commandErr, name)
	assertCommandStartExitCode(t, err)
}

func assertCommandStartFailure(t *testing.T, err error) *dx.CommandError {
	t.Helper()

	var commandErr *dx.CommandError
	if !errors.As(err, &commandErr) {
		t.Fatalf("Run error = %T, want CommandError", err)
	}
	return commandErr
}

func assertCommandStartError(t *testing.T, commandErr *dx.CommandError, name string) {
	t.Helper()

	if commandErr.Code != -1 {
		t.Fatalf("CommandError = %#v", commandErr)
	}
	if !strings.Contains(commandErr.Error(), name) {
		t.Fatalf("CommandError = %#v", commandErr)
	}
}

func assertCommandStartExitCode(t *testing.T, err error) {
	t.Helper()

	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Run error does not expose os.ErrNotExist: %v", err)
	}
	code, ok := dx.ExitCode(err)
	gotExitCode := ok && code == -1
	if !gotExitCode {
		t.Fatalf("ExitCode = %d, %v", code, ok)
	}
}

func TestRunnerScopedEnvironment(t *testing.T) {
	t.Setenv("DIU_SCOPE", "parent")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	var output bytes.Buffer
	runner := dx.NewRunner(nil, &output, nil)
	if err := runner.RunWithEnv(ctx, []string{"DIU_SCOPE=child"}, "sh", "-c", `printf %s "$DIU_SCOPE"`); err != nil {
		t.Fatal(err)
	}
	if err := runner.Run(ctx, "sh", "-c", `printf %s "$DIU_SCOPE"`); err != nil {
		t.Fatal(err)
	}
	if output.String() != "childparent" {
		t.Fatal(output.String())
	}
}
