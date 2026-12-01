#!/usr/bin/env python3
"""Input latency and CPU of a real agent-manager binary.

Drives the binary through a PTY, injects keys, and timestamps the output that
reflects them. Sessions are a fake codex (fake_agent.py) started through the
real `agent-manager spawn` path. Everything runs under a private HOME, config
dir and TMUX_TMPDIR; no tmux command here ever names a socket outside that
directory. Linux only: CPU and memory are read from /proc.

See README.md in this directory for how to run it and what each number means.
"""
import argparse
import collections
import fcntl
import hashlib
import json
import math
import os
import pty
import random
import re
import select
import shlex
import shutil
import signal
import sqlite3
import statistics
import struct
import subprocess
import sys
import tempfile
import termios
import time
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
UID = os.getuid()
TICK = os.sysconf("SC_CLK_TCK")
LIVE_SOCKET = f"/tmp/tmux-{UID}/agentmgr"


def now_ns():
    # CLOCK_MONOTONIC, the clock the trace hook stamps Update with.
    return time.clock_gettime_ns(time.CLOCK_MONOTONIC)


def pct(values, q):
    if not values:
        return None
    ordered = sorted(values)
    if len(ordered) == 1:
        return ordered[0]
    pos = (len(ordered) - 1) * q
    lo = int(pos)
    hi = min(lo + 1, len(ordered) - 1)
    return ordered[lo] + (ordered[hi] - ordered[lo]) * (pos - lo)


def summary(ms):
    if not ms:
        return {"n": 0}
    return {"n": len(ms), "p50": round(pct(ms, 0.5), 2), "p90": round(pct(ms, 0.9), 2), "p99": round(pct(ms, 0.99), 2),
            "max": round(max(ms), 2), "min": round(min(ms), 2), "mean": round(statistics.fmean(ms), 2)}


def proc_cpu_parts(pid):
    """CPU seconds a process has used itself and those its reaped children used, or None once it is gone.

    Both come from one read: two reads a moment apart do not add up, and the
    children's share taken as a difference of them can come out negative.
    """
    try:
        fields = Path(f"/proc/{pid}/stat").read_text(encoding="utf-8").rsplit(")", 1)[1].split()
    except OSError:
        return None
    return (int(fields[11]) + int(fields[12])) / TICK, (int(fields[13]) + int(fields[14])) / TICK


def proc_cpu(pid, children=True):
    """CPU seconds a process has used, or None once it is gone; with children, also what its reaped children used."""
    parts = proc_cpu_parts(pid)
    if parts is None:
        return None
    return sum(parts) if children else parts[0]


def proc_mem_kb(pid):
    """Resident plus swapped memory of a process in kB, or None once it is gone."""
    rss = swap = 0
    try:
        for line in Path(f"/proc/{pid}/status").read_text(encoding="utf-8").splitlines():
            if line.startswith("VmRSS:"):
                rss = int(line.split()[1])
            elif line.startswith("VmSwap:"):
                swap = int(line.split()[1])
    except OSError:
        return None
    return rss + swap


def descendants(pid):
    out = []
    try:
        kids = Path(f"/proc/{pid}/task/{pid}/children").read_text(encoding="utf-8").split()
    except OSError:
        kids = []
    for kid in kids:
        out.append(int(kid))
        out.extend(descendants(int(kid)))
    return out


def system_state():
    psi = {}
    for name in ("cpu", "io", "memory"):
        try:
            first = Path(f"/proc/pressure/{name}").read_text(encoding="utf-8").splitlines()[0]
        except OSError:
            continue
        found = re.search(r"avg10=([\d.]+)", first)
        if found:
            psi[name] = float(found.group(1))
    return {"loadavg": Path("/proc/loadavg").read_text(encoding="utf-8").split()[:3], "psi_avg10": psi}


def group_of(index, names):
    """The group a live session is spawned in: the first six share the first, the rest go round the next five."""
    if index < 6 or len(names) == 1:
        return names[0]
    return names[1 + index % min(5, len(names) - 1)]


def tool(name):
    """Where a program the run needs is installed; a run without it is refused by its name."""
    found = shutil.which(name)
    if found is None:
        raise SystemExit(f"{name} is not on PATH, and the harness needs it")
    return found


UNANSWERED = "unanswered"


def live_sessions():
    """The real agentmgr sessions of whoever runs this, read-only, to show a run left them alone; None without a server, UNANSWERED from a silent one."""
    if not os.path.exists(LIVE_SOCKET):
        return None
    try:
        done = subprocess.run(["tmux", "-S", LIVE_SOCKET, "list-sessions", "-F", "#{session_name} #{session_created}"],
                              capture_output=True, text=True, env={"PATH": os.environ["PATH"]}, timeout=5, check=False)
    except subprocess.TimeoutExpired:
        # Not this run's server to wait for: the run goes on without the comparison.
        return UNANSWERED
    return sorted(done.stdout.split("\n")) if done.returncode == 0 else None


def stop_server(socket):
    """Whether the tmux server on a private socket is gone after being told to stop."""
    path = {"PATH": os.environ["PATH"]}
    try:
        if subprocess.run(["tmux", "-S", str(socket), "kill-server"], env=path, capture_output=True, timeout=20, check=False).returncode == 0:
            return True
        # Refused: a server that had already stopped refuses too, and that one no longer answers on its socket.
        return subprocess.run(["tmux", "-S", str(socket), "list-sessions"], env=path, capture_output=True, timeout=20, check=False).returncode != 0
    except subprocess.TimeoutExpired:
        return False


