import contextlib
import io
import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import summarize


def result(label, quiet, cpu):
    return {"label": label, "transport": "direct", "finished": "2026-01-01 00:00:00",
            "system_before": {"loadavg": ["0.10"], "psi_avg10": {"io": 0.0}},
            "startup": {"self_pct_first10": 30.0, "children_pct_first10": 20.0, "cpu_s_total": 5.0},
            "tmux_server_kb_start": 4096, "tmux_server_kb_end": 5120,
            "scenarios": {"floor_direct": {"n": 2, "p50": 0.5, "raw": [0.4, 0.6]},
                          "keys_quiet": {"n": len(quiet), "raw": quiet, "missed": 0, "bytes_per_key": 2048, "cpu": {"manager": cpu}},
                          "idle_list_cpu": {"manager": cpu, "manager_self": cpu / 2, "bytes_per_s": 1024}}}


class Summary(unittest.TestCase):
    def table(self, results):
        with tempfile.TemporaryDirectory() as folder:
            for index, data in enumerate(results):
                Path(folder, f"{index}.json").write_text(json.dumps(data), encoding="utf-8")
            Path(folder, "notes.json").write_text('{"not": "a result"}', encoding="utf-8")
            Path(folder, "null.json").write_text("null", encoding="utf-8")
            Path(folder, "cut-short.json").write_text('{"label": "main", "scenarios": {', encoding="utf-8")
            printed = io.StringIO()
            with mock.patch.object(sys, "argv", ["summarize.py", folder]), contextlib.redirect_stdout(printed):
                summarize.main()
        return printed.getvalue()

    def test_one_column_per_binary_and_repeats_are_pooled(self):
        table = self.table([result("main", [90.0], 80.0), result("main", [100.0, 110.0, 120.0], 60.0), result("fix", [10.0, 20.0], 20.0)])
        self.assertIn("| metric | fix (direct, n=1) | main (direct, n=2) |", table)
        # The median is over all four of main's keys (105), not a median of the runs' medians (100).
        self.assertIn("| typing, all quiet p50 (ms) | 15.0 | 105.0 |", table)
        self.assertIn("| CPU % list, all idle: manager + children | 20.0 | 70.0 [60.0-80.0] |", table)
        self.assertIn("| agent tmux server growth over the run (MiB) | 1.0 | 1.0 |", table)

    def test_a_floor_whose_every_key_was_missed_still_gets_a_table(self):
        missed = result("main", [90.0, 100.0], 80.0)
        missed["scenarios"]["floor_direct"] = {"n": 0, "missed": 5}
        table = self.table([missed])
        self.assertIn("| floor: plain PTY missed | 5 |", table)
        self.assertIn("| typing, all quiet p50 (ms) | 95.0 |", table)
        # No floor was measured, which is not a floor of zero.
        self.assertIn("plain-PTY floor p50 -\n", table)

    def test_a_run_that_did_not_finish_is_left_out_and_named(self):
        failed = result("main", [900.0, 1000.0], 80.0)
        del failed["finished"]
        said = io.StringIO()
        with contextlib.redirect_stderr(said):
            table = self.table([failed, result("main", [90.0, 100.0], 80.0)])
        self.assertIn("| metric | main (direct, n=1) |", table)
        self.assertIn("| typing, all quiet p50 (ms) | 95.0 |", table)
        self.assertIn("0.json: the run did not finish", said.getvalue())

    def refused(self, results):
        said = io.StringIO()
        with contextlib.redirect_stderr(said), self.assertRaises(SystemExit) as stopped:
            self.table(results)
        return str(stopped.exception), said.getvalue()

    def test_two_binaries_under_one_label_are_refused_not_pooled(self):
        before, after = result("checkout", [90.0, 100.0], 80.0), result("checkout", [10.0, 20.0], 20.0)
        before["sha256"], after["sha256"] = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
        why, said = self.refused([before, after, result("other", [1.0], 1.0)])
        self.assertIn("--label of its own", why)
        self.assertIn("the results labelled checkout (direct) are not repeats of one measurement", said)
        self.assertIn("0.json: binary aaaaaaaaaaaaaaaa", said)
        self.assertIn("1.json: binary bbbbbbbbbbbbbbbb", said)
        self.assertNotIn("other", said)

    def test_one_binary_put_through_two_workloads_is_refused_not_pooled(self):
        short, long = result("main", [90.0, 100.0], 80.0), result("main", [10.0, 20.0], 20.0)
        short.update(sha256="aaaaaaaaaaaaaaaa", keys=50, live=12)
        long.update(sha256="aaaaaaaaaaaaaaaa", keys=150, live=12)
        _, said = self.refused([short, long])
        self.assertIn("keys 50", said)
        self.assertIn("keys 150", said)

    def test_repeats_of_one_binary_and_workload_are_pooled(self):
        first, second = result("main", [90.0, 100.0], 80.0), result("main", [110.0, 120.0], 60.0)
        for run in (first, second):
            run.update(sha256="aaaaaaaaaaaaaaaa", keys=150, live=12, size=[378, 70])
        self.assertIn("| metric | main (direct, n=2) |", self.table([first, second]))

    def test_one_binary_measured_with_other_settings_is_refused_not_pooled(self):
        for field, other in (("startup_seconds", 45), ("cpu_seconds", 20), ("switches", 30)):
            short, long = result("main", [90.0, 100.0], 80.0), result("main", [10.0, 20.0], 20.0)
            short.update(sha256="aaaaaaaaaaaaaaaa", startup_seconds=20, cpu_seconds=10, switches=20)
            long.update(short, **{field: other})
            _, said = self.refused([short, long])
            self.assertIn(f"{field} {other}", said)

    def test_results_written_before_the_settings_were_recorded_still_pool(self):
        self.assertIn("| metric | main (direct, n=2) |", self.table([result("main", [90.0], 80.0), result("main", [110.0], 60.0)]))

    def test_the_scenarios_measured_are_compared_not_their_order(self):
        first, reordered = result("main", [90.0, 100.0], 80.0), result("main", [10.0, 20.0], 20.0)
        reordered["scenarios"] = dict(reversed(list(reordered["scenarios"].items())))
        self.assertIn("n=2", self.table([first, reordered]))
        fewer = result("main", [90.0], 80.0)
        del fewer["scenarios"]["idle_list_cpu"]
        _, said = self.refused([first, fewer])
        self.assertIn("scenarios floor_direct,keys_quiet", said)

    def test_the_streaming_row_names_how_many_sessions_streamed(self):
        run = result("main", [90.0, 100.0], 80.0)
        run["scenarios"]["keys_bg"] = {"n": 2, "raw": [30.0, 40.0], "missed": 0}
        run["streamers"] = 1
        table = self.table([run])
        self.assertIn("| typing, other sessions streaming p50 (ms) | 35.0 |", table)
        self.assertIn("| sessions streaming while typing | 1 |", table)

    def test_focus_samples_are_pooled_across_repeats(self):
        one, many = result("main", [90.0], 80.0), result("main", [90.0], 80.0)
        one["scenarios"]["focus_enter"] = {"n": 1, "p50": 200.0, "p99": 200.0, "raw": [200.0]}
        many["scenarios"]["focus_enter"] = {"n": 8, "p50": 10.0, "p99": 10.0, "raw": [10.0] * 8}
        # The median of the two runs' medians would be 105.
        self.assertIn("| enter focus p50 (ms) | 10.0 |", self.table([one, many]))

    def test_a_directory_with_no_finished_run_is_refused(self):
        failed = result("main", [90.0], 80.0)
        del failed["finished"]
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as stopped:
            self.table([failed])
        self.assertIn("no finished run to summarize", str(stopped.exception))

    def test_switch_timeouts_are_shown_beside_the_percentiles_only_when_there_are_some(self):
        stalled, smooth = result("main", [90.0], 80.0), result("fix", [90.0], 80.0)
        stalled["scenarios"]["switch_idle"] = {"n": 3, "raw": [20.0, 30.0, 40.0], "missed": 2, "flips": 2}
        smooth["scenarios"]["switch_idle"] = {"n": 3, "raw": [20.0, 30.0, 40.0], "missed": 0, "flips": 0}
        table = self.table([stalled, smooth])
        self.assertIn("| switch session, quiet p50 (ms) | 30.0 | 30.0 |", table)
        self.assertIn("| switch session, quiet timeouts | 0 | 2 |", table)
        self.assertNotIn("timeouts", self.table([smooth]))

    def test_the_floor_reference_is_pooled_when_every_run_kept_its_samples(self):
        few, many = result("main", [90.0], 80.0), result("main", [90.0], 80.0)
        few["scenarios"]["floor_direct"] = {"n": 1, "p50": 2.0, "raw": [2.0]}
        many["scenarios"]["floor_direct"] = {"n": 3, "p50": 0.5, "raw": [0.4, 0.5, 0.6]}
        self.assertIn("plain-PTY floor p50 0.55 ms\n", self.table([few, many]))
        del many["scenarios"]["floor_direct"]["raw"]
        self.assertIn("plain-PTY floor p50 1.25 ms\n", self.table([few, many]))

    def test_a_run_whose_server_went_away_has_no_growth_to_show(self):
        ended_early = result("main", [90.0, 100.0], 80.0)
        ended_early["tmux_server_kb_end"] = None
        whole = result("main", [90.0, 100.0], 80.0)
        self.assertIn("| agent tmux server growth over the run (MiB) | - |", self.table([ended_early]))
        self.assertIn("| agent tmux server growth over the run (MiB) | 1.0 |", self.table([ended_early, whole]))


if __name__ == "__main__":
    unittest.main()
