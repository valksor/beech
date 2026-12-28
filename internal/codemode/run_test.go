package codemode_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/codemode"
	"github.com/valksor/beech/internal/launch"
)

// The test binary is also the worker.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == codemode.WorkerCommand {
		if err := codemode.RunWorker(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// echo answers each call with its name and arguments.
func echo(_ context.Context, name string, args []jsontext.Value) (any, error) {
	return map[string]any{"name": name, "args": args}, nil
}

// run runs a program in a real worker process, and expects that no process of it stays.
func run(t *testing.T, code string, limits codemode.Limits, handle codemode.Handler) (codemode.Outcome, error) {
	t.Helper()
	worker, err := launch.StartWorker(catalog.View{}, codemode.WorkerCommand)
	if err != nil {
		t.Fatal(err)
	}
	seen := &watched{Worker: worker}
	outcome, err := codemode.Run(context.Background(), seen, code, limits, handle)
	if seen.stops != 1 {
		t.Errorf("the worker was stopped %d times", seen.stops)
	}
	return outcome, err
}

type watched struct {
	codemode.Worker
	stops int
}

func (w *watched) Stop() (string, error) {
	w.stops++
	return w.Worker.Stop()
}

func result(t *testing.T, code string, limits codemode.Limits) string {
	t.Helper()
	outcome, err := run(t, code, limits, echo)
	if err != nil || outcome.Failure != nil {
		t.Fatalf("%s: %v %+v", code, err, outcome.Failure)
	}
	return string(outcome.Result)
}

func passed(t *testing.T, code string, limits codemode.Limits, which string) {
	t.Helper()
	outcome, err := run(t, code, limits, echo)
	var limit *codemode.LimitError
	if !errors.As(err, &limit) || !strings.Contains(limit.Text, which) {
		t.Errorf("%s: want the %s, got %v %+v", code, which, err, outcome)
	}
}

func TestTheFunctionsOfAProgram(t *testing.T) {
	limits := codemode.Defaults()
	for code, want := range map[string]string{
		`return await search({query: "bed"})`:         `{"args":[{"query":"bed"}],"name":"search"}`,
		`return await load({name: "a:b"})`:            `{"args":[{"name":"a:b"}],"name":"load"}`,
		`return await call("s__t", {n: 1})`:           `{"args":["s__t",{"n":1}],"name":"call"}`,
		`return (await call("s__t")).args`:            `["s__t"]`,
		`await sleep(5); return "slept"`:              `"slept"`,
		`const {a, b} = {a: 1, b: 2}; return a + b`:   `3`,
		`return "bed-12".match(/(?<row>\d+)/).groups`: `{"row":"12"}`,
		`return JSON.parse('[1]')`:                    `[1]`,
		// The program cannot break what Beech uses to talk to it.
		`JSON.stringify = () => "no"; JSON.parse = null; return (await call("x")).name`: `no`,
	} {
		if want == "no" {
			want = `"call"`
		}
		if got := result(t, code, limits); got != want {
			t.Errorf("%s gave %s, not %s", code, got, want)
		}
	}
}

func TestAFailedCallHasItsLine(t *testing.T) {
	outcome, err := run(t, "const a = 1\n\nawait call(\"x\")", codemode.Defaults(),
		func(context.Context, string, []jsontext.Value) (any, error) { return nil, errors.New("no beds") })
	if err != nil || outcome.Failure == nil || outcome.Failure.Line != 3 || outcome.Failure.Message != "Error: no beds" {
		t.Fatalf("%v %+v", err, outcome.Failure)
	}
}

func TestTheTimeLimit(t *testing.T) {
	short := codemode.Defaults()
	short.Time = time.Second
	for _, code := range []string{
		`for (;;) {}`,
		// The engine cannot interrupt this one, so only the end of the process does.
		`return /^(a+)+$/.test("a".repeat(40) + "!")`,
		`await new Promise(() => {})`,
		`await sleep(1e12)`,
		`for (;;) await sleep(0)`,
	} {
		passed(t, code, short, "time limit")
	}
	result(t, `await sleep(20); return /^(a+)+$/.test("aaaa")`, codemode.Defaults())
}

func TestTheMemoryLimit(t *testing.T) {
	// There the runtime of Go meets the limit of the system in another way, and says nothing about memory.
	if info, ok := debug.ReadBuildInfo(); runtime.GOOS == "linux" && ok &&
		slices.Contains(info.Settings, debug.BuildSetting{Key: "-race", Value: "true"}) {
		t.Skip("on Linux, the memory limit is tested without -race")
	}
	limits := codemode.Defaults()
	for _, code := range []string{
		`const texts = []; for (;;) texts.push("x".repeat(64 << 20) + texts.length)`,
		`const all = []; for (;;) all.push({n: all.length, list: [1, 2, 3]})`,
		`return "x".repeat(2 ** 31).length`,
	} {
		passed(t, code, limits, "memory limit")
	}
	result(t, `return "x".repeat(8 << 20).length`, limits)
	result(t, `const all = []; for (let i = 0; i < 20000; i++) all.push({i}); return all.length`, limits)
}

func TestTheOutputLimit(t *testing.T) {
	limits := codemode.Defaults()
	for _, code := range []string{
		`console.log("x".repeat(100 << 10))`,
		`for (;;) console.log("x")`,
		`const big = "x".repeat(60 << 10); console.log(big, big)`,
		`return "x".repeat(100 << 10)`,
		`text("x".repeat(60 << 10)); return "x".repeat(60 << 10)`,
		`console.log("x".repeat(60 << 10)); throw new Error("x".repeat(4000) + "x".repeat(50 << 10))`,
		`[1, 2].sort(() => { for (;;) console.log("x") })`,
	} {
		if strings.Contains(code, "throw new Error") {
			// A long message is cut, so it stays under the limit.
			outcome, err := run(t, code, limits, echo)
			if err != nil || outcome.Failure == nil || len(outcome.Failure.Message) > 4<<10 {
				t.Errorf("%v", err)
			}
			continue
		}
		passed(t, code, limits, "output limit")
	}
	result(t, `console.log("x".repeat((100 << 10) - 1))`, limits)
	result(t, `return "x".repeat((100 << 10) - 2)`, limits)
}

func TestTheNumberOfCalls(t *testing.T) {
	limits := codemode.Defaults()
	const calls = `const all = []; for (let i = 0; i < %d; i++) all.push(call("x")); await Promise.all(all); return all.length`
	if got := result(t, fmt.Sprintf(calls, 100), limits); got != "100" {
		t.Error(got)
	}
	passed(t, fmt.Sprintf(calls, 101), limits, "more than 100 inner calls")
}

func TestCallsAtTheSameTime(t *testing.T) {
	arrived, release := make(chan struct{}, 20), make(chan struct{})
	go func() {
		for range 8 {
			<-arrived
		}
		select {
		case <-arrived:
			t.Error("a ninth call ran at the same time")
		case <-time.After(100 * time.Millisecond):
		}
		close(release)
	}()
	outcome, err := run(t, `const all = []; for (let i = 0; i < 20; i++) all.push(call("x")); return (await Promise.all(all)).length`,
		codemode.Defaults(), func(ctx context.Context, _ string, _ []jsontext.Value) (any, error) {
			arrived <- struct{}{}
			select {
			case <-release:
				return 1, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	if err != nil || string(outcome.Result) != "20" {
		t.Fatalf("%v %s", err, outcome.Result)
	}
}

// stopped tells a test that the program has ended and its worker is stopped.
type stopped struct {
	codemode.Worker
	at chan struct{}
}

func (s *stopped) Stop() (string, error) {
	close(s.at)
	return s.Worker.Stop()
}

// returned runs a program and gives each call a channel that closes after the program has returned.
func returned(
	ctx context.Context, t *testing.T, code string, limits codemode.Limits,
	handle func(ctx context.Context, after <-chan struct{}) (any, error),
) (codemode.Outcome, error) {
	t.Helper()
	worker, err := launch.StartWorker(catalog.View{}, codemode.WorkerCommand)
	if err != nil {
		t.Fatal(err)
	}
	seen := &stopped{Worker: worker, at: make(chan struct{})}
	return codemode.Run(ctx, seen, code, limits,
		func(ctx context.Context, _ string, _ []jsontext.Value) (any, error) { return handle(ctx, seen.at) })
}

func TestACallThatStartedEndsBeforeTheResult(t *testing.T) {
	var finished atomic.Bool
	outcome, err := returned(context.Background(), t, `call("x"); return 1`, codemode.Defaults(),
		func(ctx context.Context, after <-chan struct{}) (any, error) {
			<-after
			// A cancel would come at once, so a short wait sees it.
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
			finished.Store(true)
			return 1, nil
		})
	if err != nil || string(outcome.Result) != "1" || !finished.Load() {
		t.Errorf("%v %s, the call ended: %v", err, outcome.Result, finished.Load())
	}
}

func TestACallThatWaitsDoesNotStartAfterTheProgram(t *testing.T) {
	limits := codemode.Defaults()
	limits.Parallel = 1
	var started atomic.Int32
	outcome, err := returned(context.Background(), t, `call("x"); call("y"); return 1`, limits,
		func(_ context.Context, after <-chan struct{}) (any, error) {
			started.Add(1)
			<-after
			return 1, nil
		})
	if err != nil || string(outcome.Result) != "1" || started.Load() != 1 {
		t.Errorf("%v %s, %d calls started", err, outcome.Result, started.Load())
	}
}

func TestTheTimeLimitEndsACallThatIsStillOpen(t *testing.T) {
	limits := codemode.Defaults()
	limits.Time = 2 * time.Second
	var cancelled atomic.Bool
	outcome, err := returned(context.Background(), t, `call("x"); return 1`, limits,
		func(ctx context.Context, _ <-chan struct{}) (any, error) {
			<-ctx.Done()
			cancelled.Store(true)
			return nil, ctx.Err()
		})
	// The program ended in time, so its result counts.
	if err != nil || string(outcome.Result) != "1" || !cancelled.Load() {
		t.Errorf("%v %s, cancelled: %v", err, outcome.Result, cancelled.Load())
	}
}

func TestACancelEndsACallThatIsWaitedFor(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := returned(ctx, t, `call("x"); return 1`, codemode.Defaults(),
		func(inner context.Context, after <-chan struct{}) (any, error) {
			<-after
			cancel()
			<-inner.Done()
			return nil, inner.Err()
		})
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("%v", err)
	}
}

func TestAWorkerThatDies(t *testing.T) {
	worker, err := launch.StartWorker(catalog.View{}, codemode.WorkerCommand)
	if err != nil {
		t.Fatal(err)
	}
	// As the system does when it has no memory left.
	_, err = codemode.Run(context.Background(), &killed{worker}, `await call("x")`, codemode.Defaults(), echo)
	if err == nil || !strings.Contains(err.Error(), "ended before the program did") {
		t.Fatal(err)
	}
}

// killed ends the process of its worker at the first line that it gets from it.
type killed struct{ *launch.Worker }

func (k *killed) Read(data []byte) (int, error) {
	n, err := k.Worker.Read(data)
	if n > 0 {
		k.kill()
		return 0, io.EOF
	}
	return n, err
}

func (k *killed) kill() {
	// reason: a worker that has ended takes no signal
	_ = syscall.Kill(k.Pid(), syscall.SIGKILL)
}

// hostile is a worker that sends what a test gives it.
type hostile struct {
	out    *io.PipeReader
	say    *io.PipeWriter
	stderr string
	memory int64
}

func liar(lines string, ends bool) *hostile {
	out, say := io.Pipe()
	go func() {
		// reason: the parent can stop reading at the first wrong line
		_, _ = io.WriteString(say, lines)
		if ends {
			_ = say.Close() // reason: a pipe never fails to close
		}
	}()
	return &hostile{out: out, say: say}
}

func (h *hostile) Read(data []byte) (int, error)  { return h.out.Read(data) }
func (h *hostile) Write(data []byte) (int, error) { return len(data), nil }
func (h *hostile) Memory() (int64, error)         { return h.memory, nil }

func (h *hostile) Stop() (string, error) {
	return h.stderr, errors.Join(h.say.Close(), h.out.Close())
}

func TestAWorkerThatSendsSomethingElse(t *testing.T) {
	limits := codemode.Defaults()
	limits.Line, limits.Calls = 200<<10, 2
	call := func(id int, name string) string {
		return fmt.Sprintf(`{"type":"call","id":%d,"name":%q,"args":["x"]}`+"\n", id, name)
	}
	refused := "does not accept"
	for name, test := range map[string]struct {
		lines string
		ends  bool
		want  string
	}{
		"no JSON":             {"hello\n", false, refused},
		"a too long line":     {strings.Repeat("x", limits.Line+1), false, refused},
		"an unknown type":     {`{"type":"write"}` + "\n", false, refused},
		"an unknown name":     {call(1, "write"), false, refused},
		"an unknown field":    {`{"type":"done","home":"x"}` + "\n", false, refused},
		"a field twice":       {`{"type":"done","type":"done"}` + "\n", false, refused},
		"a wrong ID":          {call(2, "call"), false, refused},
		"an ID twice":         {call(1, "call") + call(1, "call"), false, refused},
		"too many arguments":  {`{"type":"call","id":1,"name":"search","args":[1,2]}` + "\n", false, refused},
		"an end with a call":  {`{"type":"done","id":1}` + "\n", false, refused},
		"an unknown limit":    {`{"type":"limit","limit":"time"}` + "\n", false, refused},
		"a negative line":     {`{"type":"done","error":{"message":"x","line":-1}}` + "\n", false, refused},
		"too many calls":      {call(1, "call") + call(2, "call") + call(3, "call"), false, "more than 2 inner calls"},
		"too much output":     {`{"type":"done","output":"` + strings.Repeat("x", limits.Output+1) + `"}` + "\n", false, "output limit"},
		"a too large result":  {`{"type":"done","result":"` + strings.Repeat("x", limits.Output) + `"}` + "\n", false, "output limit"},
		"an end of its own":   {"", true, "ended before the program did"},
		"half a line":         {`{"type":"done"`, true, refused},
		"an end after a call": {call(1, "call"), true, "ended before the program did"},
	} {
		worker := liar(test.lines, test.ends)
		_, err := codemode.Run(context.Background(), worker, "return 1", limits, echo)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}

	greedy := liar("", false)
	greedy.memory = limits.Memory + 1
	if _, err := codemode.Run(context.Background(), greedy, "return 1", limits, echo); err == nil ||
		!strings.Contains(err.Error(), "memory limit") {
		t.Errorf("memory: %v", err)
	}
	starved := liar("", true)
	starved.stderr = "fatal error: runtime: out of memory\ngoroutine 1 [running]:\n"
	_, err := codemode.Run(context.Background(), starved, "return 1", limits, echo)
	if err == nil || !strings.Contains(err.Error(), "memory limit") || strings.Contains(err.Error(), "goroutine") {
		t.Errorf("out of memory: %v", err)
	}
}

func TestACancelledRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var ended sync.WaitGroup
	ended.Add(1)
	worker, err := launch.StartWorker(catalog.View{}, codemode.WorkerCommand)
	if err != nil {
		t.Fatal(err)
	}
	_, err = codemode.Run(ctx, worker, `await call("x")`, codemode.Defaults(),
		func(inner context.Context, _ string, _ []jsontext.Value) (any, error) {
			defer ended.Done()
			cancel()
			<-inner.Done()
			return nil, inner.Err()
		})
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatal(err)
	}
	ended.Wait()
}

func TestCodeSize(t *testing.T) {
	if codemode.CheckCode(strings.Repeat("x", codemode.MaxCode)) != nil {
		t.Error("the largest program is refused")
	}
	for _, code := range []string{"", strings.Repeat("x", codemode.MaxCode+1)} {
		if codemode.CheckCode(code) == nil {
			t.Errorf("%d bytes are accepted", len(code))
		}
	}
}
