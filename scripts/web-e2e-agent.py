#!/usr/bin/env python3
"""A deterministic scripted agent for gummi's browser end-to-end suite.

Speaks gummi's headless backend protocol (internal/agent/headless.go) on
stdio, so the engine, the workspace, its tools and the thread are all real
-- only the model's words are pre-authored. Wire it in with:

    GUMMI_AGENT=headless GUMMI_AGENT_CMD=scripts/web-e2e-agent.py gummi ...

Every turn of a session (recognised by the contract hint gummi starts it
with) adds the turn's first line to NOTES.md in the workspace and says so,
unless the turn asks for something else with a keyword:

    [ask]          asks the person "Which way?" with ask_user (Left or
                   Right) and says back what they answered.
    [ask-where]    asks where the helper lives (two options) and says back
                   "Decided with the user: <answer>"; the variants below
                   do the same.
    [ask-multi]    as [ask-where], but the question takes several answers
                   (multi_select), so a test can pick more than one.
    [ask-long]     as [ask-where], but the question is a multi-paragraph
                   text of about 1200 characters with three options, so a
                   test can prove a long question and every answer both
                   stay in reach on a phone as well as a desktop.
    [ask-many]     as [ask-long], with six answers whose details run to
                   several lines, more than a phone's question sheet holds,
                   so a test can prove the answers scroll inside it.
    [ask-gives-up] as [ask-where], but the agent's own tool call times out
                   before the person answers (GUMMI_E2E_ASK_TIMEOUT seconds,
                   default 2): it says so and ends its turn with the
                   question still open, which is what a backend whose MCP
                   client bounds a tool call does to a question nobody
                   answered in time.
    [ask-dies]     as [ask-where], but the agent process dies behind its
                   question (GUMMI_E2E_ASK_TIMEOUT seconds after asking,
                   exit 3): the backend crashed, was killed or lost its
                   connection while the person was still reading. A process
                   started later for the same session answers normally.
    [ask-spends]   as [ask-where], but the agent goes on spending while its
                   question is open (GUMMI_E2E_ASK_SPEND credits, default
                   5000), the way a model that polls or sleeps in its shell
                   waiting for the answer does: the session runs out of
                   budget behind its question.
    [edit-diff]    makes an Edit of greet.go (a changed line) and a Write of
                   notes.txt (a long new file, more than 40 lines), so a test
                   can read the diffs the page draws for them.
    [todo]         plans with TodoWrite (three items, one done, one in
                   progress); [todo-done] then marks all of them done.
    [watch]        starts a Monitor watch it leaves open, so the session
                   reads as watching once the turn is over.
    [share-files]  replies with an inline workspace image and relative and
                   absolute file links so a test can verify markdown file
                   rendering.
    [call <tool> <json args>]
                   on a line of its own: calls that gummi tool and says
                   back what it answered.
    [slow]         in the session's title, or opening a message: the reply
                   is streamed in small text deltas with a pause between
                   them (GUMMI_E2E_SLOW_SECONDS, default 6s in total), so a
                   test can watch a live turn. An interrupt frame stops the
                   stream early.

An answer that reaches a session as a turn of its own ("The answer is:
...", after its backend was replaced or gave up on the call that asked) is
said back as "Decided with the user: <answer>". Anything else -- a one-shot
such as triage, the objective auditor or the curator -- is acknowledged
with "Noted: <its first line>".

Environment:
    GUMMI_E2E_FAST=1          skip the small pacing beats (the suite sets it;
                              [slow] turns stay slow regardless)
    GUMMI_E2E_SLOW_SECONDS    total streaming time of one [slow] reply
    GUMMI_E2E_ASK_TIMEOUT     seconds before [ask-gives-up] / [ask-dies] act (2)
    GUMMI_E2E_ASK_SPEND       credits an [ask-spends] question burns (5000)
    GUMMI_E2E_AGENT_LOG       append every frame in and out to this file
"""

