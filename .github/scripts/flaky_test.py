"""Offline tests of flaky.py's counting and report."""
import unittest

import flaky


def job(name, conclusion, url=''):
    return {'name': name, 'conclusion': conclusion, 'html_url': url}


class TallyTest(unittest.TestCase):
    def test_counts_failed_and_passed_runs_of_each_job(self):
        jobs = {
            1: [job('linux', 'success'), job('macos', 'failure', 'u1'), job('thirdparty ok', 'failure')],
            2: [job('linux', 'success'), job('macos', 'success'), job('windows', 'cancelled')],
            3: [job('linux', 'timed_out', 'u3'), job('macos', 'skipped')],
        }
        runs = {'ci.yml': [{'id': 1}, {'id': 2}, {'id': 3}]}
        got = flaky.tally(runs, lambda run: jobs[run['id']])
        self.assertEqual(got, {('ci.yml', 'linux'): (2, ['u3']), ('ci.yml', 'macos'): (1, ['u1'])})

    def test_keeps_workflows_apart(self):
        runs = {'ci.yml': [{'id': 1}], 'platforms.yml': [{'id': 2}]}
        got = flaky.tally(runs, lambda run: [job('e2e', 'failure', str(run['id']))])
        self.assertEqual(got, {('ci.yml', 'e2e'): (0, ['1']), ('platforms.yml', 'e2e'): (0, ['2'])})


class ReportTest(unittest.TestCase):
    def test_lists_flaky_jobs_before_broken_ones(self):
        text = flaky.report({('ci.yml', 'a'): (0, ['u1']), ('ci.yml', 'b'): (3, ['u2', 'u3'])})
        rows = [line for line in text.splitlines() if line.startswith('| flaky') or line.startswith('| broken')]
        self.assertEqual(rows, [
            '| flaky | ci.yml | b | 2 | 3 | [1](u2) [2](u3) |',
            '| broken | ci.yml | a | 1 | 0 | [1](u1) |',
        ])

    def test_says_so_when_nothing_failed(self):
        self.assertEqual(flaky.report({}), 'No job failed on main in this window.\n')


if __name__ == '__main__':
    unittest.main()
