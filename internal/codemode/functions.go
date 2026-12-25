package codemode

import (
	"errors"
	"time"

	"github.com/dop251/goja"
)

// longestSleep is above the time limit, so a longer one only waits for that.
const longestSleep = time.Hour

// define gives the program its functions. They are all that it has besides the language.
func (w *worker) define() error {
	console := w.vm.NewObject()
	if err := console.Set("log", w.log); err != nil {
		return err
	}
	var failed []error
	for name, value := range map[string]any{
		Search: w.inner(Search), Load: w.inner(Load), Tool: w.inner(Tool),
		"console": console, "text": w.text, "sleep": w.sleep,
	} {
		failed = append(failed, w.vm.Set(name, value))
	}
	return errors.Join(failed...)
}

// inner is a function whose answer the parent gives.
func (w *worker) inner(name string) func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		values := make([]any, len(call.Arguments))
		for i, argument := range call.Arguments {
			values[i] = argument
		}
		encoded, err := w.stringify(goja.Undefined(), w.vm.NewArray(values...))
		if err != nil {
			panic(err) // the engine throws it again in the program
		}
		promise, resolve, reject := w.vm.NewPromise()
		line := workerLine{Type: typeCall, ID: w.calls + 1, Name: name}
		if err := decodeLine([]byte(encoded.String()), &line.Args); err != nil {
			panic(w.vm.NewTypeError("the arguments of " + name + " are not JSON"))
		}
		data, err := encodeLine(line)
		if err != nil || len(data) > w.limits.Line {
			panic(w.vm.NewTypeError("the arguments of " + name + " are too large"))
		}
		w.calls++
		w.waiting[w.calls] = &pending{resolve: resolve, reject: reject, line: w.here()}
		if _, err := w.out.Write(data); err != nil {
			w.lost = err
			w.vm.Interrupt("Beech is gone")
		}
		return w.vm.ToValue(promise)
	}
}

// here is the line of the program that is running, or 0.
func (w *worker) here() int {
	for _, frame := range w.vm.CaptureCallStack(8, nil) {
		if frame.SrcName() == programName {
			return max(frame.Position().Line-1, 0)
		}
	}
	return 0
}

// show is a value as a person reads it: a text as it is, an error by its name and message, else its JSON.
func (w *worker) show(value goja.Value) string {
	object, ok := value.(*goja.Object)
	if !ok || object.ClassName() == "Error" || object.ClassName() == "Function" {
		return value.String()
	}
	if encoded, err := w.stringify(goja.Undefined(), value); err == nil && !goja.IsUndefined(encoded) {
		return encoded.String()
	}
	return value.String()
}

// print adds one line to the output of the program.
func (w *worker) print(text string) {
	if w.stopped {
		return
	}
	if w.printed.Len()+len(text)+1 > w.limits.Output {
		// reason: a parent that is gone ends the worker through its input
		_ = w.tooMuch()
		return
	}
	w.printed.WriteString(text)
	w.printed.WriteByte('\n')
}

func (w *worker) log(call goja.FunctionCall) goja.Value {
	length := 0
	var line []byte
	for i, argument := range call.Arguments {
		if i > 0 {
			line = append(line, ' ')
		}
		shown := w.show(argument)
		// Each part, so that many long ones are not joined first.
		if length += len(shown); length > w.limits.Output {
			_ = w.tooMuch() // reason: as in print
			return goja.Undefined()
		}
		line = append(line, shown...)
	}
	w.print(string(line))
	return goja.Undefined()
}

func (w *worker) text(call goja.FunctionCall) goja.Value {
	w.print(w.show(call.Argument(0)))
	return goja.Undefined()
}

func (w *worker) sleep(call goja.FunctionCall) goja.Value {
	promise, resolve, _ := w.vm.NewPromise()
	wanted := max(call.Argument(0).ToInteger(), 0)
	time.AfterFunc(time.Duration(min(wanted, longestSleep.Milliseconds()))*time.Millisecond, func() {
		w.timers <- func() error { return resolve(goja.Undefined()) }
	})
	return w.vm.ToValue(promise)
}