import json
import os
import queue
import re
import subprocess
import sys
import threading
import time

FAST = os.environ.get("GUMMI_E2E_FAST") == "1"
SLOW_SECONDS = float(os.environ.get("GUMMI_E2E_SLOW_SECONDS") or "6")
ASK_TIMEOUT = float(os.environ.get("GUMMI_E2E_ASK_TIMEOUT") or "2")
ASK_SPEND = float(os.environ.get("GUMMI_E2E_ASK_SPEND") or "5000")
LOG = os.environ.get("GUMMI_E2E_AGENT_LOG")
CREDITS = 12  # per turn; small enough that no envelope in the suite runs dry


# --------------------------------------------------------------------------
# wire
# --------------------------------------------------------------------------

def log(direction, obj):
    if not LOG:
        return
    with open(LOG, "a", encoding="utf-8") as fh:
        fh.write("%s %d %s\n" % (direction, os.getpid(), json.dumps(obj)))


def emit(obj):
    log("OUT", obj)
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()


# Frames from gummi arrive on a reader thread so a slow stream can notice an
# interrupt, and so a blocking tool call can wait for its resolve frame.
INBOX = queue.Queue()


def reader():
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            frame = json.loads(line)
        except ValueError:
            continue
        log("IN", frame)
        INBOX.put(frame)
    INBOX.put(None)  # EOF


class Interrupted(Exception):
    pass


class Closed(Exception):
    pass


# Frames that arrived while a tool call was waiting for its resolve; the
# main loop handles them next.
DEFERRED = []


def next_frame():
    if DEFERRED:
        return DEFERRED.pop(0)
    frame = INBOX.get()
    if frame is None:
        raise Closed()
    return frame


def poll_interrupt():
    """Non-blocking: raise Interrupted if gummi asked us to stop."""
    while True:
        try:
            frame = INBOX.get_nowait()
        except queue.Empty:
            return
        if frame is None:
            raise Closed()
        if frame.get("type") == "interrupt":
            raise Interrupted()
        DEFERRED.append(frame)


class TimedOut(Exception):
    pass


def call_tool(name, args, timeout=None, spend=0):
    """Invoke a gummi client tool and block until gummi resolves it.

    ask_user resolves when the person answers; the other tools resolve at
    once. The result string is returned. With a timeout the call is given
    up on after that many seconds (TimedOut), the way a backend's own MCP
    client does; gummi is not told.
    """
    call_id = "%s-%d-%d" % (name, os.getpid(), int(time.time() * 1000))
    emit({"type": "ask", "id": call_id, "name": name, "ask": args})
    if spend:
        emit({"type": "usage", "credits": spend, "input": 1000, "output": 100})
    deadline = None if timeout is None else time.time() + timeout
    while True:
        try:
            frame = INBOX.get(timeout=None if deadline is None else max(0.0, deadline - time.time()))
        except queue.Empty:
            raise TimedOut()
        if frame is None:
            raise Closed()
        kind = frame.get("type")
        if kind == "resolve" and frame.get("id") == call_id:
            return frame.get("result") or ""
        if kind == "interrupt":
            raise Interrupted()
        DEFERRED.append(frame)


# --------------------------------------------------------------------------
# narration
# --------------------------------------------------------------------------

