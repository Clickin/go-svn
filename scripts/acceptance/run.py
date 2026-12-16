import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from report import report, results

suites = sys.argv[1:] or ('basic checkout update switch stat log blame cat info diff export prop '
                          'copy commit revert lock authz svnsync mergeinfo merge').split()

if len(set(suites)) != len(suites) or not all(re.fullmatch(r'\w+', s) for s in suites):
    sys.exit('Expected unique suite names, e.g. basic checkout')


def run(job):
    number, (server, suite) = job
    script = suite + '_tests.py'
    port = 13690 + number
    addr = f'127.0.0.1:{port}'
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp) / 'cmdline'
        shutil.copytree('/src/subversion/tests/cmdline', root)
        subprocess.run(['chmod', '-R', 'u+w', root], check=True)
        # Bootstrap both pristine trees locally: otherwise missing commit aborts
        # the entire file before test 1. Test operations still use svn://.
        actions = root / 'svntest/actions.py'
        source = actions.read_text()
        assert source.count('dump_dir, repos_url)') == 1
        actions.write_text(source.replace('dump_dir, repos_url)',
                          "dump_dir, 'file://' + os.path.abspath(repos_dir))"))
        cmd = (['/bin-svn/svnserve', '-d', '--foreground', '-r', root,
                '--listen-host', '127.0.0.1', '--listen-port', str(port)] if server == 'apache'
               else ['/out/server', '-test.run=^TestAcceptanceServer$', '-test.timeout=0'])
        env = dict(os.environ, HOME=tmp, LC_ALL='C', GOSVN_ACCEPT_ROOT=str(root), GOSVN_ACCEPT_ADDR=addr)
        log_path = Path(f'/out/{server}-{suite}.log')
        args = ['python3', script, '--bin=/bin-svn', '--tools-bin=/bin-svn', '--url=svn://' + addr]
        listing = subprocess.check_output(args + ['--list'], cwd=root, env=env, text=True)
        expected = [int(n) for n in re.findall(r'^ *(\d+) +', listing, re.M)]
        with log_path.open('wb') as log, subprocess.Popen(
                cmd, cwd=root, env=env, stdout=log, stderr=subprocess.STDOUT) as proc:
            try:
                for _ in range(100):
                    try:
                        socket.create_connection(('127.0.0.1', port), 1).close()
                        break
                    except ConnectionRefusedError:
                        time.sleep(.05)
                else:
                    raise RuntimeError(f'{server} not ready')
                result = subprocess.run(args + ['--set-log-level=INFO', '--cleanup'], cwd=root,
                                        env=env, stdout=log, stderr=subprocess.STDOUT, timeout=1800)
                if result.returncode not in (0, 1) or proc.poll() is not None:
                    raise RuntimeError(f'{server} {script} aborted')
                rows = results(log_path, suite)
                if list(rows) != expected:
                    raise RuntimeError(f'Incomplete results: {log_path}')
                print(server, script, len(rows), 'tests', flush=True)
                return (server, suite), rows
            finally:
                proc.terminate()


with ThreadPoolExecutor(4) as pool:
    jobs = ((server, suite) for suite in suites for server in ('apache', 'go'))
    data = dict(pool.map(run, enumerate(jobs)))
report(Path('/out'), suites, data)
