import argparse
import os
import re
import shutil
import socket
import sys
import tempfile
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from report import report
from suite import execute, prepare


def run(server, binary, script, bins, out):
    suite = script.name.removesuffix('_tests.py')
    log = out / f'{server}-{suite}.log'
    # Match svn's absolute paths even when TEMP contains an 8.3 alias (RUNNER~1).
    with tempfile.TemporaryDirectory(dir=Path(tempfile.gettempdir()).resolve()) as tmp:
        root = Path(tmp) / 'cmdline'
        shutil.copytree(script.parent, root)
        prepare(root)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        cmd = [binary, '-d', '--foreground', '-r', root,
               '--listen-host', '127.0.0.1', '--listen-port', str(port)]
        args = [sys.executable, script.name, f'--bin={bins}', f'--tools-bin={bins}',
                '--parallel-instances=0', f'--url=svn://127.0.0.1:{port}']
        env = dict(os.environ, HOME=tmp, USERPROFILE=tmp, APPDATA=tmp, PYTHONUTF8='1')
        try:
            return execute(server, suite, root, port, cmd, args, env, log)
        except Exception:
            if log.exists():
                print(log.read_text(errors='replace')[-2000:], flush=True)
            raise


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--src', required=True, type=Path)
    parser.add_argument('--bin', required=True, type=Path)
    parser.add_argument('--go', type=Path, help='gosvnserve.exe; omit for Apache only')
    parser.add_argument('--out', required=True, type=Path)
    parser.add_argument('--shard', type=int, default=1)
    parser.add_argument('--shards', type=int, default=1)
    parser.add_argument('suites', nargs='*')
    options = parser.parse_args()
    cmdline = options.src / 'subversion/tests/cmdline'
    scripts = {p.name.removesuffix('_tests.py'): p for p in sorted(cmdline.glob('*_tests.py'))}
    suites = options.suites or list(scripts)
    if not suites or len(set(suites)) != len(suites) or not set(suites) <= scripts.keys():
        parser.error('Expected unique suite names, e.g. basic checkout')
    if not 1 <= options.shard <= options.shards <= len(suites):
        parser.error('Invalid shard')
    # Approximate runtime by source size, assigning the largest suites first.
    groups = [[] for _ in range(options.shards)]
    sizes = {s: scripts[s].stat().st_size for s in suites}
    for s in sorted(suites, key=sizes.get, reverse=True):
        min(groups, key=lambda g: sum(sizes[x] for x in g)).append(s)
    suites = groups[options.shard - 1]
    bins = options.bin.resolve()
    servers = {'apache': bins / 'svnserve.exe'}
    if options.go:
        servers['go'] = options.go.resolve()
    out = options.out.resolve()
    out.mkdir(parents=True, exist_ok=True)
    with ThreadPoolExecutor(2) as pool:
        jobs = [pool.submit(run, name, binary, scripts[s], bins, out)
                for s in suites for name, binary in servers.items()]
        data = dict(job.result() for job in jobs)
    for server in servers:
        counts = Counter()
        for s in sorted(suites):
            for n, (status, _, block) in data[server, s].items():
                counts[status] += 1
                missing = set(re.findall(r'^Missing executable: (.+)$', block, re.M))
                for helper in missing:
                    print(server, status, f'{s}#{n}', Path(helper).name)
                if status == 'FAIL' and not missing:
                    print(server, 'FAIL', f'{s}#{n}', block[-4000:])
        print(server, counts)
    if options.go:
        return report(out, sorted(suites), data)


if __name__ == '__main__':
    sys.exit(main())
