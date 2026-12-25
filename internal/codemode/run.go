package codemode

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// memoryStep is how often the parent looks at what the worker holds.
const memoryStep = 5 * time.Millisecond

// Worker is a process that runs one program. Read gives its standard output, and Write its standard input.
type Worker interface {
	io.ReadWriter
	// Memory is what the process holds now, in bytes.
	Memory() (int64, error)
	// Stop ends the process and all that it started, and returns what it wrote to standard error.
	Stop() (stderr string, err error)
}

// Handler answers one call of a program. args are the arguments of the function, as JSON.
type Handler func(ctx context.Context, name string, args []jsontext.Value) (any, error)

// Outcome is how a program ended.
type Outcome struct {
	// Result is the return value as JSON, and nil without one. Output is what the program printed.
	Result  jsontext.Value
	Output  string
	Failure *Failure
}

var (
	errRefused = errors.New("the worker of the program sent what Beech does not accept, so Beech ended it")
	errDied    = errors.New("the worker of the program ended before the program did")
)

// Run gives the worker the program and answers its calls until it ends. It stops the worker, and returns when each
// call that it started has ended. A call that runs when the program returns has the rest of the time limit.
func Run(ctx context.Context, worker Worker, code string, limits Limits, handle Handler) (Outcome, error) {
	if err := CheckCode(code); err != nil {
		_, stopErr := worker.Stop()
		return Outcome{}, errors.Join(err, stopErr)
	}
	running, cancel := context.WithTimeout(ctx, limits.Time)
	defer cancel()
	p := &parent{
		worker: worker, limits: limits, handle: handle,
		slots: make(chan struct{}, limits.Parallel), ended: make(chan struct{}),
	}
	outcome, err := p.converse(running, code)
	// Read before the cancel, which would hide why the context ended.
	late := running.Err()
	// No call that waits for its turn starts from here.
	close(p.ended)
	if err != nil {
		cancel()
	}
	// Before the calls end, so that a reply to a worker that reads no more cannot block.
	stderr, stopErr := worker.Stop()
	// Not cancelled after a return, so that the hooks after each call run.
	p.calling.Wait()
	cancel()
	p.running.Wait()
	switch {
	case ctx.Err() != nil:
		return Outcome{}, errors.New("the program was stopped, because the call was cancelled")
	case errors.Is(err, context.DeadlineExceeded) || err != nil && errors.Is(late, context.DeadlineExceeded):
		return Outcome{}, &LimitError{fmt.Sprintf(
			"the program did not end in %g seconds, so Beech ended it: this is the time limit", limits.Time.Seconds())}
	case errors.Is(err, errDied):
		if stopErr != nil {
			return Outcome{}, stopErr
		}
		// What the runtime of Go says when it cannot get memory, which the limit of the system gives it on Linux.
		if containsAny(stderr, "out of memory", "cannot allocate memory", "stack exceeds") {
			return Outcome{}, p.overMemory()
		}
		return Outcome{}, err
	case err != nil:
		return Outcome{}, err
	}
	return outcome, nil
}

func containsAny(text string, parts ...string) bool {
	for _, part := range parts {
		if strings.Contains(text, part) {
			return true
		}
	}
	return false
}

// parent is one run of a program.
type parent struct {
	worker Worker
	limits Limits
	handle Handler
	// calls counts what the worker asked for, slots what runs now.
	calls            int
	slots, ended     chan struct{}
	running, calling sync.WaitGroup
	// writing is for the lines to the worker, which the calls write.
	writing sync.Mutex
}

type read struct {
	data []byte
	err  error
}

func (p *parent) converse(ctx context.Context, code string) (Outcome, error) {
	// In a goroutine, because a worker that does not read must not hold the limits up.
	p.running.Go(func() {
		p.send(parentLine{
			Type: typeRun, Code: code, Memory: p.limits.Memory, Output: p.limits.Output, Line: p.limits.Line,
		})
	})
	lines := make(chan read)
	p.running.Go(func() { p.lines(ctx, lines) })
	tick := time.NewTicker(memoryStep)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return Outcome{}, ctx.Err()
		case <-tick.C:
			// reason: a worker that has ended holds nothing, and its end is seen at its output
			if used, err := p.worker.Memory(); err == nil && used > p.limits.Memory {
				return Outcome{}, p.overMemory()
			}
		case next := <-lines:
			switch {
			case errors.Is(next.err, bufio.ErrTooLong):
				return Outcome{}, errRefused
			case next.err != nil:
				return Outcome{}, errDied
			}
			done, outcome, err := p.take(ctx, next.data)
			if done || err != nil {
				return outcome, err
			}
		}
	}
}