SCENARIOS = ("floor", "idle", "switch", "focus", "keys_quiet", "keys_bg", "keys_self", "keys_burst", "cpu_stream", "switch_bg")
# The scenarios measured over a window, which is what --signal-profile puts a profile around.
PROFILED = {"idle", "switch", "keys_quiet", "keys_bg", "keys_self", "keys_burst", "cpu_stream", "switch_bg"}


class Env:
    """A private world for one run."""

    def __init__(self, binary, keep=False):
        self.binary = str(Path(binary).resolve())
        # Short and under /tmp: a tmux socket path has about 100 bytes to live in.
        self.root = Path(tempfile.mkdtemp(prefix="aml-", dir="/tmp"))
        self.home = self.root / "h"
        self.cfg = self.root / "cfg"
        self.tm = self.root / "tm"
        self.bin = self.root / "bin"
        self.ctl = self.root / "ctl"
        self.work = self.root / "w"
        self.sockdir = self.tm / f"tmux-{UID}"
        for path in (self.home, self.cfg, self.bin, self.ctl, self.work):
            path.mkdir(parents=True)
        self.sockdir.mkdir(parents=True, mode=0o700)
        self.am_socket = self.sockdir / "agentmgr"
        self.outer_socket = self.sockdir / "outer"
        self.live_before = live_sessions()
        self.sessions = []
        try:
            self.prepare()
        except BaseException:
            # Refused, failed or interrupted part way: nobody else holds this world to take it down.
            self.close(keep=keep)
            if keep:
                print("kept", self.root, file=sys.stderr, flush=True)
            raise

    def prepare(self):
        if len(str(self.am_socket)) > 95:
            raise SystemExit("socket path too long; tmux would fall back to the default socket")
        tooldirs = {str(Path(tool(name)).parent) for name in ("tmux", "git", "python3", "ps", "sh")}
        self.env = {
            "PATH": os.pathsep.join([str(self.bin)] + sorted(tooldirs) + ["/usr/bin", "/bin"]),
            "HOME": str(self.home),
            "XDG_CONFIG_HOME": str(self.home / ".config"),
            "XDG_CACHE_HOME": str(self.home / ".cache"),
            "XDG_DATA_HOME": str(self.home / ".local/share"),
            "XDG_STATE_HOME": str(self.home / ".local/state"),
            "AGENT_MANAGER_CONFIG_DIR": str(self.cfg),
            "TMUX_TMPDIR": str(self.tm),
            "TERM": "xterm-256color",
            "LANG": "en_US.UTF-8",
            "SHELL": "/bin/sh",
            "USER": os.environ.get("USER", "user"),
            "LOGNAME": os.environ.get("USER", "user"),
            # Nothing in a run may reach the network (update and feed checks).
            "HTTPS_PROXY": "http://127.0.0.1:1", "HTTP_PROXY": "http://127.0.0.1:1",
            "https_proxy": "http://127.0.0.1:1", "http_proxy": "http://127.0.0.1:1",
            "GIT_CONFIG_GLOBAL": str(self.home / ".gitconfig"), "GIT_CONFIG_NOSYSTEM": "1",
        }
        for name in ("AM_LATENCY_PROFILE_DIR", "AM_LATENCY_PROFILE_MODE", "AM_LATENCY_TRACE"):
            if os.environ.get(name):
                self.env[name] = os.environ[name]
        wrapper = self.bin / "codex"
        wrapper.write_text(f"#!/bin/sh\nFAKE_HOME={shlex.quote(str(self.home))} FAKE_CTL_DIR={shlex.quote(str(self.ctl))} "
                           f"exec {shlex.quote(tool('python3'))} {shlex.quote(str(HERE / 'fake_agent.py'))} \"$@\"\n", encoding="utf-8")
        wrapper.chmod(0o755)
        (self.home / ".gitconfig").write_text("[user]\n\tname = Harness\n\temail = harness@example.invalid\n[init]\n\tdefaultBranch = main\n",
                                              encoding="utf-8")
        self.probe_socket_isolation()

    def probe_socket_isolation(self):
        """Prove -L resolves under our TMUX_TMPDIR before anything real starts."""
        probe = self.sockdir / "latencyprobe"
        self.run(["tmux", "-f", "/dev/null", "-L", "latencyprobe", "new-session", "-d", "-s", "probe", "sleep 20"])
        if not probe.exists():
            raise SystemExit(f"tmux -L did not land under {self.sockdir}; refusing to continue")
        self.run(["tmux", "-S", str(probe), "kill-server"], check=False)

    def run(self, argv, check=True, cwd=None, timeout=120):
        done = subprocess.run(argv, env=self.env, cwd=cwd or self.root, text=True, capture_output=True, timeout=timeout, check=False)
        if check and done.returncode != 0:
            raise RuntimeError(f"{argv!r} failed ({done.returncode}): {done.stderr.strip() or done.stdout.strip()}")
        return done.stdout

    def am(self, *argv, check=True, cwd=None):
        return self.run([self.binary, *argv], check=check, cwd=cwd)

    def tmux_am(self, *argv, check=True):
        return self.run(["tmux", "-S", str(self.am_socket), *argv], check=check)

    def tmux_outer(self, *argv, check=True):
        return self.run(["tmux", "-f", "/dev/null", "-S", str(self.outer_socket), *argv], check=check)

    def set_mode(self, session_id, mode):
        target = self.ctl / f"{session_id}.mode"
        tmp = self.ctl / f".{session_id}.tmp"
        tmp.write_text(mode + "\n", encoding="utf-8")
        os.replace(tmp, target)

    def db(self):
        return sqlite3.connect(self.cfg / "state.db", timeout=30)

    def build_workspace(self, live, groups, dead, archived, pane):
        self.am("sessions", "--json")
        repos = []
        for index in range(4):
            repo = self.work / f"repo{index}"
            repo.mkdir()
            self.run(["git", "init", "-q"], cwd=repo)
            for commit in range(3):
                (repo / f"file{commit}.txt").write_text(f"line {commit}\n" * 50, encoding="utf-8")
                self.run(["git", "add", "-A"], cwd=repo)
                self.run(["git", "commit", "-q", "-m", f"commit {commit}"], cwd=repo)
            (repo / "file0.txt").write_text("changed\n" * 60, encoding="utf-8")
            repos.append(repo)
        names = [f"g{index:02d}" for index in range(groups)]
        for index, name in enumerate(names):
            self.am("create-group", name, "--directory", str(repos[index % len(repos)]), "--json")
        with self.db() as cx:
            for key, value in (("last_seen_version", "999.0.0"), ("pane_size", f"{pane[0]}x{pane[1]}")):
                cx.execute("insert or replace into settings(key, value) values (?, ?)", (key, value))
        for index in range(live):
            reply = json.loads(self.am("spawn", "--tool", "codex", "--name", f"live{index:02d}", "--group", group_of(index, names),
                                       "--directory", str(repos[index % len(repos)]), "--json"))
            session_id = reply.get("id")
            if not session_id:
                raise RuntimeError(f"spawn answered without an id: {reply}")
            self.sessions.append(session_id)
            self.set_mode(session_id, "idle")
        if not self.am_socket.exists():
            raise SystemExit("the manager's tmux server is not on the private socket; refusing to continue")
        with self.db() as cx:
            cx.row_factory = sqlite3.Row
            template = dict(cx.execute("select * from sessions where id = ?", (self.sessions[0],)).fetchone())
            columns = list(template)
            created = template["created_at"]
            for index in range(dead + archived):
                row = dict(template)
                is_archived = index >= dead
                row.update(id=uuid.uuid4().hex[:8], name=("old" if is_archived else "dead") + f"{index:03d}",
                           status="dead", archived=1 if is_archived else 0, group_name=names[index % groups],
                           created_at=created - 100 - index, last_status_at=created - 50 - index, agent_session_id="",
                           sort_order=1000 + index)
                cx.execute(f"insert into sessions({','.join(columns)}) values ({','.join('?' * len(columns))})",
                           [row[column] for column in columns])
        return self.sessions

    def tmux_server_pid(self, socket):
        out = self.run(["tmux", "-S", str(socket), "display-message", "-p", "#{pid}"], check=False).strip()
        return int(out) if out.isdigit() else None

    def close(self, keep=False):
        """Takes the private world down; False when one of its servers could not be seen to stop."""
        # Every socket in the private directory is a server this run started,
        # the floor's included, and one left running would outlive the
        # directory its socket is in. -S with our own absolute path: never the
        # default or the live socket. A server that will not stop does not
        # keep the others from being stopped.
        stuck = [str(socket) for socket in sorted(self.sockdir.iterdir()) if socket.is_socket() and not stop_server(socket)]
        live_after = live_sessions()
        if UNANSWERED in (self.live_before, live_after):
            print("WARNING: the live agentmgr server did not answer, so whether its sessions changed during this run is not known", file=sys.stderr)
        elif live_after != self.live_before:
            print("WARNING: the live agentmgr session list changed during this run (other sessions may have been "
                  "created or closed by their owner):", file=sys.stderr)
            print("  before:", self.live_before, file=sys.stderr)
            print("  after: ", live_after, file=sys.stderr)
        if stuck:
            print(f"WARNING: the tmux server on {', '.join(stuck)} did not stop; {self.root} is left in place for it", file=sys.stderr)
            return False
        if not keep:
            shutil.rmtree(self.root, ignore_errors=True)
        return True


