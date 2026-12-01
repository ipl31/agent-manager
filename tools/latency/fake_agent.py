#!/usr/bin/env python3
"""A stand-in for an agent CLI (codex) that agent-manager can launch.

It draws a codex-shaped full-screen TUI on the alternate screen, echoes typed
keys into a composer row, and on request streams bursty, ANSI-heavy output the
way a working agent does. Nothing here talks to a network.

Control: the file $FAKE_CTL_DIR/<session id>.mode holds "idle" or "stream".
With no id (run by hand) the file is $FAKE_CTL_DIR/default.mode.

Every input byte bumps a counter drawn in the composer row as #NNNNNN#, so a
harness can tell exactly which keystroke a frame already reflects.
"""
import os
import random
import select
import signal
import sys
import termios
import time
import tty
import zlib

ARGS = sys.argv[1:]
if "--version" in ARGS or "-V" in ARGS:
    print("codex-cli 0.172.0")
    sys.exit(0)
if ARGS and ARGS[0] in ("app-server", "mcp", "login", "exec", "completion"):
    # The model catalog and friends: answer "not available" quickly.
    sys.exit(1)

SID = os.environ.get("AGENT_MANAGER_SESSION_ID") or os.environ.get("FAKE_ID") or "default"
CTL = os.environ.get("FAKE_CTL_DIR", "/nonexistent")
MODE_FILE = os.path.join(CTL, SID + ".mode")
OUT = sys.stdout.buffer
FD_IN = sys.stdin.fileno()

WORDS = ("the of and to in is that for it as was with be by on not he this are or his from at which but have an had "
         "they you were their one all we can her has there been if more when will would who so no out up into than "
         "poller capture render frame session pane status tmux buffer cursor refresh timer goroutine channel mutex "
         "latency keystroke profile sample branch commit worktree diff hunk review prompt reply").split()


def size():
    try:
        cols, rows = os.get_terminal_size(sys.stdout.fileno())
    except OSError:
        cols, rows = 120, 40
    return max(cols, 40), max(rows, 12)