// lines reads the output of the worker until it ends or ctx does.
func (p *parent) lines(ctx context.Context, to chan<- read) {
	scanner := bufio.NewScanner(p.worker)
	scanner.Buffer(make([]byte, 0, min(64<<10, p.limits.Line)), p.limits.Line)
	give := func(next read) bool {
		select {
		case to <- next:
			return true
		case <-ctx.Done():
			return false
		}
	}
	for scanner.Scan() {
		if !give(read{data: append([]byte(nil), scanner.Bytes()...)}) {
			return
		}
	}
	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	give(read{err: err})
}

// take checks one line of the worker, which can be anything.
func (p *parent) take(ctx context.Context, data []byte) (done bool, _ Outcome, _ error) {
	var line workerLine
	if err := decodeLine(data, &line); err != nil {
		return false, Outcome{}, errRefused
	}
	switch line.Type {
	case typeCall:
		return false, Outcome{}, p.call(ctx, line)
	case typeLimit:
		if line.Limit != limitOutput {
			return false, Outcome{}, errRefused
		}
		return false, Outcome{}, p.overOutput()
	case typeDone:
		if line.ID != 0 || line.Name != "" || line.Args != nil || line.Limit != "" {
			return false, Outcome{}, errRefused
		}
		size := len(line.Result) + len(line.Printed)
		if line.Failure != nil {
			size += len(line.Failure.Message)
			if len(line.Failure.Message) > maxMessage || line.Failure.Line < 0 {
				return false, Outcome{}, errRefused
			}
		}
		if size > p.limits.Output {
			return false, Outcome{}, p.overOutput()
		}
		return true, Outcome{Result: line.Result, Output: line.Printed, Failure: line.Failure}, nil
	}
	return false, Outcome{}, errRefused
}

// call starts one call of the program, or refuses it.
func (p *parent) call(ctx context.Context, line workerLine) error {
	most := map[string]int{Search: 1, Load: 1, Tool: 2}
	allowed, known := most[line.Name]
	if !known || len(line.Args) > allowed || line.ID != p.calls+1 {
		return errRefused
	}
	if p.calls == p.limits.Calls {
		return &LimitError{fmt.Sprintf("the program made more than %d inner calls, so Beech ended it", p.limits.Calls)}
	}
	p.calls++
	// Taken here when one is free, so that a call starts also when the program returns at once after it.
	taken := false
	select {
	case p.slots <- struct{}{}:
		taken = true
	default:
	}
	p.calling.Go(func() {
		if !taken {
			select {
			case p.slots <- struct{}{}:
			case <-p.ended:
				return
			case <-ctx.Done():
				return
			}
		}
		defer func() { <-p.slots }()
		if ctx.Err() != nil || !taken && isClosed(p.ended) {
			return
		}
		reply := parentLine{Type: typeReply, ID: line.ID}
		value, err := p.handle(ctx, line.Name, line.Args)
		if err == nil {
			var data []byte
			if data, err = encodeLine(value); err == nil {
				reply.Value = jsontext.Value(data[:len(data)-1])
			}
		}
		if err != nil {
			reply.Error = err.Error()
		}
		p.send(reply)
	})
	return nil
}

func isClosed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// send writes one line to the worker.
func (p *parent) send(line parentLine) {
	data, err := encodeLine(line)
	if err != nil {
		data, err = encodeLine(parentLine{Type: typeReply, ID: line.ID, Error: err.Error()})
		if err != nil {
			return // reason: a text always encodes, and without a line the time limit ends the program
		}
	}
	p.writing.Lock()
	defer p.writing.Unlock()
	// reason: a worker that does not take its input has ended, which its output says
	_, _ = p.worker.Write(data)
}

func (p *parent) overMemory() error {
	return &LimitError{fmt.Sprintf("the program needed more than %d MB of memory, so Beech ended it: "+
		"this is the memory limit", p.limits.Memory>>20)}
}

func (p *parent) overOutput() error {
	return &LimitError{fmt.Sprintf("the program printed and returned more than %d KB, so Beech ended it: "+
		"this is the output limit", p.limits.Output>>10)}
}