QUERY_REPLIES = [
    (re.compile(rb"\x1b\[0?c"), b"\x1b[?62;22c"),
    (re.compile(rb"\x1b\]10;\?(?:\x07|\x1b\\)"), b"\x1b]10;rgb:c6c6/cccc/d6d6\x1b\\"),
    (re.compile(rb"\x1b\]11;\?(?:\x07|\x1b\\)"), b"\x1b]11;rgb:0f0f/1111/1515\x1b\\"),
    (re.compile(rb"\x1b\[6n"), b"\x1b[1;1R"),
]
# One byte short of the longest query: what a read may end with when it cuts one in two.
QUERY_TAIL = 7


# What a terminal may be sent between two cells of one row without anything
# being drawn: color and attribute changes, and a character set selection.
SGR = rb"(?:\x1b\[[0-9;]*m|\x1b\([B0])*"
# The fake agent's key counter as it reaches the PTY. A tmux client in between
# draws a row a few cells at a time when it is busy, and sets the colors again
# where it picks the row back up, so a counter on screen is not always a run of
# bytes in the stream.
COUNTER = re.compile(SGR.join([rb"#", *[rb"(\d)"] * 6, rb"#"]))
MARKER = re.compile(rb"PANE=([0-9a-f]{8})=")


class Tui:
    """A program on a PTY, with its output timestamped as it arrives."""

    def __init__(self, argv, env, cols, rows, cwd, answer_queries=False, record=None):
        # Opened before the child starts: a recording that cannot be opened must not leave one running.
        self.record = open(record, "wb") if record else None
        master, slave = pty.openpty()

        def claim_tty():
            os.setsid()
            fcntl.ioctl(0, termios.TIOCSCTTY, 0)

        try:
            fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
            self.proc = subprocess.Popen(argv, stdin=slave, stdout=slave, stderr=slave, env=env, cwd=cwd,
                                         preexec_fn=claim_tty, close_fds=True)
        except BaseException:
            os.close(master)
            if self.record:
                self.record.close()
            raise
        finally:
            os.close(slave)
        self.fd = master
        os.set_blocking(master, False)
        self.out = bytearray()
        self.base = 0
        self.total = 0
        self.answer = answer_queries
        self.unanswered = b""
        self.closing = False
        self.last_output_ns = now_ns()

    @property
    def end(self):
        return self.base + len(self.out)

    def pump(self, timeout):
        """Read whatever arrives within timeout seconds; returns the arrival time of the last chunk or None."""
        deadline = time.monotonic() + timeout
        stamp = None
        while True:
            remaining = deadline - time.monotonic()
            ready, _, _ = select.select([self.fd], [], [], max(0.0, remaining))
            if not ready:
                return stamp
            try:
                chunk = os.read(self.fd, 65536)
            except BlockingIOError:
                continue
            except OSError:
                # Linux answers a read with EIO once the program has gone and its output is drained.
                chunk = b""
            if not chunk:
                if self.closing:
                    return stamp
                # Gone while it was being measured: not a quiet interval, and not a result.
                try:
                    status = str(self.proc.wait(timeout=2))
                except subprocess.TimeoutExpired:
                    status = "unknown"
                raise RuntimeError(f"the program on the PTY exited (status {status}) while it was being measured")
            stamp = now_ns()
            self.last_output_ns = stamp
            self.total += len(chunk)
            self.out += chunk
            if self.record:
                self.record.write(chunk)
            if self.answer:
                # A query may come in two reads, and the end of the last read is looked at twice: only a query
                # that this read completed is answered.
                held = self.unanswered + chunk
                for pattern, reply in QUERY_REPLIES:
                    for query in pattern.finditer(held):
                        if query.end() > len(self.unanswered):
                            os.write(self.fd, reply)
                self.unanswered = held[-QUERY_TAIL:]
            if len(self.out) > 8 << 20:
                drop = len(self.out) - (2 << 20)
                del self.out[:drop]
                self.base += drop
            if remaining <= 0:
                return stamp

    def next_chunk(self, timeout):
        """Arrival time of the one chunk read next, or None when nothing arrives within timeout seconds."""
        ready, _, _ = select.select([self.fd], [], [], max(0.0, timeout))
        return self.pump(0) if ready else None

    def send(self, data):
        os.write(self.fd, data)

    def wait_for(self, needle, since, timeout):
        """Arrival time of the chunk that completed needle at or after absolute offset since."""
        deadline = time.monotonic() + timeout
        while True:
            if self.out.find(needle, max(since - self.base, 0)) >= 0:
                return self.last_output_ns
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                return None
            ready, _, _ = select.select([self.fd], [], [], remaining)
            if ready:
                self.pump(0)

    def wait_regex(self, pattern, since, timeout, accept=lambda match: True):
        deadline = time.monotonic() + timeout
        while True:
            start = max(since - self.base, 0)
            for match in pattern.finditer(bytes(self.out[start:])):
                if accept(match):
                    return self.last_output_ns, match
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                return None, None
            ready, _, _ = select.select([self.fd], [], [], remaining)
            if ready:
                self.pump(0)

    def settle(self, quiet=1.0, limit=30.0):
        """Drain until no output arrives for quiet seconds."""
        deadline = time.monotonic() + limit
        while time.monotonic() < deadline:
            if self.pump(quiet) is None:
                return True
        return False

    def close(self):
        self.closing = True
        self.proc.terminate()
        try:
            self.proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            self.proc.wait()
        try:
            os.close(self.fd)
        except OSError:
            pass
        if self.record:
            self.record.close()


