"""Generate .github/workflows/actions.lock while keeping the reviewed full-SHA workflows.

Copied from nao1215/embargo (scripts/lock_actions.py, PR #83). gh-actions-lock
v0.4.1 rewrites SHA `uses:` to tags and writes tag-alias keys; GitHub then
rejects every workflow with startup_failure (zero jobs) because it wants a key
that equals the SHA in the workflow. This wrapper restores the workflows and
renames only the aliases whose resolved commit equals the reviewed SHA.

Same-repository `uses: $/` steps are followed into action.yml (setup-block,
2026-11-19), and the SHA pins of in-repo action.yml files are restored too,
since the generator rewrites those to tags as well.

Usage: PYTHONDONTWRITEBYTECODE=1 lock_actions.py [REPO] [--check]
"""
import argparse
from pathlib import Path
import re
import subprocess

ROOT = Path.cwd()

USES = r'^\s*(?:-\s*)?uses:\s*[\'\"]?([^\s\'\"#]+)'


def same_repo_action_file(raw):
    """Path of the action.yml a same-repository `uses: $/...` reference runs."""
    directory = ROOT/raw[2:]
    for name in ('action.yml', 'action.yaml'):
        if (directory/name).exists():
            return directory/name
    raise ValueError(f'{raw}: no action.yml in {directory}')


def workflow_refs(originals):
    """Collect repository-level action keys; action subpaths share one pin.

    A `uses: $/` step runs this repository's own action at the workflow's
    commit, like `./`, but gh-actions-lock follows it and records the actions
    that action.yml uses under the calling workflow (the runner demands a pin
    for each of them), so they are expected there too. A composite action
    tested with `./` instead makes the runner fail on the missing pin.
    """
    result = {}
    for path, data in originals.items():
        refs = set()
        pending = re.findall(USES, data.decode(), re.M)
        followed = set()
        while pending:
            raw = pending.pop()
            if raw.startswith('./'):
                continue
            if raw.startswith('$/'):
                action = same_repo_action_file(raw)
                if action not in followed:
                    followed.add(action)
                    pending.extend(re.findall(USES, action.read_text(), re.M))
                continue
            # Reusable workflows are outside the caller's action lockfile, and
            # the SLSA generator only accepts a tag reference.
            if re.search(r'/\.github/workflows/[^/@]+\.ya?ml@', raw):
                continue
            match = re.fullmatch(r'([^/]+/[^/@]+)(?:/[^@]+)?@([0-9a-f]{40})', raw)
            if not match:
                raise ValueError(f'{path}: expected a full-SHA external reference')
            refs.add(match[1].lower()+'@'+match[2])
        result[path.relative_to(ROOT).as_posix()] = refs
    return result


def lock_sections(text):
    """Read only the pinned generator's layout and reject unknown formats."""
    if "version: 'v0.0.3'\nworkflows:\n" not in text or '\ndependencies:\n' not in text:
        raise ValueError('unsupported actions-lock layout; review the generator upgrade')
    workflows_text, dependencies_text = text.split('\ndependencies:\n', 1)
    workflows = {}
    for key, block in re.findall(r"^    '([^']+)':\n((?:        .*\n)*)", workflows_text+'\n', re.M):
        workflows[key] = set(re.findall(r"^        - '([^']+)'$", block, re.M))
    dependencies = {}
    for key, block in re.findall(r"^    '([^']+)':\n((?:        .*\n)*)", dependencies_text, re.M):
        commit = re.search(r"^        commit: 'sha1-([0-9a-f]{40})'$", block, re.M)
        if not commit or key in dependencies:
            raise ValueError(f'invalid dependency entry: {key}')
        dependencies[key] = commit[1]
    if not workflows or not dependencies:
        raise ValueError('empty or unsupported actions-lock sections')
    return workflows, dependencies


def check_exact_refs(text, expected):
    workflows, dependencies = lock_sections(text)
    # A workflow that only calls local ./ workflows is written as `[]`.
    nonempty = lambda refs: {k: v for k, v in refs.items() if v}
    if nonempty(workflows) != nonempty(expected):
        raise ValueError('lockfile workflow references differ from the full-SHA workflows')
    for refs in expected.values():
        for key in refs:
            if dependencies.get(key) != key.rsplit('@', 1)[1]:
                raise ValueError(f'lockfile lacks the exact SHA dependency: {key}')


def retain_sha_keys(text, expected):
    """Translate only aliases whose official resolution equals the reviewed SHA."""
    _, dependencies = lock_sections(text)
    aliases = {}
    duplicates = set()
    for refs in expected.values():
        for key in refs:
            repo, sha = key.rsplit('@', 1)
            matches = [name for name, commit in dependencies.items()
                       if name.rsplit('@', 1)[0] == repo and commit == sha]
            if not matches:
                raise ValueError(f'official generator did not resolve the reviewed pin: {key}')
            for name in matches:
                if name != key:
                    if key in dependencies:
                        # The same commit is also a transitive dependency
                        # already keyed by its SHA (actions/cache under
                        # trivy-action). Both entries name one commit, so the
                        # tag alias is dropped and its references renamed.
                        if len([n for n in matches if n != key]) > 1:
                            raise ValueError(f'ambiguous aliases for {key}; review the lockfile')
                        duplicates.add(name)
                    aliases[name] = key
    for name in duplicates:
        text = re.sub(r"^    '"+re.escape(name)+r"':\n(?:        .*\n)*", '', text, count=1, flags=re.M)
    # Only complete quoted keys and list entries are replaced. Metadata (ref,
    # commit, owner/repository IDs) and every transitive edge remain intact.
    text = re.sub(r"'([^']+)'", lambda m: "'"+aliases.get(m[1], m[1])+"'", text)
    check_exact_refs(text, expected)
    return text


def main(check=False):
    originals = {path: path.read_bytes() for path in (ROOT/'.github/workflows').glob('*.y*ml')}
    expected = workflow_refs(originals)
    lock = ROOT/'.github/workflows/actions.lock'
    if check:
        check_exact_refs(lock.read_text(), expected)
        print(f'exact SHA lockfile coverage: {len(expected)} workflows')
        return
    # The generator rewrites the SHA pins of in-repo action files to tags as
    # well, so action.yml is restored together with the workflows.
    actions = {path: path.read_bytes() for path in ROOT.rglob('action.y*ml')
               if '.git' not in path.parts and 'node_modules' not in path.parts}
    try:
        subprocess.run(['gh', 'actions-lock'], cwd=ROOT, check=True)
    finally:
        # v0.4.1 renders tags for SHA inputs; Scorecard still reads workflows.
        for path, data in {**originals, **actions}.items():
            path.write_bytes(data)
    lock.write_text(retain_sha_keys(lock.read_text(), expected))
    subprocess.run(['gh', 'actions-lock', '--verify'], cwd=ROOT, check=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('repo', nargs='?', default='.', help='repository root (default: current directory)')
    parser.add_argument('--check', action='store_true', help='check exact SHA coverage without writes or network')
    args = parser.parse_args()
    ROOT = Path(args.repo).resolve()
    main(check=args.check)
