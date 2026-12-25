package codemode

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
)

const (
	// programName is what the engine calls the code, so that its frames can be told apart.
	programName = "program"
	// maxStack keeps a program that calls itself from a crash of the runtime, which would give a trace.
	maxStack = 64 << 20
	maxDepth = 5000
)

var stackLine = regexp.MustCompile(`(?m)^\s*at .*?` + programName + `:(\d+):\d+`)

// RunWorker is the worker of one program. It ends the process when its input ends, so that no program stays behind a
// parent that is gone.
func RunWorker() error {
	input := bufio.NewReader(os.Stdin)
	start, err := readStart(input)
	if err != nil {
		return err
	}
	debug.SetMaxStack(maxStack)
	// The soft limit makes the collector work harder before the parent ends the process.
	debug.SetMemoryLimit(start.Memory / 4 * 3)
	if err := limitAddressSpace(start.Memory); err != nil {
		// reason: the parent watches the size too
		_, _ = fmt.Fprintln(os.Stderr, "cannot limit the address space:", err)
	}
	return serve(start, input, os.Stdout)
}

func readStart(input *bufio.Reader) (parentLine, error) {
	var start parentLine
	data, err := input.ReadBytes('\n')
	if err != nil {
		return start, fmt.Errorf("read the program: %w", err)
	}
	if err := decodeLine(data, &start); err != nil || start.Type != typeRun {
		return start, errors.New("only Beech starts this")
	}
	return start, nil
}

// pending is a call that waits for the answer of the parent. line is where the program made it.
type pending struct {
	resolve, reject func(any) error
	line            int
}

type worker struct {
	vm     *goja.Runtime
	out    io.Writer
	limits parentLine
	// These are taken before the program starts, because it can replace the globals.
	parse, stringify goja.Callable
	failure          goja.Value

	calls   int
	waiting map[int]*pending
	lines   map[*goja.Object]int
	printed strings.Builder
	timers  chan func() error
	// stopped is set when the worker has said that it passed a limit.
	stopped bool
	// lost is why a line could not be written, or nil.
	lost error
}

// serve runs the program of start, and reads the answers of its calls.
func serve(start parentLine, input *bufio.Reader, out io.Writer) error {
	w, err := newWorker(start, out)
	if err != nil {
		return err
	}
	replies := make(chan parentLine)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			data, err := input.ReadBytes('\n')
			var reply parentLine
			if err == nil {
				err = decodeLine(data, &reply)
			}
			if err != nil {
				// Also while the program runs, which nothing else could stop.
				os.Exit(0)
			}
			select {
			case replies <- reply:
			case <-done:
				return
			}
		}
	}()
	return w.run(start.Code, replies)
}

func newWorker(start parentLine, out io.Writer) (*worker, error) {
	w := &worker{
		vm: goja.New(), out: out, limits: start, waiting: map[int]*pending{}, lines: map[*goja.Object]int{},
		timers: make(chan func() error),
	}
	// Without this, a comment in the program would make the engine read a file.
	w.vm.SetParserOptions(parser.WithDisableSourceMaps)
	w.vm.SetMaxCallStackSize(maxDepth)
	encoding := w.vm.GlobalObject().Get("JSON").ToObject(w.vm)
	var parsed, encoded bool
	w.parse, parsed = goja.AssertFunction(encoding.Get("parse"))
	w.stringify, encoded = goja.AssertFunction(encoding.Get("stringify"))
	w.failure = w.vm.GlobalObject().Get("Error")
	if !parsed || !encoded {
		return nil, errors.New("the engine has no JSON")
	}
	return w, w.define()
}

func (w *worker) run(code string, replies <-chan parentLine) error {
	source := "(async function () {\n" + code + "\n})()"
	promise, failure := w.start(source, code)
	for failure == nil && promise.State() == goja.PromiseStatePending && !w.stopped && w.lost == nil {
		// Without a call or a timer, nothing can settle it, and the parent ends the worker at the time limit.
		var err error
		select {
		case reply := <-replies:
			err = w.settle(reply)
		case settle := <-w.timers:
			err = settle()
		}
		if err != nil {
			failure = w.thrown(err, code)
		}
	}
	switch {
	case w.lost != nil:
		return w.lost
	case w.stopped:
		return nil // reason: the parent has the line that says why
	case failure != nil:
		return w.end(nil, failure)
	case promise.State() == goja.PromiseStateRejected:
		return w.end(nil, w.rejected(promise.Result(), code))
	}
	return w.returned(promise.Result())
}

// start compiles the program and runs it up to its first wait.
func (w *worker) start(source, code string) (*goja.Promise, *Failure) {
	parsed, err := parser.ParseFile(nil, programName, source, 0, parser.WithDisableSourceMaps)
	if err != nil {
		var list parser.ErrorList
		if errors.As(err, &list) && len(list) > 0 {
			return nil, &Failure{
				Message: cut("SyntaxError: " + list[0].Message), Line: inCode(list[0].File.Position(list[0].Offset).Line, code),
			}
		}
		return nil, &Failure{Message: "SyntaxError: the program cannot be read"}
	}
	compiled, err := goja.CompileAST(parsed, false)
	if err != nil {
		return nil, w.thrown(err, code)
	}
	value, err := w.vm.RunProgram(compiled)
	if err != nil {
		return nil, w.thrown(err, code)
	}
	promise, ok := value.Export().(*goja.Promise)
	if !ok {
		return nil, &Failure{Message: "the program must be the body of a function"}
	}
	return promise, nil
}