def counter_of(match):
    return int(b"".join(match.groups()))


def newest_counter(tui, since):
    """The last key counter drawn from absolute offset since on and the offset past it; None and since when there is none."""
    start = max(since - tui.base, 0)
    drawn = list(COUNTER.finditer(bytes(tui.out[start:])))
    if not drawn:
        return None, since
    return counter_of(drawn[-1]), tui.base + start + drawn[-1].end()


def type_keys(tui, count_from, n, gap, rng, timeout=3.0, key=b"x"):
    """Send n single keys, each due gap() seconds after the one before it was, whether or not that one has been echoed.

    The schedule is the workload: a program that echoes slowly is typed at
    as fast as one that echoes at once. A key is timed to the first chunk
    whose counter has reached it. The counter only goes up, so a frame that
    shows a later key's counter reflects this key too, and when two keys
    land between two frames it is the only frame this key gets. A key that
    no frame reflects within timeout seconds is missed, and the keys after
    it are sent on time all the same.

    Returns the latencies in ms, how many keys were missed, the counter
    after the last key, and (sent ns, seen ns) of each key that was timed.
    """
    latencies: list[float] = []
    sent: list[tuple[int, int]] = []
    waiting: collections.deque[tuple[int, int]] = collections.deque()
    missed = 0
    count, last = count_from, count_from + n
    limit = timeout * 1e9
    scanned = tui.end
    due = now_ns() + gap(rng) * 1e9
    while count < last or waiting:
        now = now_ns()
        if count < last and now >= due:
            count += 1
            start = now_ns()
            tui.send(key)
            waiting.append((count, start))
            # From when this key was due, not from when it went: a driver that is late once does not type the rest late.
            due = due + gap(rng) * 1e9 if count < last else math.inf
            continue
        if waiting and now - waiting[0][1] >= limit:
            waiting.popleft()
            missed += 1
            continue
        seen = tui.next_chunk(((min(due, waiting[0][1] + limit) if waiting else due) - now) / 1e9)
        if seen is None:
            continue
        shown, scanned = newest_counter(tui, scanned)
        if shown is None:
            continue
        if shown > count:
            # Every frame would then look as if it already reflected the next key.
            raise RuntimeError(f"the agent has counted {shown} keys and {count} were sent: something else is typing into it")
        while waiting and waiting[0][0] <= shown:
            _, start = waiting.popleft()
            if seen - start >= limit:
                # Read after the key's time was up, before the loop came round to give up on it.
                missed += 1
            else:
                latencies.append((seen - start) / 1e6)
                sent.append((start, seen))
    return latencies, missed, count, sent


