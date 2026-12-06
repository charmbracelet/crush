//go:build !nojs

package codemode

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testOptions() Options {
	return Options{Timeout: 5 * time.Second}
}

func TestExecuteLoneExpression(t *testing.T) {
	t.Parallel()

	exec, err := New(Catalog{}, testOptions()).Execute(context.Background(), "1 + 2")
	require.NoError(t, err)
	require.Equal(t, "3", exec.Output)
}

func TestExecuteMultiStatementReturn(t *testing.T) {
	t.Parallel()

	code := "const a = 2;\nreturn a * 3;"
	exec, err := New(Catalog{}, testOptions()).Execute(context.Background(), code)
	require.NoError(t, err)
	require.Equal(t, "6", exec.Output)
}

func TestExecuteTopLevelAwait(t *testing.T) {
	t.Parallel()

	exec, err := New(Catalog{}, testOptions()).Execute(context.Background(), "await 5")
	require.NoError(t, err)
	require.Equal(t, "5", exec.Output)
}

func TestExecuteToolCall(t *testing.T) {
	t.Parallel()

	var got map[string]any
	catalog := Catalog{
		Tools: []Tool{{
			Name: "echo",
			Run: func(_ context.Context, args map[string]any) (Result, error) {
				got = args
				return Result{Output: "ok"}, nil
			},
		}},
	}

	exec, err := New(catalog, testOptions()).Execute(
		context.Background(),
		`tools.echo({ msg: "hi" })`,
	)
	require.NoError(t, err)
	require.Equal(t, "ok", exec.Output)
	require.Equal(t, "hi", got["msg"])
	require.Len(t, exec.ToolCalls, 1)
	require.Equal(t, "echo", exec.ToolCalls[0].Name)
	require.Equal(t, "hi", exec.ToolCalls[0].Args["msg"])
	require.False(t, exec.ToolCalls[0].IsError)
}

func TestExecuteDashedToolName(t *testing.T) {
	t.Parallel()

	catalog := Catalog{
		Tools: []Tool{{
			Name: "do-thing",
			Run: func(context.Context, map[string]any) (Result, error) {
				return Result{Output: "done"}, nil
			},
		}},
	}

	exec, err := New(catalog, testOptions()).Execute(
		context.Background(),
		`tools["do-thing"]()`,
	)
	require.NoError(t, err)
	require.Equal(t, "done", exec.Output)
}

func TestExecuteNestedNamespace(t *testing.T) {
	t.Parallel()

	catalog := Catalog{
		Namespaces: []Namespace{{
			Name: "ns",
			Tools: []Tool{{
				Name: "double",
				Run: func(_ context.Context, args map[string]any) (Result, error) {
					return Result{Output: "8"}, nil
				},
			}},
		}},
	}

	exec, err := New(catalog, testOptions()).Execute(
		context.Background(),
		`tools.ns.double(4)`,
	)
	require.NoError(t, err)
	require.Equal(t, "8", exec.Output)
	require.Len(t, exec.ToolCalls, 1)
	require.Equal(t, "ns.double", exec.ToolCalls[0].Name)
}

func TestExecuteToolErrorCaught(t *testing.T) {
	t.Parallel()

	catalog := Catalog{
		Tools: []Tool{{
			Name: "fail",
			Run: func(context.Context, map[string]any) (Result, error) {
				return Result{Output: "boom", IsError: true}, nil
			},
		}},
	}

	code := `try { tools.fail() } catch (e) { return "caught:" + e.message }`
	exec, err := New(catalog, testOptions()).Execute(context.Background(), code)
	require.NoError(t, err)
	require.Equal(t, "caught:boom", exec.Output)
	require.Len(t, exec.ToolCalls, 1)
	require.True(t, exec.ToolCalls[0].IsError)
}

func TestExecuteToolGoErrorCaught(t *testing.T) {
	t.Parallel()

	catalog := Catalog{
		Tools: []Tool{{
			Name: "bad",
			Run: func(context.Context, map[string]any) (Result, error) {
				return Result{}, errors.New("kaput")
			},
		}},
	}

	code := `try { tools.bad() } catch (e) { return e.message }`
	exec, err := New(catalog, testOptions()).Execute(context.Background(), code)
	require.NoError(t, err)
	require.Equal(t, "kaput", exec.Output)
	require.True(t, exec.ToolCalls[0].IsError)
}

func TestExecuteConsolePrefixesOutput(t *testing.T) {
	t.Parallel()

	code := `console.log("hello", 42); console.warn("bye"); return "done";`
	exec, err := New(Catalog{}, testOptions()).Execute(context.Background(), code)
	require.NoError(t, err)
	require.Equal(t, "hello 42\nbye\ndone", exec.Output)
}

func TestExecuteFilesDeduplicated(t *testing.T) {
	t.Parallel()

	catalog := Catalog{
		Tools: []Tool{
			{
				Name: "one",
				Run: func(context.Context, map[string]any) (Result, error) {
					return Result{Output: "1", Files: []string{"a", "b"}}, nil
				},
			},
			{
				Name: "two",
				Run: func(context.Context, map[string]any) (Result, error) {
					return Result{Output: "2", Files: []string{"b", "c"}}, nil
				},
			},
		},
	}

	exec, err := New(catalog, testOptions()).Execute(
		context.Background(),
		`tools.one(); tools.two(); return "ok";`,
	)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b", "c"}, exec.Files)
}

func TestExecuteTimeoutInterrupts(t *testing.T) {
	t.Parallel()

	opts := Options{Timeout: 50 * time.Millisecond}
	start := time.Now()
	_, err := New(Catalog{}, opts).Execute(context.Background(), "while (true) {}")
	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 2*time.Second)
}

func TestExecuteOutputTruncation(t *testing.T) {
	t.Parallel()

	opts := Options{Timeout: 5 * time.Second, MaxOutput: 50}
	exec, err := New(Catalog{}, opts).Execute(
		context.Background(),
		`"x".repeat(2000)`,
	)
	require.NoError(t, err)
	require.Contains(t, exec.Output, "[output truncated]")
	require.Less(t, len(exec.Output), 200)
}
