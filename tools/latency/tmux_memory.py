#!/usr/bin/env python3
"""Does a tmux server keep memory for commands sent the way agent-manager sends them?

Starts a private tmux server on its own socket, one 254x61 pane showing a
coloured screen (fake_agent.py), and drives it with one kind of request at a
time, sampling the server's VmRSS+VmSwap. No agent-manager involved. Linux only.

Growth is reported per 1000 of what a case does, which for most is one
request. A case that does something larger with each step (a whole attach,
capture and detach) does fewer of them in a run and is counted by those.

usage: tmux_memory.py [--rounds N] [--repeat N] [--only name,name] [--stream]
"""
import argparse
import os
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
UID = os.getuid()
STOP_WAIT = 5  # seconds a tmux or a control client gets to stop


def mem_kb(pid):
    total = 0
    for line in Path(f"/proc/{pid}/status").read_text(encoding="ascii").splitlines():
        if line.startswith(("VmRSS:", "VmSwap:")):
            total += int(line.split()[1])
    return total


class Server:
    def __init__(self, stream):
        path = os.environ["PATH"]  # before the folder, so that a start without one leaves nothing behind
        self.root = Path(tempfile.mkdtemp(prefix="aml-", dir="/tmp"))
        sockdir = self.root / f"tmux-{UID}"
        self.sock = str(sockdir / "leak")
        self.env = {"PATH": path, "HOME": str(self.root), "TMUX_TMPDIR": str(self.root), "TERM": "xterm-256color",
                    "LANG": "en_US.UTF-8", "FAKE_CTL_DIR": str(self.root), "FAKE_ID": "leak"}
        fake = f"exec python3 {shlex.quote(str(HERE / 'fake_agent.py'))}"
        try:
            sockdir.mkdir(mode=0o700)
            self.tmux("new-session", "-d", "-s", "leak", "-x", "254", "-y", "61", fake)
            (self.root / "leak.mode").write_text("stream\n" if stream else "idle\n", encoding="ascii")
            self.pid = int(self.tmux("display-message", "-p", "#{pid}").strip())
            time.sleep(1.5)
        except BaseException:
            # Interrupted or failed part way: nobody else holds this server to stop it. A stop that fails
            # is told of, and must not take the place of the error being raised.
            try:
                self.close()
            except Exception as failure:
                print(f"also: {failure}", file=sys.stderr)
            raise

    def tmux(self, *argv, check=True, timeout=None):
        done = subprocess.run(["tmux", "-f", "/dev/null", "-S", self.sock, *argv], env=self.env, capture_output=True, text=True, timeout=timeout)
        if check and done.returncode:
            raise RuntimeError(f"tmux {argv}: {done.stderr.strip()}")
        return done.stdout

    def close(self):
        # Without a socket no server was made, and there is nothing to ask. With one, the folder stays
        # unless the server is seen to be gone, because the socket in it is the only way to reach the server.
        if Path(self.sock).exists():
            self.tmux("kill-server", check=False, timeout=STOP_WAIT)
            # A server that was told to stop still answers for a moment on a busy machine.
            deadline = time.monotonic() + STOP_WAIT
            while self.tmux("list-sessions", check=False, timeout=STOP_WAIT).strip():
                if time.monotonic() > deadline:
                    raise RuntimeError(f"the tmux server on {self.sock} is still running after kill-server; its folder is kept")
                time.sleep(0.05)
        shutil.rmtree(self.root, ignore_errors=True)


