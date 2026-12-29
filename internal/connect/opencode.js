// The bridge between OpenCode and Beech. Beech writes this file, so do not change it.
// OpenCode has code instead of hook commands: this code sends its events to "beech hook opencode".
import { spawn } from "node:child_process"
import { readFileSync } from "node:fs"
import { join } from "node:path"

// How often in a row a hook can make the agent go on. A hook that never lets it stop would cost without an end.
const attempts = 8

// The events that a hook can stop, and for which a required hook must have an answer.
const guarded = ["PreToolUse", "UserPromptSubmit"]

// ask runs Beech for one event. It starts the program with a list of arguments, and never a shell.
function ask(options, directory, event, more) {
  return new Promise((resolve, reject) => {
    const [program, ...args] = options.command
    const child = spawn(program, [...args, ...more], {
      cwd: directory,
      env: { ...process.env, ...options.environment },
      stdio: ["pipe", "pipe", "pipe"],
    })
    let output = ""
    let problem = ""
    const timer = setTimeout(() => {
      reject(new Error("it took too long"))
      child.kill("SIGTERM")
      setTimeout(() => child.kill("SIGKILL"), 5000).unref()
    }, options.seconds * 1000)
    child.stdout.setEncoding("utf8").on("data", (text) => (output += text))
    child.stderr.setEncoding("utf8").on("data", (text) => (problem = (problem + text).slice(0, 500)))
    child.on("error", (error) => {
      clearTimeout(timer)
      reject(error)
    })
    child.on("close", (code) => {
      clearTimeout(timer)
      if (code !== 0) return reject(new Error(problem.trim() || `it ended with ${code}`))
      try {
        // Beech says nothing about its own tools, whose hooks "beech mcp" runs, and when it has no text for the agent.
        const quiet = event.server === "beech" || !guarded.includes(event.hook_event_name)
        const answer = !output.trim() && quiet ? {} : JSON.parse(output)
        if (typeof answer !== "object" || answer === null || Array.isArray(answer)) throw new Error()
        resolve(answer)
      } catch {
        reject(new Error("its answer cannot be read"))
      }
    })
    // Beech can end before it reads all, and its exit code then says why.
    child.stdin.on("error", () => {})
    child.stdin.end(JSON.stringify(event))
  })
}

// required reports whether a rule of Beech requires a hook of the event. Without the file there is no rule, and a file
// that cannot be read can have one.
function required(home, name) {
  let text
  try {
    text = readFileSync(join(home, "config.json"), "utf8")
  } catch (error) {
    return error.code !== "ENOENT"
  }
  try {
    return (JSON.parse(text).rules ?? []).some((rule) =>
      (rule.required ?? []).some((hook) => !hook.events?.length || hook.events.some((one) => one.event === name)),
    )
  } catch {
    return true
  }
}

