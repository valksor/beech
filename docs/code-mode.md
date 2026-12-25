# Code mode: the tool `execute`

`execute` runs a short JavaScript program that chains calls of Beech. Use it when one answer decides the next call, or
for many calls of the same kind. The agent then gets only what the program returns, and not each answer.

It cannot write. It is not listed with `beech mcp --tools direct`.

## An example

The input is `{"code": "...", "timeout_seconds": 60}`. The code is the body of an async function. This program looks at
each bed of a garden server:

```js
const list = await call("garden__list_beds")
const dry = []
for (const bed of list.structuredContent.beds) {
  try {
    const look = await call("garden__look", {bed})
    if (look.text.includes("dry")) dry.push(bed)
  } catch (error) {
    console.log("skipped", bed, error.message)
  }
}
return {dry}
```

The answer is `{"result": {"dry": [...]}, "output": "..."}`. `output` is what the program printed. Calls that do not
depend on each other can run at the same time with `Promise.all`.

## Functions

| Function | What it gives |
|---|---|
| `search({query, kind, limit})` | the same as the tool `search` |
| `load({name, arguments, file, kind})` | the text of an item, a tool, a server or a program |
| `call(tool, arguments)` | the same as `call_read`: `{text, content, structuredContent}` |
| `console.log(...)`, `text(value)` | a line of the output |
| `sleep(ms)` | waits |

A call that fails throws an error with the message that the tool would give. `await` each call: the program ends when
its function returns. Beech then waits, inside the time limit, for the calls that already run, so their hooks after the
call run, and does not start the others. When the time limit ends or the client cancels, Beech stops the calls, and
their hooks after the call do not run.

The program has the JavaScript language and these functions, and nothing else. There is no `require`, `import`,
`fetch`, `process`, timer, file or network.

## The same controls as a normal call

Beech makes each call for the program with the code that serves the tools of the client. So the rules, the role, the
session with its list of items that are off, hooks and read-only marks apply, and they are read again at each call. A
write tool, `run` and `execute` cannot be reached. A command that only a person may run stays hidden.

Nobody is asked while a program runs: an "ask" of a hook is a deny, and a question of a server gets "decline". A client
that cannot show a question gets the same error as for a normal call. The notes of hooks reach the program with the
answer of the call, and the agent after the result.

## Limits

| Limit | Value |
|---|---|
| Time, with the calls and their hooks | 60 seconds, or `timeout_seconds` up to 300 |
| Memory | 256 MB |
| Output and result together | 100 KB |
| Calls | 100, of which 8 run at the same time |
| Code | 100 KB |

When a program passes a limit, Beech ends it, and the answer says which limit. What the program printed is lost then.

## Where it runs

Each program runs in a process of its own with no environment variable. Where the computer has a sandbox, that process
can read no project and no home folder, write nowhere and open no connection. A sandbox that is there and does not work
stops the program. A computer without a sandbox runs it as a plain process: the program still has no function that
reads a file or opens a connection. A session with `sandbox: "required"` starts no program without a sandbox.

The process gets no more than the limits above. The memory limit is checked every few milliseconds, so a program can
pass it for a short moment before it ends. On Linux, the system also refuses the memory.