def time_switches(tui, n, rng, shown, timeout=0.8, pause=(0.35, 0.7)):
    """Press j or k until n presses have each brought another session's pane on screen; each is timed to that pane's marker.

    Returns the latencies in ms, the presses that brought none within
    timeout seconds, how often the direction was turned, and the pane on
    screen at the end (None after a press that brought none).
    """
    latencies: list[float] = []
    missed = flips = 0
    key = b"j"
    left = None
    for _ in range(n * 4):
        if len(latencies) >= n:
            break
        tui.pump(rng.uniform(*pause))
        since = tui.end
        start = now_ns()
        tui.send(key)
        if left is None:
            seen, match = tui.wait_regex(MARKER, since, timeout, lambda found, pane=shown: found.group(1) != pane)
        else:
            # Turned round, the cursor goes back to the pane it left. A preview of the row that was given up on may
            # still come, late, and is not this press's.
            seen, match = tui.wait_regex(MARKER, since, timeout, lambda found, pane=left: found.group(1) == pane)
        if seen is None:
            # The cursor left the live rows (a group header or a dead row): turn round.
            missed += 1
            left, shown = left if shown is None else shown, None
            key = b"k" if key == b"j" else b"j"
            flips += 1
            continue
        latencies.append((seen - start) / 1e6)
        left, shown = None, match.group(1)
    return latencies, missed, flips, shown


def window_rng(seed, name):
    """The random numbers of one window: its schedule is the run's seed and its own name, whatever the windows before it drew."""
    return random.Random(f"{seed}:{name}")


def timed(ms, **more):
    """A window's latencies as its result: the summary, what else it counted, and every sample for pooling repeats."""
    return dict(summary(ms), **more, raw=[round(value, 2) for value in ms])


def floors(env, pane, keys, seed):
    """Key-to-echo of the fake agent alone on a PTY, and inside a plain tmux attach on a private socket."""
    fake = [tool("python3"), str(HERE / "fake_agent.py")]
    direct = Tui(fake, dict(env.env, FAKE_CTL_DIR=str(env.ctl), FAKE_ID="floor"), pane[0], pane[1], env.root)
    try:
        direct.settle(0.5, 10)
        lat, missed, _, _ = type_keys(direct, 0, keys, human_gap, window_rng(seed, "floor_direct"))
    finally:
        direct.close()
    measured = {"floor_direct": timed(lat, missed=missed)}
    # A floor that fails part way leaves this server to env.close, which stops every server on a private socket.
    env.run(["tmux", "-f", "/dev/null", "-S", str(env.sockdir / "floor"), "new-session", "-d", "-s", "floor",
             "-x", str(pane[0]), "-y", str(pane[1]),
             f"FAKE_CTL_DIR={shlex.quote(str(env.ctl))} FAKE_ID=floor2 exec {shlex.quote(fake[0])} {shlex.quote(fake[1])}"])
    inner = Tui(["tmux", "-f", "/dev/null", "-S", str(env.sockdir / "floor"), "attach", "-t", "floor"], env.env, pane[0], pane[1] + 1, env.root)
    try:
        inner.settle(0.5, 10)
        lat, missed, _, _ = type_keys(inner, 0, keys, human_gap, window_rng(seed, "floor_tmux"))
    finally:
        inner.close()
    measured["floor_tmux"] = timed(lat, missed=missed)
    env.run(["tmux", "-S", str(env.sockdir / "floor"), "kill-server"], check=False)
    return measured


def human_gap(rng):
    return rng.uniform(0.09, 0.26)


def burst_gap(rng):
    return rng.uniform(0.03, 0.06)


def watch_startup(tui, pid, launched, seconds):
    """Samples of (seconds since launch, own CPU s, children's CPU s) of the manager, about one a second until seconds after launch.

    The first is the launch itself, where it had used none. /proc counts
    from the start of the process, so what the manager did before the
    driver had its pid and could look is in the second sample, not lost.
    """
    samples = [(0.0, 0.0, 0.0)]
    while True:
        left = seconds - (time.monotonic() - launched)
        if left <= 0:
            return samples
        tui.pump(min(1.0, left))
        parts = proc_cpu_parts(pid)
        if parts is None:
            raise RuntimeError("the manager went away while its startup was being watched")
        samples.append((time.monotonic() - launched, *parts))


def startup_summary(samples, seconds):
    """What the manager and its children used after it started, from samples of (seconds since start, own CPU s, children's CPU s).

    Every figure is a difference of two counters over the time between
    them: a sample is not a whole second apart from the last, and the tenth
    one is not the tenth second.
    """
    def edge(at):
        return next((index for index, sample in enumerate(samples) if sample[0] >= at), len(samples) - 1)

    def share(first, last, column):
        span = samples[last][0] - samples[first][0]
        return round((samples[last][column] - samples[first][column]) * 100 / span, 1) if span > 0 else None

    ten, thirty, end = edge(10), edge(30), len(samples) - 1
    return {
        "seconds": seconds,
        "self_pct_first10": share(0, ten, 1), "children_pct_first10": share(0, ten, 2),
        "self_pct_10_30": share(ten, thirty, 1), "children_pct_10_30": share(ten, thirty, 2),
        "self_pct_after30": share(thirty, end, 1), "children_pct_after30": share(thirty, end, 2),
        "cpu_s_total": round(sum(samples[end][1:]) - sum(samples[0][1:]), 2),
        "series": [[share(index, index + 1, 1), share(index, index + 1, 2)] for index in range(end)],
        "series_at": [round(sample[0], 2) for sample in samples[1:]],
    }


