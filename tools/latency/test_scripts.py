import json
import os
import shlex
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent


def run(script, *argv, cwd=None, env=None):
    return subprocess.run(["sh", str(HERE / script), *argv], cwd=cwd, env=env, capture_output=True, text=True)


class Compare(unittest.TestCase):
    def test_two_binaries_of_one_name_are_refused_before_anything_runs(self):
        with tempfile.TemporaryDirectory() as folder:
            results = Path(folder, "results")
            done = run("compare.sh", str(results), "direct", "1", "/tmp/base/agent-manager", "/tmp/change/agent-manager")
            self.assertEqual(done.returncode, 2)
            self.assertIn("more than one binary is named agent-manager", done.stderr)
            self.assertFalse(results.exists(), "a results directory was made for a comparison that was refused")

    def test_a_run_that_fails_is_reported_summed_past_and_fails_the_comparison(self):
        with tempfile.TemporaryDirectory() as folder:
            # The script beside a driver that fails for one binary and a table that says it was reached.
            shutil.copy(HERE / "compare.sh", folder)
            Path(folder, "latency.py").write_text(
                "import sys\n"
                "binary = sys.argv[sys.argv.index('--binary') + 1]\n"
                "print('ran', binary)\n"
                "sys.exit(1 if 'bad' in binary else 0)\n")
            Path(folder, "summarize.py").write_text("print('the table')\n")
            results = Path(folder, "results")
            done = subprocess.run(["sh", str(Path(folder, "compare.sh")), str(results), "direct", "1", "/tmp/am-good", "/tmp/am-bad"],
                                  env=dict(os.environ, LATENCY_FLAGS=""), capture_output=True, text=True)
            self.assertEqual(done.returncode, 1, done.stdout + done.stderr)
            self.assertIn("done   am-good direct 1", done.stdout)
            self.assertIn("FAILED am-bad direct 1", done.stdout)
            self.assertIn("the table", done.stdout)
            self.assertIn("ran /tmp/am-bad", Path(results, "am-bad-direct-1.log").read_text())

    def test_a_comparison_in_which_no_run_finished_prints_no_table(self):
        with tempfile.TemporaryDirectory() as folder:
            shutil.copy(HERE / "compare.sh", folder)
            Path(folder, "latency.py").write_text("import sys\nsys.exit(1)\n")
            Path(folder, "summarize.py").write_text("print('the table')\n")
            done = subprocess.run(["sh", str(Path(folder, "compare.sh")), str(Path(folder, "results")), "direct", "1", "/tmp/am-bad"],
                                  env=dict(os.environ, LATENCY_FLAGS=""), capture_output=True, text=True)
            self.assertEqual(done.returncode, 1, done.stdout + done.stderr)
            self.assertIn("FAILED am-bad direct 1", done.stdout)
            self.assertNotIn("the table", done.stdout)
            self.assertIn("nothing to compare", done.stderr)

    def test_a_repeat_count_below_one_is_refused_before_anything_runs(self):
        for repeats in ("0", "-1", "00", "two", ""):
            with self.subTest(repeats=repeats), tempfile.TemporaryDirectory() as folder:
                results = Path(folder, "results")
                done = run("compare.sh", str(results), "direct", repeats, "/tmp/am-base")
                self.assertEqual(done.returncode, 2, done.stdout + done.stderr)
                self.assertIn("at least 1", done.stderr)
                self.assertFalse(results.exists(), "a results directory was made for a comparison that was refused")

    def test_extra_flags_that_would_rename_a_run_are_refused_before_anything_runs(self):
        for flags in ("--label release", "--keys 5 --lab=release", "--out /tmp/one.json", "--seed 9", "--binary /tmp/other", "--transport tmux"):
            with self.subTest(flags=flags), tempfile.TemporaryDirectory() as folder:
                results = Path(folder, "results")
                done = run("compare.sh", str(results), "direct", "1", "/tmp/am-base", "/tmp/am-change",
                           env=dict(os.environ, LATENCY_FLAGS=flags))
                self.assertEqual(done.returncode, 2, done.stdout + done.stderr)
                self.assertIn("are set by this script for each run", done.stderr)
                self.assertFalse(results.exists(), "a results directory was made for a comparison that was refused")

    def test_extra_flags_reach_the_driver_ahead_of_the_ones_that_name_the_run(self):
        with tempfile.TemporaryDirectory() as folder:
            shutil.copy(HERE / "compare.sh", folder)
            Path(folder, "latency.py").write_text("import json, sys\nprint(json.dumps(sys.argv[1:]))\n")
            Path(folder, "summarize.py").write_text("print('the table')\n")
            results = Path(folder, "results")
            done = subprocess.run(["sh", str(Path(folder, "compare.sh")), str(results), "direct", "1", "/tmp/am-base"],
                                  env=dict(os.environ, LATENCY_FLAGS="--keys 5 --scenarios idle,keys_quiet"), capture_output=True, text=True)
            self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
            given = json.loads(Path(results, "am-base-direct-1.log").read_text())
            self.assertEqual(given[:4], ["--keys", "5", "--scenarios", "idle,keys_quiet"])
            self.assertEqual(given[given.index("--label") + 1], "am-base")

    def test_too_few_arguments_print_the_usage(self):
        done = run("compare.sh", "/tmp/results", "direct", "1")
        self.assertEqual(done.returncode, 2)
        self.assertIn("usage:", done.stderr)


