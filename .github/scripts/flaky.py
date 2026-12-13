"""Report the jobs that failed in the recent runs of main.

flaky.yml runs this every morning, after the night's scheduled rounds of the
workflows below. A job that failed in some runs and passed in others is
flaky; one that failed in every run is broken. Both are listed with links to
the failed jobs, in the job summary, and the exit status is 1 when any job
failed, so the run shows red. Cancelled and skipped jobs count as neither.

Usage: PYTHONDONTWRITEBYTECODE=1 flaky.py REPO HOURS [SUMMARY]
"""
import collections
import datetime
import json
import subprocess
import sys
import urllib.parse

WORKFLOWS = ('ci.yml', 'thirdparty.yml', 'crossplatform.yml', 'platforms.yml', 'rosier.yml')
FAILED = ('failure', 'timed_out')
PASSED = ('success',)
# Jobs that only gather the result of the others; their failure is counted
# already, at the job that failed.
GATHERING = ('thirdparty ok', 'rosier ok')


def api(path):
    """Every item of a paginated GitHub API listing, read with gh."""
    out = subprocess.run(['gh', 'api', '--paginate', '--slurp', path],
                         check=True, capture_output=True, text=True).stdout
    pages = json.loads(out)
    key = 'workflow_runs' if 'workflow_runs' in pages[0] else 'jobs'
    return [item for page in pages for item in page[key]]


def tally(runs_by_workflow, jobs_of):
    """Count, per workflow and job name, the passed runs and the failed jobs.

    runs_by_workflow maps a workflow file to its completed runs; jobs_of
    returns a run's jobs. The result maps (workflow, job) to
    (passed count, [failed job URLs]).
    """
    counts = collections.defaultdict(lambda: [0, []])
    for workflow, runs in runs_by_workflow.items():
        for run in runs:
            for job in jobs_of(run):
                if job['name'] in GATHERING:
                    continue
                entry = counts[(workflow, job['name'])]
                if job['conclusion'] in PASSED:
                    entry[0] += 1
                elif job['conclusion'] in FAILED:
                    entry[1].append(job['html_url'])
    return {key: (passed, failed) for key, (passed, failed) in counts.items() if failed}


def report(failures):
    """The Markdown summary of tally's result: flaky jobs first."""
    if not failures:
        return 'No job failed on main in this window.\n'
    lines = ['| Kind | Workflow | Job | Failed | Passed | Failed jobs |', '|---|---|---|---|---|---|']
    order = sorted(failures.items(), key=lambda item: (item[1][0] == 0, item[0]))
    for (workflow, job), (passed, failed) in order:
        kind = 'flaky' if passed else 'broken'
        links = ' '.join(f'[{n}]({url})' for n, url in enumerate(failed, 1))
        lines.append(f'| {kind} | {workflow} | {job} | {len(failed)} | {passed} | {links} |')
    return '\n'.join(lines) + '\n'


def main():
    repo, hours = sys.argv[1], int(sys.argv[2])
    since = datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(hours=hours)
    created = urllib.parse.quote('>=' + since.strftime('%Y-%m-%dT%H:%M:%SZ'))
    runs = {}
    for workflow in WORKFLOWS:
        listed = api(f'repos/{repo}/actions/workflows/{workflow}/runs?branch=main&status=completed&created={created}&per_page=100')
        # Runs on main only: a pull request from a branch named main would match the branch filter.
        runs[workflow] = [r for r in listed if r['event'] in ('push', 'schedule', 'workflow_dispatch')]
    failures = tally(runs, lambda run: api(f'repos/{repo}/actions/runs/{run["id"]}/jobs?per_page=100'))
    total = sum(len(r) for r in runs.values())
    text = f'## Failed jobs on main in the last {hours} hours ({total} runs)\n\n' + report(failures)
    if len(sys.argv) > 3:
        with open(sys.argv[3], 'a', encoding='utf-8') as summary:
            summary.write(text)
    print(text)
    return 1 if failures else 0


if __name__ == '__main__':
    sys.exit(main())