class CpuWindow:
    """CPU each process used over a window, as a percentage of one core; None for one that went away in it."""

    def __init__(self, pids):
        self.pids = {name: pid for name, pid in pids.items() if pid}
        self.start = {name: proc_cpu_parts(pid) for name, pid in self.pids.items()}
        self.t0 = time.monotonic()
        self.elapsed = 0.0

    def stop(self):
        elapsed = self.elapsed = time.monotonic() - self.t0
        out = {}
        for name, begun in self.start.items():
            ended = proc_cpu_parts(self.pids[name])
            # A process that has gone has no counter left to subtract from.
            gone = begun is None or ended is None
            out[name] = None if gone else round((sum(ended) - sum(begun)) * 100 / elapsed, 2)
            if name == "manager":
                out["manager_self"] = None if gone else round((ended[0] - begun[0]) * 100 / elapsed, 2)
        return out


def cpu_and_bytes(tui, pids, seconds):
    """CPU and bytes to the terminal over about seconds of its output, both as rates over the time that really passed."""
    before = tui.total
    window = CpuWindow(pids)
    tui.pump(seconds)
    used = window.stop()
    return dict(used, bytes_per_s=round((tui.total - before) / window.elapsed))


def start_profile(pid, written, pause=time.sleep, patience=5.0):
    """Asks a build-traced.sh binary for a profile (SIGUSR1) and waits until its profiler is on.

    Returns the acknowledgement, <profile without .out>.started, which the
    binary writes once the profiler has started. The profile itself is
    there before that, and one from an earlier process of this pid may be.
    """
    before = set(written.glob(f"*-{pid}-*.started"))
    os.kill(pid, signal.SIGUSR1)
    deadline = time.monotonic() + patience
    while time.monotonic() < deadline:
        started = set(written.glob(f"*-{pid}-*.started")) - before
        if started:
            return started.pop()
        pause(0.02)
    # An ordinary binary takes the signal and does nothing with it.
    raise RuntimeError("--signal-profile was given and the binary started no profile: it is not one build-traced.sh built")


def stop_profile(pid, started, pause=time.sleep, patience=30.0):
    """Ends the profile (SIGUSR2) and waits for <profile without .out>.done, written once the profile is whole and closed."""
    os.kill(pid, signal.SIGUSR2)
    done = started.with_suffix(".done")
    deadline = time.monotonic() + patience
    while not done.exists():
        if time.monotonic() >= deadline:
            raise RuntimeError(f"the profile {started.with_suffix('.out')} was not finished {patience:g} s after it was told to stop")
        pause(0.02)


def wind_up(result, measured, tui, env, direct, keep, out_path):
    """Takes the run down and writes its result. Each step runs whatever the one before it did."""
    # A second kill must not stop the takedown the first one began, with servers still up. It is kept for the exit status.
    killed = []
    for number in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, lambda received, _frame: killed.append(received))
    try:
        try:
            if tui is not None:
                tui.closing = True
                if direct:
                    try:
                        tui.send(b"q")
                        tui.pump(1.0)
                    except OSError:
                        pass
                tui.close()
        finally:
            # A recording that will not close must not leave the servers up.
            stopped = env.close(keep=keep)
        if not stopped:
            raise RuntimeError("a private tmux server could not be seen to stop, so the run is not a finished one")
        if measured:
            # Only here, past the teardown: a run whose recording did not close is not a finished one.
            result["finished"] = time.strftime("%Y-%m-%d %H:%M:%S")
    finally:
        # A run that failed has no "finished", which is how summarize.py knows to leave it out.
        out_path.write_text(json.dumps(result, indent=1), encoding="utf-8")
        print("wrote", out_path, flush=True)
        if keep:
            print("kept", env.root, flush=True)
    if killed:
        sys.exit(128 + killed[0])


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--binary", type=Path, help="existing binary; otherwise this checkout is built once first")
    parser.add_argument("--label", help="name for this binary in results (default: the binary's file name)")
    parser.add_argument("--transport", choices=("direct", "tmux"), default="direct",
                        help="direct: the manager owns the PTY; tmux: a tmux client owns it and the manager runs in its pane")
    parser.add_argument("--cols", type=int, default=378)
    parser.add_argument("--rows", type=int, default=70)
    parser.add_argument("--live", type=int, default=12)
    parser.add_argument("--streamers", type=int, help="other sessions that stream (default: 4, or every other session when --live is under 5)")
    parser.add_argument("--groups", type=int, default=18)
    parser.add_argument("--dead", type=int, default=10)
    parser.add_argument("--archived", type=int, default=620)
    parser.add_argument("--keys", type=int, default=150)
    parser.add_argument("--switches", type=int, default=40)
    parser.add_argument("--cpu-seconds", type=float, default=20)
    parser.add_argument("--startup-seconds", type=float, default=45,
                        help="watch the manager's CPU for this long after it starts, before any other window")
    parser.add_argument("--scenarios", default=",".join(SCENARIOS), help="comma-separated, from: %(default)s")
    parser.add_argument("--out", type=Path, help="result file (default: a new file in the system temp folder)")
    parser.add_argument("--keep", action="store_true",
                        help="leave the private HOME and the run's files in place afterwards; its tmux servers are stopped either way")
    parser.add_argument("--record", action="store_true", help="save the raw terminal stream beside the result")
    parser.add_argument("--seed", type=int, default=1)
    parser.add_argument("--signal-profile", action="store_true",
                        help="send SIGUSR1/SIGUSR2 around each window (a build-traced.sh binary writes one profile per window)")
    args = parser.parse_args()
    if not sys.platform.startswith("linux"):
        raise SystemExit("this harness reads /proc for CPU and memory; it runs on Linux only")
    if args.groups < 1:
        parser.error("--groups must be at least 1")
    if args.live < 1:
        parser.error("--live must be at least 1: the dead and archived rows are copies of a live one")
    if args.streamers is None:
        args.streamers = min(4, args.live - 1)
    if not 0 <= args.streamers < args.live:
        # The focused session is not one of them, and a result has to say how many sessions really streamed.
        parser.error(f"--streamers must be from 0 to {args.live - 1}, one fewer than --live")
    if not (math.isfinite(args.cpu_seconds) and args.cpu_seconds > 0):
        parser.error("--cpu-seconds must be a finite number above 0")
    if not (math.isfinite(args.startup_seconds) and args.startup_seconds >= 0):
        parser.error("--startup-seconds must be a finite number, 0 or more")
    wanted = args.scenarios.split(",")
    unknown = [name for name in wanted if name not in SCENARIOS]
    if unknown:
        # A misspelt scenario would be a run that measured less than was asked and still counted as a repeat.
        parser.error(f"--scenarios has {', '.join(repr(name) for name in unknown)}; the scenarios are {', '.join(SCENARIOS)}")
    if args.record and args.out and args.out.suffix == ".raw":
        parser.error("--record writes the terminal stream beside the result as <out>.raw; give --out another name")
    if args.signal_profile and not os.environ.get("AM_LATENCY_PROFILE_DIR"):
        parser.error("--signal-profile needs AM_LATENCY_PROFILE_DIR, the folder a build-traced.sh binary writes its profiles to")
    if args.signal_profile and not PROFILED & set(wanted):
        parser.error(f"--signal-profile needs a scenario that has a window to profile: one of {', '.join(sorted(PROFILED))}")
    for name in ("AM_LATENCY_TRACE", "AM_LATENCY_PROFILE_DIR"):
        # The manager starts in the private directory, where a relative path would be another file.
        if os.environ.get(name):
            os.environ[name] = os.path.abspath(os.environ[name])
    # A kill of the driver has to reach the cleanup at the end, or the private tmux servers outlive it.
    for number in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, lambda received, _frame: sys.exit(128 + received))
    built = None
    try:
        if args.binary is None:
            # Built with the caller's own environment, before HOME is replaced.
            built = Path(tempfile.mkdtemp(prefix="am-latency-build-"))
            subprocess.run(["go", "build", "-o", str(built / "agent-manager"), "."], cwd=REPO, check=True)
            args.binary = built / "agent-manager"
        if args.label is None:
            args.label = "checkout" if built else args.binary.resolve().name
        measure(args, wanted)
    finally:
        if built:
            shutil.rmtree(built, ignore_errors=True)