class Turn:
    """What one turn says and does, paced by the session's scenario."""

    def __init__(self, ctx):
        self.ctx = ctx
        self.slow = "[slow]" in ctx["keywords"]
        self.quiet = False  # a played turn that named its own spend

    def beat(self, seconds=0.2):
        if self.slow:
            return  # a slow session paces its stream, not its tool calls
        if not FAST:
            time.sleep(seconds)
        poll_interrupt()

    def think(self, text):
        self.beat()
        emit({"type": "reasoning", "text": text})

    def tool(self, name, detail, call_id=None, tool_input=None):
        self.beat()
        frame = {"type": "tool", "name": name, "detail": detail, "id": call_id or ""}
        if tool_input is not None:
            frame["tool_input"] = tool_input
        emit(frame)

    def tool_result(self, call_id, name, ok=True, result=""):
        emit({"type": "tool_result", "id": call_id, "name": name, "ok": ok, "result": result})

    def say(self, text):
        """A finished assistant message. A [slow] session streams it first."""
        if self.slow:
            words = text.split(" ")
            chunks = max(8, min(40, len(words)))
            step = max(1, len(words) // chunks)
            pause = SLOW_SECONDS / chunks
            for i in range(0, len(words), step):
                emit({"type": "text", "text": " ".join(words[i:i + step]) + " "})
                time.sleep(pause)
                poll_interrupt()
        else:
            self.beat()
        emit({"type": "message", "text": text})

    def usage(self, credits=CREDITS):
        emit({"type": "usage", "credits": credits, "input": 4000, "output": 300,
              "model": self.ctx["model"]})


# --------------------------------------------------------------------------
# turns
# --------------------------------------------------------------------------

def git(workdir, *args):
    subprocess.run(["git", "-C", workdir] + list(args), check=False,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


# A [ask-long] session's question: long enough (about 1200 characters, three
# paragraphs, `\n` breaks) that it overflows the decision's cap on every
# viewport, so a test can prove the question and every answer both stay
# reachable rather than one being clipped away.
LONG_QUESTION = (
    "Before the plan is written, %s needs a decision on where its helper lives, "
    "and the three shapes on the table each cost something a one-line summary "
    "would hide.\n"
    "A new file keeps greet.go untouched: the helper and its test live beside "
    "it in their own file, so a reviewer sees one diff for one change and "
    "nothing already there shifts under them. It is the smallest diff of the "
    "three, and it is what the plan recommends.\n"
    "Extending the existing file keeps the file count down, but a second "
    "responsibility lands in greet.go and its test file grows a second "
    "concern alongside the first -- fine today, harder to read back once a "
    "third helper wants to join it.\n"
    "A shared package moves the existing greeting and the new helper into a "
    "package other sessions can import, which only pays for itself once another "
    "session is already waiting to reuse it; otherwise it is a package of one "
    "caller, indirection with nothing behind it yet.\n"
    "None of the three changes behavior or the command, and all three pass "
    "the same checks and leave the module in a state a later session can still "
    "build on cleanly -- pick the shape you want this module to keep growing in."
)


# A [call <tool> <json>] line, one tool call each (freeform_turn).
CALL_RE = re.compile(r"^\[call (\w+) (\{.*\})\]$", re.M)


def played(turn, text):
    """Plays the turn GUMMI_E2E_SCRIPT writes for this text, if any."""
    path = os.environ.get("GUMMI_E2E_SCRIPT")
    if not path:
        return False
    with open(path) as f:
        script = json.load(f)
    for key, steps in script.items():
        if key not in text:
            continue
        for i, step in enumerate(steps):
            if "tool" in step:
                call = "p%d-%d" % (len(text), i)
                turn.tool(step["tool"], step.get("detail", ""), call, step.get("input"))
                if step.get("hang"):
                    while True:
                        if next_frame().get("type") in ("interrupt", None):
                            raise Interrupted()
                time.sleep(step.get("seconds", 0))
                turn.tool_result(call, step["tool"])
            elif "call" in step:
                # a gummi tool as a real agent calls it: its answer read
                # and not said back
                time.sleep(step.get("seconds", 0))
                call_tool(step["call"], args=step["args"])
            elif "say" in step:
                turn.say(step["say"])
            elif "ask" in step:
                call_tool("ask_user", step["ask"])
            elif "usage" in step:
                turn.usage(step["usage"])
                turn.quiet = True
        return True
    return False


def freeform_turn(turn, text):
    if played(turn, text):
        return
    calls = CALL_RE.findall(text)
    if calls:
        # [call <tool> <json args>] lines: each calls one of the session's
        # gummi tools in order and says back what it answered, so a test
        # can drive schedule_propose and the rest
        said = []
        for name, args in calls:
            said.append("%s: %s" % (name, call_tool(name, args=json.loads(args)).strip()))
        turn.say("\n\n".join(said))
        return
    if "[edit-diff]" in text:
        turn.tool("Edit", "greet.go", "ff-ed1", {
            "file_path": "greet.go",
            "old_string": "func greet() {\n\treturn \"hello\"\n}",
            "new_string": "func greet() {\n\treturn \"hello, world\"\n}"})
        turn.tool_result("ff-ed1", "Edit")
        body = "".join("line %d of the new file\n" % i for i in range(1, 61))
        turn.tool("Write", "notes.txt", "ff-ed2", {"file_path": "notes.txt", "content": body})
        turn.tool_result("ff-ed2", "Write")
        turn.say("Edited greet.go and wrote notes.txt.")
        return
    if "[todo" in text:
        st = ("completed", "completed", "completed") if "[todo-done]" in text else ("completed", "in_progress", "pending")
        names = ("Read the code", "Change the helper", "Run the tests")
        turn.tool("TodoWrite", "", "ff-todo", {"todos": [
            {"content": n, "activeForm": n.replace("Change", "Changing").replace("Run", "Running").replace("Read", "Reading"), "status": s}
            for n, s in zip(names, st)]})
        turn.tool_result("ff-todo", "TodoWrite")
        turn.say("Planned.")
        return
    if "[watch]" in text:
        # a Monitor watch the turn leaves open: no result comes for it, so
        # the session reads as watching once the turn is over
        turn.tool("Monitor", "tail -f build.log", "ff-watch")
        turn.say("Watching the build; I will tell you when it breaks.")
        return
    if "[share-files]" in text:
        wd = turn.ctx["workdir"]
        turn.say(
            "Here is the preview:\n\n"
            "![preview](out/preview.png)\n\n"
            "See `notes.md` and %s/notes.md:1." % wd
        )
        return
    answered = re.search(r"^The answer is: (.*)$", text, re.M)
    if answered:
        # an answer that reaches the session as a turn of its own (its
        # backend was replaced, or gave up on the call that asked)
        turn.say("Decided with the user: %s" % answered.group(1).strip())
        return
    if any(k in text for k in SESSION_ASKS):
        session_where_ask(turn, text)
        return
    if "[ask]" in text:
        # blocks inside ask_user until the person answers, then echoes the
        # answer as the tool result's words, so a test can read them back
        answer = call_tool("ask_user", args={
            "question": "Which way?",
            "options": [{"label": "Left"}, {"label": "Right"}],
            "changes_section": "Chosen approach",
        })
        turn.say("You said: %s" % answer.strip().splitlines()[0])
        return
    wd = turn.ctx["workdir"]
    notes = os.path.join(wd, "NOTES.md")
    with open(notes, "a", encoding="utf-8") as fh:
        fh.write("- %s\n" % text.strip().splitlines()[0] if text.strip() else "- (empty)\n")
    turn.think("The ask belongs in NOTES.md, beside the others.")
    turn.tool("edit", "NOTES.md", "ff-edit")
    git(wd, "add", "--", "NOTES.md")
    turn.tool_result("ff-edit", "edit")
    turn.say("Done: noted it in NOTES.md.")


# The question variants a session can be started with: each asks where the
# helper lives, the way the retired plan stage's [ask] did, and its answer
# comes back as "Decided with the user: <answer>".
SESSION_ASKS = ("[ask-where]", "[ask-multi]", "[ask-long]", "[ask-many]", "[ask-gives-up]", "[ask-dies]", "[ask-spends]")


def session_where_ask(turn, text):
    ctx = turn.ctx
    gives_up = "[ask-gives-up]" in text
    dies = "[ask-dies]" in text
    spends = "[ask-spends]" in text
    many = "[ask-many]" in text
    long_q = "[ask-long]" in text or many
    turn.say("There are two ways to place the helper. I need you to pick one.")
    options = [
        {"label": "A new file (recommended)", "detail": "one function and its test, nothing else touched"},
        {"label": "Extend the existing file", "detail": "fewer files, noisier diff"},
    ]
    if long_q:
        options.append({"label": "A shared package", "detail": "a new package other sessions can import too"})
    if many:
        options += [{"label": label, "detail": detail} for label, detail in (
            ("Beside the command", "in cmd/, next to the one caller it has today, so it moves the day a second caller appears and not before"),
            ("In the test helpers", "only the tests use it for now; it would have to move out again the moment the command wants it"),
            ("A generated file", "written by go generate from the README's table, so the two can never drift apart, at the cost of a build step"),
        )]
    answer = call_tool("ask_user", timeout=ASK_TIMEOUT if gives_up or dies else None,
                       spend=ASK_SPEND if spends else 0, args={
        "question": (LONG_QUESTION % ctx["session"]) if long_q else "Where should %s's helper live?" % ctx["session"],
        "options": options,
        **({"multi_select": True} if "[ask-multi]" in text else {}),
    })
    turn.say("Decided with the user: %s" % answer.strip().splitlines()[0])


def chat_reply(turn, text):
    first = text.strip().splitlines()[0] if text.strip() else ""
    turn.say("Noted: %s" % first[:200])


# --------------------------------------------------------------------------
# session
# --------------------------------------------------------------------------

KEYWORDS = ("[ask-where]", "[ask-multi]", "[ask-long]", "[ask-many]", "[ask]", "[ask-gives-up]", "[ask-dies]", "[ask-spends]", "[slow]")

# A session's contract hint (engine.freeformContractHint) opens with this;
# a one-shot (triage, the objective auditor, the curator) has none.
SESSION_HINT = re.compile(r"You are working on ([A-Z]{2}-\d+), a session in the person's workspace")


def detect(frame):
    hints = "\n".join(frame.get("hints") or [])
    ctx = {
        "workdir": frame.get("workdir") or os.getcwd(),
        "model": frame.get("model") or "e2e",
        "session": "",
    }
    m = SESSION_HINT.search(hints)
    if m:
        ctx["session"] = m.group(1)
    # the scenario keywords, from the title and brief the hint quotes
    blob = hints.lower()
    ctx["keywords"] = [k for k in KEYWORDS if k in blob]
    return ctx


def handle_send(ctx, text):
    turn = Turn(ctx)
    if text.lstrip().startswith("[slow]"):
        # a line that opens with [slow] asks to be streamed slowly; one that
        # merely quotes a [slow] session's title does not
        turn.slow = True
    if ctx["session"]:
        freeform_turn(turn, text)
    else:
        chat_reply(turn, text)
    if not turn.quiet:
        turn.usage()


def main():
    threading.Thread(target=reader, daemon=True).start()
    ctx = {"session": "", "keywords": [], "workdir": os.getcwd(), "model": "e2e"}
    while True:
        frame = next_frame()
        kind = frame.get("type")
        if kind == "init":
            ctx = detect(frame)
            print("web-e2e-agent: session=%s keywords=%s" % (ctx["session"], ctx["keywords"]),
                  file=sys.stderr)
        elif kind == "send":
            try:
                handle_send(ctx, frame.get("text") or "")
            except Interrupted:
                emit({"type": "message", "text": "(stopped)"})
            except TimedOut:
                if "[ask-dies]" in ctx["keywords"]:
                    print("web-e2e-agent: dying behind an open question", file=sys.stderr)
                    sys.stderr.flush()
                    os._exit(3)
                emit({"type": "message", "text": "The ask timed out. That question is live in "
                                                 "your pane now; take your time answering it."})
            emit({"type": "idle"})
        elif kind == "interrupt":
            emit({"type": "idle"})
        # a stray resolve (for a call we stopped waiting on) is ignored


if __name__ == "__main__":
    try:
        main()
    except (BrokenPipeError, KeyboardInterrupt, Closed):
        pass
