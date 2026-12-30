#!/usr/bin/env python3
"""Follow the first setup with a staged Beech executable or an unpacked archive."""

import errno
import json
import os
from pathlib import Path
import select
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time


def allow(args, env, questions=1):
    """Approve each review only after Beech prints its question."""
    read, terminal = os.openpty()
    try:
        with subprocess.Popen(args, env=env, stdin=terminal, stdout=terminal,
                              stderr=terminal) as child:
            os.close(terminal)
            terminal = None
            deadline = time.monotonic() + 120
            output, approved, answered = bytearray(), 0, 0
            try:
                while select.select([read], [], [], max(0, deadline - time.monotonic()))[0]:
                    try:
                        chunk = os.read(read, 4096)
                    except OSError as err:
                        if err.errno != errno.EIO:
                            raise
                        break
                    if not chunk:
                        break
                    output.extend(chunk)
                    position = output.find(b"Type yes", answered)
                    if approved < questions and position >= 0:
                        os.write(read, b"yes\n")
                        approved += 1
                        answered = position + len(b"Type yes")
                child.wait(timeout=5)
            except BaseException:
                child.kill()
                raise
            text = output.decode(errors="replace")
            if approved != questions or child.returncode != 0:
                raise RuntimeError(text)
            return text
    finally:
        os.close(read)
        if terminal is not None:
            os.close(terminal)


def install_entry(output, home):
    remaining = output.splitlines(keepends=True)
    decoder = json.JSONDecoder()
    server, hooks = None, None
    for offset, line in enumerate(remaining):
        if line.rstrip() != "{":
            continue
        entry, _ = decoder.raw_decode("".join(remaining[offset:]))
        if "mcpServers" in entry:
            (home / ".claude.json").write_text(json.dumps(entry), encoding="utf-8")
            server = entry["mcpServers"]["beech"]
        if "hooks" in entry:
            (home / ".claude" / "settings.json").write_text(json.dumps(entry), encoding="utf-8")
            hooks = entry
    if server is None or hooks is None:
        raise RuntimeError("Beech did not print the Claude Code MCP and hook entries")
    return server


class Client:
    def __init__(self, process):
        self.process = process
        self.next_id = 0

    def send(self, message):
        self.process.stdin.write(json.dumps({"jsonrpc": "2.0", **message}).encode() + b"\n")
        self.process.stdin.flush()

    def request(self, method, **params):
        self.next_id += 1
        self.send({"id": self.next_id, "method": method, "params": params})
        deadline = time.monotonic() + 30
        while select.select([self.process.stdout], [], [], max(0, deadline - time.monotonic()))[0]:
            line = self.process.stdout.readline()
            if not line:
                break
            response = json.loads(line)
            if response.get("id") == self.next_id:
                return response
        raise RuntimeError(f"No response to {method}")

    def call(self, tool, **args):
        return self.request("tools/call", name=tool, arguments=args)


def refused(reply):
    return "error" in reply or reply.get("result", {}).get("isError") is True


def exercise(entry, cwd, env, tool=None):
    args = [entry["command"], *entry["args"]]
    with subprocess.Popen(args, cwd=cwd, env={**env, **entry.get("env", {})},
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, bufsize=0) as process:
        client = Client(process)
        try:
            started = client.request("initialize", protocolVersion="2025-11-25",
                                     clientInfo={"name": "claude-code", "version": "2.1.357"},
                                     capabilities={})
            assert started["result"]["serverInfo"]["name"] == "beech", started
            client.send({"method": "notifications/initialized"})
            skill = client.call("load", name="tools:pruning", kind="skill")
            if tool is not None:
                assert refused(skill), skill
                response = client.call(tool)
                assert refused(response), response
                return None
            assert not refused(skill) and "Cut only what the table allows now" in json.dumps(skill), skill
            loaded = client.call("load", name="almanac", kind="server")
            assert not refused(loaded), loaded
            tools = client.request("tools/list")["result"]["tools"]
            names = [entry["name"] for entry in tools if entry["name"].endswith("__list_beds")]
            assert len(names) == 1, tools
            response = client.call(names[0])
            assert not refused(response) and "North bed: carrots. South bed: peas." in json.dumps(response), response
            return names[0]
        finally:
            process.stdin.close()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
                raise


def garden(beech, work):
    home = work / "home"
    profile, enabled, outside, repo = (
        home / name for name in (".claude", "garden", "outside", "garden-packages")
    )
    for folder in (profile, enabled, outside):
        folder.mkdir(parents=True)
    example = Path(__file__).resolve().parents[2] / "testdata" / "example"
    shutil.copytree(example, repo)
    env = {"HOME": str(home), "PATH": os.environ["PATH"], "GIT_CONFIG_NOSYSTEM": "1"}
    git = ["git", "-C", str(repo)]
    for args in (["init", "-b", "main"], ["add", "-A"],
                 ["-c", "user.name=Garden example", "-c", "user.email=garden@example.invalid",
                  "commit", "-m", "garden"]):
        subprocess.run(git + args, env=env, check=True, stdout=subprocess.DEVNULL)
    allow([beech, "source", "add", repo], env)
    allow([beech, "rule", "set", "garden", "--dir", enabled,
           "--package", "tools@garden", "--package", "seeds@garden"], env)
    output = allow([beech, "connect", "claude-code", "--tools", "direct"], env)
    entry = install_entry(output, home)
    subprocess.run([beech, "show", enabled], env=env, check=True, stdout=subprocess.DEVNULL)
    tool = exercise(entry, enabled, env)
    exercise(entry, outside, env, tool)
    restore(beech, work, env, repo, enabled)


def restore(beech, work, env, source, directory):
    home = work / "second-home"
    moved_source, moved_project = home / "moved-source", home / "moved-garden"
    moved_project.mkdir(parents=True)
    subprocess.run([beech, "project", "lock", directory], env=env, check=True,
                   stdout=subprocess.DEVNULL)
    shutil.copyfile(directory / "beech.lock.json", moved_project / "beech.lock.json")
    second_env = {**env, "HOME": str(home)}
    subprocess.run(["git", "clone", "--quiet", source, moved_source], env=second_env, check=True)
    allow([beech, "project", "apply", moved_project, "--map", f"garden={moved_source}"],
          second_env, questions=2)
    subprocess.run([beech, "project", "check", moved_project], env=second_env, check=True,
                   stdout=subprocess.DEVNULL)


def main(path):
    with tempfile.TemporaryDirectory(prefix="beech-garden-") as directory:
        work = Path(directory).resolve()
        try:
            if path.name.endswith(".tar.gz"):
                bundle = work / "bundle"
                bundle.mkdir()
                with tarfile.open(path) as archive:
                    archive.extractall(bundle, filter="data")
                path = bundle / "beech"
            garden(path, work)
            print("Garden skill and almanac passed inside the rule and were refused outside it.")
            print("The frozen garden setup passed in a second home with a relocated Git source.")
        finally:
            for root, dirs, _ in os.walk(work):
                for name in dirs:
                    path = Path(root) / name
                    if not path.is_symlink():
                        path.chmod(path.stat().st_mode | 0o700)


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("usage: smoke-garden.py <beech executable or archive>")
    main(Path(sys.argv[1]).resolve())