def measure(args, wanted):
    """One run of args.binary through the scenarios in wanted, written to its result file."""
    binary = args.binary.resolve()
    result = {
        "label": args.label, "binary": str(binary), "sha256": hashlib.sha256(binary.read_bytes()).hexdigest()[:16],
        "transport": args.transport, "size": [args.cols, args.rows], "live": args.live, "streamers": args.streamers,
        "archived": args.archived, "dead": args.dead, "groups": args.groups, "keys": args.keys, "switches": args.switches,
        "startup_seconds": args.startup_seconds, "cpu_seconds": args.cpu_seconds,
        "started": time.strftime("%Y-%m-%d %H:%M:%S"), "system_before": system_state(), "scenarios": {},
        # Where a build-traced.sh binary was told to write, so a result names the trace and the profiles that go with it.
        "hooks": {name: os.environ[name] for name in ("AM_LATENCY_TRACE", "AM_LATENCY_PROFILE_DIR", "AM_LATENCY_PROFILE_MODE")
                  if os.environ.get(name)},
    }
    out_path = args.out or Path(tempfile.gettempdir()) / f"am-latency-{args.label}-{time.strftime('%m%d-%H%M%S')}-{os.getpid()}.json"
    # Made before anything starts: the recording and the result both go here.
    out_path.parent.mkdir(parents=True, exist_ok=True)
    env = Env(binary, keep=args.keep)
    tui = None
    measured = False
    try:
        result["version"] = env.am("--version").strip()
        scen = result["scenarios"]
        pane = (max(args.cols - 124, 80), args.rows - 9)

        def brief(name):
            return {field: value for field, value in scen[name].items() if field not in ("raw", "sent")}

        if "floor" in wanted:
            scen.update(floors(env, pane, args.keys, args.seed))
            print("floor", json.dumps({name: brief(name) for name in ("floor_direct", "floor_tmux")}), flush=True)

        sessions = env.build_workspace(args.live, args.groups, args.dead, args.archived, pane)
        time.sleep(2)
        record = str(out_path.with_suffix(".raw")) if args.record else None
        launched = time.monotonic()
        if args.transport == "direct":
            tui = Tui([str(binary)], env.env, args.cols, args.rows, env.root, answer_queries=True, record=record)
            manager_pid = tui.proc.pid
            outer_pid = None
        else:
            env.tmux_outer("new-session", "-d", "-s", "picker", "-x", str(args.cols), "-y", str(args.rows - 1),
                           f"exec {shlex.quote(str(binary))}")
            manager_pid = int(env.tmux_outer("display-message", "-p", "-t", "picker", "#{pane_pid}").strip())
            outer_pid = env.tmux_server_pid(env.outer_socket)
            tui = Tui(["tmux", "-f", "/dev/null", "-S", str(env.outer_socket), "attach", "-t", "picker"],
                      env.env, args.cols, args.rows, env.root, record=record)
        server_pid = env.tmux_server_pid(env.am_socket)
        pids = {"manager": manager_pid, "tmux_server": server_pid, "outer_tmux": outer_pid}
        result["pids"] = pids
        result["startup"] = startup_summary(watch_startup(tui, manager_pid, launched, args.startup_seconds), args.startup_seconds)
        print("startup", json.dumps({k: v for k, v in result["startup"].items() if k != "series"}), flush=True)
        tui.settle(1.5, 40)
        result["startup_bytes"] = tui.total
        result["tmux_server_kb_start"] = proc_mem_kb(server_pid)

        # Waiting on the PTY, so the manager is not held up by output nobody reads and one that exits is noticed.
        def profiled():
            return start_profile(manager_pid, Path(os.environ["AM_LATENCY_PROFILE_DIR"]), tui.pump) if args.signal_profile else None

        def unprofiled(started):
            if started:
                stop_profile(manager_pid, started, tui.pump)

        marks = result.setdefault("marks", [])
        count = 0

        def cpu_window(name, seconds):
            started = profiled()
            begun = now_ns()
            scen[name] = cpu_and_bytes(tui, pids, seconds)
            marks.append([name, begun, now_ns()])
            unprofiled(started)
            print(name, json.dumps(scen[name]), flush=True)

        def keys_window(name, n, gap):
            nonlocal count
            started = profiled()
            before_bytes = tui.total
            begun = now_ns()
            window = CpuWindow(pids)
            lat, missed, count, sent = type_keys(tui, count, n, gap, window_rng(args.seed, name))
            scen[name] = timed(lat, missed=missed, cpu=window.stop(), bytes_per_key=round((tui.total - before_bytes) / max(n, 1)), sent=sent)
            marks.append([name, begun, now_ns()])
            unprofiled(started)
            print(name, json.dumps(brief(name)), flush=True)

        def switch_window(name, n, start_from=None):
            started = profiled()
            begun = now_ns()
            lat, missed, flips, shown = time_switches(tui, n, window_rng(args.seed, name), start_from)
            scen[name] = timed(lat, missed=missed, flips=flips)
            marks.append([name, begun, now_ns()])
            unprofiled(started)
            print(name, json.dumps(brief(name)), flush=True)
            return shown

        if "idle" in wanted:
            cpu_window("idle_list_cpu", args.cpu_seconds)

        def land_on_live():
            for _ in range(40):
                since = tui.end
                tui.send(b"j")
                seen, match = tui.wait_regex(MARKER, since, 1.0)
                if seen:
                    return match.group(1)
            return None

        shown = land_on_live()
        tui.settle(1.0, 10)
        if "switch" in wanted:
            shown = switch_window("switch_idle", args.switches, shown) or land_on_live()
        focused = shown.decode() if shown else None
        result["focused"] = focused
        tui.settle(1.0, 10)
        if any(name in wanted for name in ("focus", "keys_quiet", "keys_bg", "keys_self", "keys_burst", "cpu_stream", "switch_bg")):
            if focused is None:
                raise RuntimeError("no live session came into the preview; cannot focus")
            enter, leave = [], []
            rng = window_rng(args.seed, "focus")
            for _ in range(8 if "focus" in wanted else 0):
                tui.pump(rng.uniform(0.5, 0.9))
                since = tui.end
                start = now_ns()
                tui.send(b"\r")
                seen = tui.wait_for("focused \u00b7".encode(), since, 3)
                if seen:
                    enter.append((seen - start) / 1e6)
                tui.pump(rng.uniform(0.5, 0.9))
                since = tui.end
                start = now_ns()
                tui.send(b"\x11")
                seen = tui.wait_for(b"quick prompt mode", since, 3)
                if seen:
                    leave.append((seen - start) / 1e6)
            if "focus" in wanted:
                scen["focus_enter"] = timed(enter)
                scen["focus_leave"] = timed(leave)
                print("focus", json.dumps({"enter": brief("focus_enter"), "leave": brief("focus_leave")}), flush=True)
            tui.pump(0.8)
            tui.send(b"\r")
            tui.settle(1.0, 10)
            # First key proves focus and finds the counter.
            since = tui.end
            tui.send(b"x")
            found, match = tui.wait_regex(COUNTER, since, 5)
            if found is None:
                raise RuntimeError("typing into the focused session produced no echo; is it focused?")
            count = counter_of(match)
            tui.settle(0.6, 5)
            others = [sid for sid in sessions if sid != focused]
            if "keys_quiet" in wanted:
                keys_window("keys_quiet", args.keys, human_gap)
                cpu_window("focus_idle_cpu", args.cpu_seconds)
            for sid in others[:args.streamers]:
                env.set_mode(sid, "stream")
            time.sleep(1.5)
            tui.pump(0.5)
            if "keys_bg" in wanted:
                keys_window("keys_bg", args.keys, human_gap)
            env.set_mode(focused, "stream")
            time.sleep(1.5)
            tui.pump(0.5)
            if "keys_self" in wanted:
                keys_window("keys_self", args.keys, human_gap)
            if "keys_burst" in wanted:
                keys_window("keys_burst", args.keys, burst_gap)
            if "cpu_stream" in wanted:
                cpu_window("focus_stream_cpu", args.cpu_seconds)
            tui.send(b"\x11")
            tui.pump(1.0)
            if "switch_bg" in wanted:
                switch_window("switch_stream", args.switches, shown)
                cpu_window("list_stream_cpu", args.cpu_seconds)
            for sid in sessions:
                env.set_mode(sid, "idle")
        result["tmux_server_kb_end"] = proc_mem_kb(server_pid)
        result["total_bytes"] = tui.total
        result["system_after"] = system_state()
        measured = True
    finally:
        wind_up(result, measured, tui, env, args.transport == "direct", args.keep, out_path)


if __name__ == "__main__":
    main()
