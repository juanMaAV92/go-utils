package redis

import (
	"context"
	"errors"
	"fmt"
	"net"

	goredis "github.com/redis/go-redis/v9"
)

// once is a command that go-redis must not send again. By default it repeats those
// whose answer was lost, and then a counter is added twice.
type once struct{ goredis.Cmder }

func (once) NoRetry() bool { return true }

// onceScripter runs scripts that must not be sent again.
type onceScripter struct{ goredis.Scripter }

func (s onceScripter) run(ctx context.Context, name, script string, keys []string, args []any) *goredis.Cmd {
	full := make([]any, 0, 3+len(keys)+len(args))
	full = append(full, name, script, len(keys))
	for _, k := range keys {
		full = append(full, k)
	}
	cmd := goredis.NewCmd(ctx, append(full, args...)...)
	_ = s.Scripter.(*goredis.Client).Process(ctx, once{cmd})
	return cmd
}

func (s onceScripter) Eval(ctx context.Context, script string, keys []string, args ...any) *goredis.Cmd {
	return s.run(ctx, "eval", script, keys, args)
}

func (s onceScripter) EvalSha(ctx context.Context, hash string, keys []string, args ...any) *goredis.Cmd {
	return s.run(ctx, "evalsha", hash, keys, args)
}

// RunScript runs a Lua script by its hash, sending its text only the first time. If the
// answer is lost it does not run again: the error does not tell whether it ran. Each
// name in keys needs Key. The error has no keys nor values, and is not logged.
func (c *Cache) RunScript(ctx context.Context, s *goredis.Script, keys []string, args ...any) *goredis.Cmd {
	cmd := s.Run(ctx, onceScripter{c.client}, keys, args...)
	return safeCmd(ctx, cmd, maybeApplied(cmd.Err()))
}

// RunRepeatable is RunScript for a script that can run twice with the same result. It
// runs again if the answer is lost.
func (c *Cache) RunRepeatable(ctx context.Context, s *goredis.Script, keys []string, args ...any) *goredis.Cmd {
	cmd := s.Run(ctx, c.client, keys, args...)
	return safeCmd(ctx, cmd, cmd.Err())
}

func safeCmd(ctx context.Context, cmd *goredis.Cmd, err error) *goredis.Cmd {
	if err != nil && !errors.Is(err, goredis.Nil) {
		cmd.SetErr(translate(ctx, "script", err))
	}
	return cmd
}

// process sends a command that must not be repeated.
func (c *Cache) process(ctx context.Context, cmd goredis.Cmder) error {
	return maybeApplied(c.client.Process(ctx, once{cmd}))
}

// maybeApplied marks the errors that do not tell whether Redis ran the command.
func maybeApplied(err error) error {
	if err == nil || errors.Is(err, goredis.Nil) || errors.Is(err, goredis.ErrPoolTimeout) {
		return err
	}
	if _, answered := errors.AsType[goredis.Error](err); answered {
		return err
	}
	if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "dial" {
		return err
	}
	return &unknownResult{err}
}

type unknownResult struct{ cause error }

func (e *unknownResult) Error() string   { return fmt.Sprintf("%v (%v)", e.cause, ErrMaybeApplied) }
func (e *unknownResult) Unwrap() []error { return []error{e.cause, ErrMaybeApplied} }