class Agent:
    def __init__(self):
        self.cols, self.rows = size()
        self.typed = ""
        self.count = 0
        self.mode = "idle"
        self.mode_mtime = None
        self.rng = random.Random(zlib.crc32(SID.encode()))
        self.stream_started = 0.0
        self.spin = 0
        self.line_open = False
        self.burst_until = 0.0
        self.pause_until = 0.0
        self.resized = False
        self.pending = bytearray()

    # ---- layout -------------------------------------------------------
    # row 1: header with a per-session marker; rows 2..R-5: transcript
    # (a scroll region); R-4: status; R-3: blank; R-2: composer; R-1: blank;
    # R: footer hints.
    @property
    def top(self):
        return 2

    @property
    def bottom(self):
        return self.rows - 5

    def w(self, s):
        self.pending += s.encode()

    def flush(self):
        if self.pending:
            try:
                OUT.write(self.pending)
                OUT.flush()
            except (BrokenPipeError, OSError):
                sys.exit(0)
            self.pending.clear()

    def full_draw(self):
        self.cols, self.rows = size()
        self.w("\x1b[?1049h\x1b[2J\x1b[r")
        self.w(f"\x1b[1;1H\x1b[1m>_ OpenAI Codex (fake)\x1b[0m  \x1b[2mPANE={SID}=\x1b[0m\x1b[K")
        self.w(f"\x1b[{self.top};{self.bottom}r")
        self.w(f"\x1b[{self.bottom};1H")
        self.line_open = False
        for _ in range(6):
            self.transcript_line(self.make_line())
        self.draw_status()
        self.draw_composer()
        self.draw_footer()

    def draw_status(self):
        row = self.rows - 4
        self.w(f"\x1b7\x1b[{row};1H")
        if self.mode == "stream":
            elapsed = int(time.monotonic() - self.stream_started)
            glyph = "•◦"[self.spin % 2]
            self.spin += 1
            self.w(f"\x1b[38;5;{39 + self.spin % 6}m{glyph}\x1b[0m \x1b[1mWorking\x1b[0m \x1b[2m({elapsed}s • esc to interrupt)\x1b[0m")
        self.w("\x1b[K\x1b8")

    def draw_composer(self):
        row = self.rows - 2
        # The prompt mark, the counter and the cursor after it stay on this row in the narrowest pane.
        tail = self.typed[-min(40, self.cols - 11):]
        if tail or self.count:
            body = f"{tail}#{self.count:06d}#"
        else:
            body = "\x1b[2mAsk Codex to do anything\x1b[0m"
        self.w(f"\x1b[{row};1H\x1b[1m›\x1b[0m {body}\x1b[K")
        # Leave the cursor where typing lands, as a real composer does.
        col = 3 + (len(tail) + 8 if (tail or self.count) else 0)
        self.w(f"\x1b[{row};{col}H")

    def draw_footer(self):
        self.w(f"\x1b7\x1b[{self.rows};1H\x1b[2m  gpt-fake medium · ~/work · 100% context left\x1b[0m\x1b[K\x1b8")

    # ---- transcript ---------------------------------------------------
    def make_line(self):
        r = self.rng
        kind = r.random()
        width = min(self.cols - 4, 200)
        if kind < 0.55:
            n = r.randint(8, max(9, width // 7))
            parts = []
            for _ in range(n):
                word = r.choice(WORDS)
                style = r.random()
                if style < 0.12:
                    parts.append(f"\x1b[1m{word}\x1b[22m")
                elif style < 0.22:
                    parts.append(f"\x1b[38;2;{r.randint(90,255)};{r.randint(90,255)};{r.randint(90,255)}m{word}\x1b[39m")
                elif style < 0.30:
                    parts.append(f"\x1b[36m`{word}`\x1b[39m")
                else:
                    parts.append(word)
            return "• " + " ".join(parts)
        if kind < 0.8:
            sign = r.choice("+-")
            colour = "48;5;22;38;5;157" if sign == "+" else "48;5;52;38;5;217"
            text = " ".join(r.choice(WORDS) for _ in range(r.randint(4, 14)))
            return f"    \x1b[2m{r.randint(1, 900):>4}\x1b[0m \x1b[{colour}m{sign} {text[:width - 12]}\x1b[0m"
        text = " ".join(r.choice(WORDS) for _ in range(r.randint(3, 10)))
        return f"  \x1b[2m└\x1b[0m \x1b[38;5;244m{text}\x1b[0m"

    def transcript_line(self, line):
        # Scroll the region by one row and write the new last row.
        self.w(f"\x1b7\x1b[{self.bottom};1H\n\x1b[{self.bottom};1H{line}\x1b[0m\x1b[K\x1b8")

    def stream_tick(self, now):
        if now >= self.burst_until and now >= self.pause_until:
            # start a new burst: 0.3-1.2 s of output, then a 0.1-0.6 s pause
            self.burst_until = now + self.rng.uniform(0.3, 1.2)
            self.pause_until = self.burst_until + self.rng.uniform(0.1, 0.6)
        if now < self.burst_until:
            for _ in range(self.rng.randint(1, 3)):
                self.transcript_line(self.make_line())
        self.draw_status()

    # ---- control ------------------------------------------------------
    def check_mode(self, now):
        try:
            st = os.stat(MODE_FILE)
        except OSError:
            return
        if st.st_mtime_ns == self.mode_mtime:
            return
        try:
            with open(MODE_FILE, encoding="utf-8") as mode:
                wanted = mode.read().strip() or "idle"
        except OSError:
            return
        # Kept only once the file was read, so one that could not be is read again.
        self.mode_mtime = st.st_mtime_ns
        if wanted == self.mode:
            return
        if wanted == "stream":
            self.stream_started = now
            self.burst_until = 0.0
            self.pause_until = 0.0
        else:
            stamp = time.strftime("%H:%M")
            self.transcript_line("")
            self.transcript_line(f"  \x1b[2mWorked for {int(now - self.stream_started)}s · {stamp}\x1b[0m")
        self.mode = wanted
        self.draw_status()

    def on_input(self, data):
        for byte in data:
            self.count += 1
            if byte in (10, 13):
                if self.typed:
                    self.transcript_line(f"\x1b[1m›\x1b[0m {self.typed[:self.cols - 4]}")
                self.typed = ""
            elif byte in (8, 127):
                self.typed = self.typed[:-1]
            elif byte == 3:
                raise KeyboardInterrupt
            elif 32 <= byte < 127:
                self.typed += chr(byte)
        self.draw_composer()

    def run(self):
        signal.signal(signal.SIGWINCH, lambda *_: setattr(self, "resized", True))
        self.full_draw()
        self.flush()
        next_tick = time.monotonic()
        next_ctl = 0.0
        while True:
            now = time.monotonic()
            timeout = max(0.0, min(next_tick, next_ctl) - now) if self.mode == "stream" else max(0.0, next_ctl - now)
            ready, _, _ = select.select([FD_IN], [], [], timeout)
            now = time.monotonic()
            if self.resized:
                self.resized = False
                self.full_draw()
            if ready:
                data = os.read(FD_IN, 4096)
                if not data:
                    return
                self.on_input(data)
            if now >= next_ctl:
                self.check_mode(now)
                next_ctl = now + 0.1
            if self.mode == "stream" and now >= next_tick:
                self.stream_tick(now)
                next_tick = now + self.rng.uniform(0.05, 0.12)
            self.flush()


def write_rollout():
    """Leave the session_meta record a real codex writes, so the manager binds a conversation id and stops looking."""
    home = os.environ.get("FAKE_HOME")
    if not home:
        return
    import json
    import uuid
    stamp = time.gmtime()
    day = os.path.join(home, ".codex", "sessions", time.strftime("%Y/%m/%d", stamp))
    os.makedirs(day, exist_ok=True)
    session = str(uuid.uuid4())
    path = os.path.join(day, f"rollout-{time.strftime('%Y-%m-%dT%H-%M-%S', stamp)}-{session}.jsonl")
    with open(path, "w", encoding="utf-8") as out:
        out.write(json.dumps({"timestamp": time.strftime("%Y-%m-%dT%H:%M:%S.000Z", stamp), "type": "session_meta",
                              "payload": {"session_id": session, "id": session, "cwd": os.getcwd(),
                                          "originator": "codex-tui", "cli_version": "0.172.0"}}) + "\n")


def main():
    if not sys.stdin.isatty():
        sys.exit(1)
    write_rollout()
    saved = termios.tcgetattr(FD_IN)
    agent = Agent()
    try:
        tty.setraw(FD_IN)
        agent.run()
    except KeyboardInterrupt:
        pass
    finally:
        termios.tcsetattr(FD_IN, termios.TCSADRAIN, saved)
        try:
            OUT.write(b"\x1b[r\x1b[?1049l")
            OUT.flush()
        except OSError:
            pass


if __name__ == "__main__":
    main()