// settle gives the answer of the parent to the call that waits for it.
func (w *worker) settle(reply parentLine) error {
	call, found := w.waiting[reply.ID]
	if !found {
		return fmt.Errorf("an answer for an unknown call %d", reply.ID)
	}
	delete(w.waiting, reply.ID)
	if reply.Error != "" {
		return w.fail(call, reply.Error)
	}
	value, err := w.parse(goja.Undefined(), w.vm.ToValue(string(reply.Value)))
	if err != nil {
		return w.fail(call, "the answer of the call is no JSON")
	}
	return call.resolve(value)
}

func (w *worker) fail(call *pending, message string) error {
	failed, err := w.vm.New(w.failure, w.vm.ToValue(message))
	if err != nil {
		return err
	}
	// The error has no frame of the program, so the line of the call is kept.
	w.lines[failed] = call.line
	return call.reject(failed)
}

// thrown is the failure of an error that the engine returns. It has no trace of Go.
func (w *worker) thrown(err error, code string) *Failure {
	var deep *goja.StackOverflowError
	var exception *goja.Exception
	switch {
	case errors.As(err, &deep):
		return &Failure{Message: "RangeError: the calls go too deep", Line: lineIn(deep.String(), code)}
	case errors.As(err, &exception):
		return w.rejected(exception.Value(), code)
	}
	message, rest, _ := strings.Cut(err.Error(), " at "+programName+":")
	line, _, _ := strings.Cut(rest, ":")
	number, _ := strconv.Atoi(line) // reason: without a number the line is not known
	return &Failure{Message: cut(message), Line: inCode(number, code)}
}

// rejected describes what a program threw. A hostile value can throw again while it is read.
func (w *worker) rejected(reason goja.Value, code string) *Failure {
	result := &Failure{Message: "the program threw a value that cannot be shown"}
	// The engine panics for what it cannot turn into an exception, such as a value that calls itself while it is read.
	defer func() { _ = recover() }() // reason: then the message stays as it is above
	// reason: then the message stays as it is above
	_ = w.vm.Try(func() {
		result.Message = cut(w.show(reason))
		object, ok := reason.(*goja.Object)
		if !ok {
			return
		}
		if line, kept := w.lines[object]; kept {
			result.Line = line
			return
		}
		if stack := object.Get("stack"); stack != nil {
			result.Line = lineIn(stack.String(), code)
		}
	})
	return result
}

// returned sends the return value as JSON. A function that returns nothing has no result.
func (w *worker) returned(value goja.Value) error {
	if value == nil || goja.IsUndefined(value) {
		return w.end(nil, nil)
	}
	encoded, err := w.stringify(goja.Undefined(), value)
	switch {
	case w.stopped:
		return nil
	case err != nil:
		var exception *goja.Exception
		if errors.As(err, &exception) {
			return w.end(nil, &Failure{Message: cut("the return value is not JSON: " + w.rejected(exception.Value(), "").Message)})
		}
		return w.end(nil, &Failure{Message: "the return value is not JSON"})
	case goja.IsUndefined(encoded):
		return w.end(nil, &Failure{Message: "the return value is not JSON"})
	}
	result := encoded.String()
	if len(result)+w.printed.Len() > w.limits.Output {
		return w.tooMuch()
	}
	return w.end([]byte(result), nil)
}

func (w *worker) end(result []byte, failure *Failure) error {
	line := workerLine{Type: typeDone, Result: result, Printed: w.printed.String(), Failure: failure}
	if failure != nil && len(line.Printed)+len(failure.Message) > w.limits.Output {
		return w.tooMuch()
	}
	return w.write(line)
}

// tooMuch tells the parent, which ends this process, and stops the program until then.
func (w *worker) tooMuch() error {
	w.stopped = true
	w.vm.Interrupt("the output limit")
	return w.write(workerLine{Type: typeLimit, Limit: limitOutput})
}

func (w *worker) write(line workerLine) error {
	data, err := encodeLine(line)
	if err != nil {
		return err
	}
	if _, err := w.out.Write(data); err != nil {
		return fmt.Errorf("write to Beech: %w", err)
	}
	return nil
}

// inCode is a line of the program as the engine counts it, with the line that Beech put before the code, or 0.
func inCode(line int, code string) int {
	if line < 2 {
		return 0
	}
	return min(line-1, strings.Count(code, "\n")+1)
}

// lineIn is the line of the first frame of the program in a stack.
func lineIn(stack, code string) int {
	found := stackLine.FindStringSubmatch(stack)
	if found == nil {
		return 0
	}
	number, _ := strconv.Atoi(found[1]) // reason: the pattern has only digits
	return inCode(number, code)
}

func cut(message string) string {
	if len(message) <= maxMessage {
		return message
	}
	return strings.ToValidUTF8(message[:maxMessage-3], "") + "..."
}