class BuildTraced(unittest.TestCase):
    """The script as a copy in a small tree of its own, with a go on PATH that keeps what it was asked to build."""

    UPDATE = "func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {"
    FRAME = "func (m *Model) prepareFrame() {"

    def build(self, output, update=UPDATE, frame=FRAME):
        root = Path(tempfile.mkdtemp(prefix="aml-test-"))
        self.addCleanup(shutil.rmtree, root, ignore_errors=True)
        tools = root / "it's a checkout" / "tools" / "latency"
        tools.mkdir(parents=True)
        self.repo = tools.parent.parent
        shutil.copy(HERE / "build-traced.sh", tools)
        (self.repo / "internal/ui").mkdir(parents=True)
        (self.repo / "internal/ui/updates.go").write_text(f"package ui\n\n{update}\n}}\n")
        (self.repo / "internal/ui/frame_adapter.go").write_text(f"package ui\n\n{frame}\n}}\n")
        self.kept = root / "kept"
        stub = root / "stub"
        stub.mkdir()
        # An interpreter in a folder with a space in its name, which a shebang line could not name.
        python = root / "my python" / "python3"
        python.parent.mkdir()
        python.symlink_to(sys.executable)
        (stub / "go").write_text(f'#!/bin/sh\nexec {shlex.quote(str(python))} "$(dirname "$0")/go.py" "$@"\n')
        (stub / "go.py").write_text(
            "import json, pathlib, sys\n"
            f"kept = pathlib.Path({str(self.kept)!r})\n"
            "kept.mkdir()\n"
            "replaced = json.load(open(sys.argv[sys.argv.index('-overlay') + 1]))['Replace']\n"
            "(kept / 'argv.json').write_text(json.dumps(sys.argv[1:]))\n"
            "(kept / 'overlay.json').write_text(json.dumps(replaced))\n"
            "for target, source in replaced.items():\n"
            "    if source.endswith('.go'):\n"
            "        (kept / pathlib.Path(target).name).write_text(open(source).read())\n")
        (stub / "go").chmod(0o755)
        self.caller = root / "caller"
        self.caller.mkdir()
        env = dict(os.environ, PATH=str(stub) + os.pathsep + os.environ["PATH"])
        return subprocess.run(["sh", str(tools / "build-traced.sh"), *output], cwd=self.caller, env=env, capture_output=True, text=True)

    def test_no_argument_prints_the_usage(self):
        done = self.build([])
        self.assertEqual(done.returncode, 2)
        self.assertIn("usage:", done.stderr)
        self.assertFalse(self.kept.exists(), "something was built without an output to build it to")

    def test_a_relative_output_in_a_folder_not_yet_made_is_built_where_the_caller_stands(self):
        done = self.build(["out/bin/agent-manager"])
        self.assertEqual(done.returncode, 0, done.stderr)
        arguments = json.loads((self.kept / "argv.json").read_text())
        self.assertEqual(arguments[arguments.index("-o") + 1], str(self.caller / "out/bin/agent-manager"))
        # The checkout's path holds an apostrophe and a space, and the overlay still names its files.
        replaced = json.loads((self.kept / "overlay.json").read_text())
        hooks = self.repo / "tools/latency/hooks"
        self.assertEqual(replaced[str(self.repo / "latency_profile_hook.go")], str(hooks / "profile.go.in"))
        self.assertEqual(replaced[str(self.repo / "internal/ui/latency_trace_hook.go")], str(hooks / "trace.go.in"))
        self.assertEqual(set(replaced), {str(self.repo / name) for name in (
            "latency_profile_hook.go", "internal/ui/latency_trace_hook.go", "internal/ui/frame_adapter.go", "internal/ui/updates.go")})
        # What is compiled in place of the two files has the real functions under the names the hooks call.
        self.assertIn("func (m *Model) updateInner(msg tea.Msg) (tea.Model, tea.Cmd) {", (self.kept / "updates.go").read_text())
        self.assertIn("func (m *Model) prepareFrameInner() {", (self.kept / "frame_adapter.go").read_text())

    def test_a_declaration_that_has_moved_stops_the_build_and_says_so(self):
        done = self.build(["out/agent-manager"], update="func (m *Model) Update(message tea.Msg) (tea.Model, tea.Cmd) {")
        self.assertEqual(done.returncode, 1)
        self.assertIn("no longer declared", done.stderr)
        self.assertFalse(self.kept.exists(), "the build went ahead without the hook's Update to wrap")


if __name__ == "__main__":
    unittest.main()
