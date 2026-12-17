from contextlib import nullcontext
import re
import socket
import subprocess
import sys
import time

from report import results


def prepare(root, go_client=False):
    # Bootstrap both pristine trees locally: otherwise missing commit aborts
    # the entire file before test 1. Test operations still use the selected transport.
    actions = root / 'svntest/actions.py'
    source = actions.read_text()
    assert source.count('dump_dir, repos_url)') == 1
    source = source.replace('dump_dir, repos_url)', 'dump_dir, Path(repos_dir).resolve().as_uri())')
    actions.write_text(source.replace('import os, shutil', 'from pathlib import Path\nimport os, shutil', 1))
    # TestRunner.list() omits @Wimp tests even though run() executes them.
    main = root / 'svntest/main.py'
    source = main.read_text()
    if go_client:
        setup = '      svntest.actions.setup_pristine_repositories()'
        assert source.count(setup) == 1
        # Only the two fixture imports need Apache; test imports use --bin.
        source = source.replace(setup, "      test_client = svntest.main.svn_binary\n"
                                "      svntest.main.svn_binary = '/bin-svn/svn'\n"
                                + setup + "\n      svntest.main.svn_binary = test_client")
    omitted = 'else:\n          print(" %3d    %-5s  %s%s"'
    assert source.count(omitted) == 1
    # Windows FileNotFoundError omits the executable name.
    if sys.platform == 'win32':
        spawn = '  p = subprocess.Popen(command,'
        assert source.count(spawn) == 1
        source = source.replace(spawn, '  if not os.path.exists(command[0]):\n'
                                '    print("Missing executable:", command[0], flush=True)\n' + spawn)
    main.write_text(source.replace(omitted, 'print(" %3d    %-5s  %s%s"'))


def execute(server, suite, root, port, cmd, args, env, log_path):
    listing = subprocess.check_output(args + ['--list'], cwd=root, env=env, text=True)
    expected = [int(n) for n in re.findall(r'^ *(\d+) +', listing, re.M)]
    with log_path.open('wb') as log, (subprocess.Popen(
            cmd, cwd=root, env=env, stdout=log, stderr=subprocess.STDOUT) if cmd else nullcontext()) as proc:
        try:
            if proc:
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
            if result.returncode not in (0, 1) or (proc and proc.poll() is not None):
                raise RuntimeError(f'{server} {suite} aborted')
            rows = results(log_path, suite)
            if list(rows) != expected:
                raise RuntimeError(f'Incomplete results: {log_path} ({len(rows)}/{len(expected)})')
            print(server, suite, len(rows), 'tests', flush=True)
            return (server, suite), rows
        finally:
            if proc:
                proc.terminate()