class Control:
    """A control-mode client, read the way agent-manager reads one: whole reply blocks."""

    def __init__(self, server):
        self.proc = subprocess.Popen(["tmux", "-f", "/dev/null", "-S", server.sock, "-C", "attach-session", "-t", "leak"],
                                     env=server.env, stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        assert self.proc.stdin and self.proc.stdout
        self.stdin, self.stdout = self.proc.stdin, self.proc.stdout
        try:
            self.read_block()
        except BaseException:
            self.proc.kill()
            self.proc.communicate()
            raise

    def read_block(self):
        size = 0
        message: "list[bytes]" = []
        for raw in self.stdout:
            size += len(raw)
            if raw.startswith(b"%error "):
                raise RuntimeError(f"tmux refused the command: {b' '.join(message).decode(errors='replace')}")
            if raw.startswith(b"%end "):
                return size
            if not raw.startswith(b"%"):
                message.append(raw.strip())
        raise RuntimeError("control client closed")

    def command(self, text):
        self.stdin.write(text.encode() + b"\n")
        self.stdin.flush()
        return self.read_block()

    def close(self):
        # tmux holds its exit until what it has to say is read, so the output is read while waiting.
        try:
            self.proc.communicate(timeout=STOP_WAIT)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            self.proc.communicate()
            raise


# Each case does about n requests and returns how many of its own steps
# that was, which is what its growth is divided by.


def forked_capture(server, control, n):
    for _ in range(n):
        server.tmux("capture-pane", "-p", "-e", "-t", "leak:0.0")
    return n


def forked_capture_list(server, control, n):
    one = ["capture-pane", "-p", "-e", "-t", "leak:0.0", ";", "display-message", "-p", "boundary", ";"]
    calls = max(n // 8, 1)
    for _ in range(calls):
        server.tmux(*(one * 8)[:-1])
    return calls * 8


def control_capture(server, control, n):
    for _ in range(n):
        control.command("capture-pane -p -e -t leak:0.0")
    return n


def control_capture_and_state(server, control, n):
    pairs = max(n // 2, 1)
    for _ in range(pairs):
        control.command("capture-pane -p -e -t leak:0.0")
        control.command('display-message -p -t leak:0.0 "#{cursor_x},#{cursor_y},#{history_size}"')
    return pairs * 2


def control_capture_buffered(server, control, n):
    """The route for tmux 3.2-3.5a: capture into a paste buffer, have the server write it to a file, read the file."""
    path = str(server.root / "capture.out")
    for _ in range(n):
        control.command("capture-pane -e -b am_capture_probe -t leak:0.0")
        control.command(f"save-buffer -b am_capture_probe '{path}'")
        with open(path, "rb") as handle:
            handle.read()
    return n


def control_send_keys(server, control, n):
    for _ in range(n):
        control.command("send-keys -t leak:0.0 -H 78")
    return n


def control_attach_detach(server, control, n):
    """One step is a whole client: attach, one capture, detach. A twentieth as many as the other cases' requests."""
    clients = max(n // 20, 1)
    for _ in range(clients):
        client = Control(server)
        client.command("capture-pane -p -e -t leak:0.0")
        client.close()
    return clients


def forked_has_session(server, control, n):
    for _ in range(n):
        server.tmux("has-session", "-t", "leak", check=False)
    return n


def forked_list_panes(server, control, n):
    for _ in range(n):
        server.tmux("list-panes", "-a", "-F", "#{session_name} #{pane_index} #{pane_pid} #{pane_width} #{pane_height}")
    return n


def idle(server, control, n):
    """Sends nothing for about as long as n requests take, and is counted as n so its row reads against theirs."""
    time.sleep(n / 400)
    return n


CASES = {
    "idle": idle,
    "forked capture-pane": forked_capture,
    "forked capture list (8 per call)": forked_capture_list,
    "control capture-pane": control_capture,
    "control capture + display-message": control_capture_and_state,
    "control capture via buffer + file": control_capture_buffered,
    "control send-keys": control_send_keys,
    "control attach, capture, detach": control_attach_detach,
    "forked has-session": forked_has_session,
    "forked list-panes": forked_list_panes,
}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--rounds", type=int, default=2000, help="requests per run; a case with larger steps does fewer of them")
    parser.add_argument("--only", default="")
    parser.add_argument("--repeat", type=int, default=3, help="measure each case this many times in a row on one server")
    parser.add_argument("--stream", action="store_true", help="the pane streams output while the commands run")
    args = parser.parse_args()
    if args.rounds < 1 or args.repeat < 1:
        parser.error("--rounds and --repeat must be at least 1")
    # A kill has to reach the cleanup below, or the private server outlives this process.
    for number in (signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, lambda received, _frame: sys.exit(128 + received))
    wanted = [name for name in CASES if not args.only or any(part in name for part in args.only.split(","))]
    print(f"{subprocess.run(['tmux', '-V'], capture_output=True, text=True).stdout.strip()}, about {args.rounds} requests per run, "
          f"pane {'streaming' if args.stream else 'still'}")
    print(f"{'case':38s} " + " ".join(f"{'run'+str(i+1):>10s}" for i in range(args.repeat)) + "   kB per 1000   steps per run")
    for name in wanted:
        server = Server(args.stream)
        control = None
        try:
            if name.startswith("control") and "attach" not in name:
                control = Control(server)
            CASES[name](server, control, 200)  # warm allocator arenas
            time.sleep(0.5)
            grown, steps = [], 0
            for _ in range(args.repeat):
                before = mem_kb(server.pid)
                steps = CASES[name](server, control, args.rounds)
                time.sleep(0.5)
                grown.append(mem_kb(server.pid) - before)
            per_thousand = sum(grown) / len(grown) * 1000 / steps
            print(f"{name:38s} " + " ".join(f"{g:>+9d}k" for g in grown) + f"   {per_thousand:+11.0f}   {steps:13d}", flush=True)
        finally:
            # A termination signal arrives as SystemExit, and must not leave the server running.
            try:
                if control:
                    control.close()
            finally:
                server.close()


if __name__ == "__main__":
    main()