export default {
  id: "beech",
  async setup(ctx) {
    const options = ctx.options
    const directory = ctx.location.directory
    const sessions = new Map()

    // send gives the answer of Beech. When Beech cannot answer, a call or a prompt that a required hook guards stops.
    async function send(id, name, members, more = []) {
      try {
        return await ask(options, directory, { hook_event_name: name, session_id: id, cwd: directory, ...members }, more)
      } catch (error) {
        if (guarded.includes(name) && required(options.home, name)) {
          return { deny: `A rule of Beech requires a hook here, and Beech did not run: ${error.message}` }
        }
        return {}
      }
    }

    // tell gives the agent a text with its next request. With resume, a session that has stopped goes on.
    async function tell(sessionID, text, resume) {
      if (text) await ctx.session.synthetic({ sessionID, text, resume }).catch(() => {})
    }

    function agentOf(session) {
      return session?.child ? { agent_id: session.id, agent_type: session.agent } : {}
    }

    // start runs once for each session that this OpenCode sees, and gives the texts for its agent.
    async function start(session) {
      const info = await ctx.session.get({ sessionID: session.id }).catch(() => undefined)
      const used = info?.tokens ? info.tokens.input + info.tokens.output > 0 : false
      session.child = Boolean(info?.parentID)
      session.agent = info?.agent ?? "general"
      if (session.child) {
        return used ? [] : [(await send(session.id, "SubagentStart", agentOf(session))).context]
      }
      const source = { source: used ? "resume" : "startup" }
      const answers = await Promise.all([
        send(session.id, "SessionStart", source),
        send(session.id, "SessionStart", source, ["--catalog"]),
      ])
      return answers.map((answer) => answer.context)
    }

    await ctx.session.hook("prompt", async (event) => {
      let session = sessions.get(event.sessionID)
      let texts = []
      if (!session) {
        session = { id: event.sessionID, again: 0 }
        sessions.set(event.sessionID, session)
        session.started = start(session)
        texts = await session.started
      }
      await session.started
      session.again = 0
      if (!session.child) {
        const answer = await send(session.id, "UserPromptSubmit", { prompt: event.prompt.text ?? "" })
        if (answer.deny) {
          // The next prompt starts the session again, because the agent did not get the texts.
          if (texts.length > 0) sessions.delete(session.id)
          throw new Error(answer.deny)
        }
        texts.push(answer.context)
      }
      await tell(session.id, texts.filter(Boolean).join("\n\n"), false)
    })

    // call has the members of an event about a tool.
    function call(event) {
      const server = event.info?.options?.namespace
      return {
        ...agentOf(sessions.get(event.sessionID)),
        tool_name: server ? event.info.name : event.tool,
        ...(server ? { server } : {}),
        tool_input: event.input ?? {},
        tool_use_id: event.id,
      }
    }

    function end(event) {
      ctx.session.interrupt({ sessionID: event.sessionID, resume: false }).catch(() => {})
    }

    await ctx.tool.hook("execute.before", async (event) => {
      const answer = await send(event.sessionID, "PreToolUse", call(event))
      if (answer.end) end(event)
      if (answer.deny) throw new Error(answer.deny)
      if (answer.input) event.input = answer.input
      await tell(event.sessionID, answer.context, false)
    })

    await ctx.tool.hook("execute.after", async (event) => {
      const failed = event.status !== "completed"
      const answer = failed
        ? await send(event.sessionID, "PostToolUseFailure", { ...call(event), error: event.error?.message ?? "" })
        : await send(event.sessionID, "PostToolUse", { ...call(event), tool_response: event.result?.output ?? null })
      if (answer.end) end(event)
      if (answer.result && !failed) {
        const content = [{ type: "text", text: answer.result }]
        event.result = { ...event.result, content, ...(event.codemode ? { output: answer.result } : {}) }
      }
      // Only what a call outside of Code Mode returns reaches the agent as it is.
      if (answer.context && !failed && !event.codemode) {
        const content = [...(event.result?.content ?? []), { type: "text", text: answer.context }]
        event.result = { ...event.result, content }
        return
      }
      await tell(event.sessionID, answer.context, false)
    })

    async function ended(sessionID) {
      const session = sessions.get(sessionID)
      if (!session) return
      const answer = await send(sessionID, session.child ? "SubagentStop" : "Stop", {
        ...agentOf(session),
        stop_hook_active: session.again > 0,
      })
      if (!answer.again || session.again >= attempts) {
        session.again = 0
        return
      }
      session.again++
      await tell(sessionID, answer.again, true)
    }

    async function follow() {
      for await (const event of ctx.event.subscribe()) {
        const id = event.data?.sessionID
        if (event.type === "session.execution.succeeded") {
          ended(id).catch(() => {})
        } else if (event.type === "session.deleted" && sessions.delete(id)) {
          send(id, "SessionEnd", { reason: "other" })
        }
      }
    }
    follow().catch(() => {})
  },
}
