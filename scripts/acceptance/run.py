import json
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

modes = {'--dav-v2': ('apache', 'dav-v2'), '--dav-v1': ('apache', 'dav-v1'),
         '--go-dav': ('dav-v2', 'go-dav')}
servers = ('apache', 'go')
if len(sys.argv) > 1 and sys.argv[1] in modes:
    servers = modes[sys.argv.pop(1)]
    version = subprocess.check_output(['apache2', '-v'], text=True)
    httpd_version = re.search(r'Apache/([\d.]+)', version)[1]

cmdline = Path('/src/subversion/tests/cmdline')
suites = sys.argv[1:] or sorted(p.name.removesuffix('_tests.py') for p in cmdline.glob('*_tests.py'))

if not suites or len(set(suites)) != len(suites) or not all(re.fullmatch(r'\w+', s) for s in suites):
    sys.exit('Expected unique suite names, e.g. basic checkout')


def dav_command(server, addr, home):
    users = home / 'users'
    for name in ('jrandom', 'jconstant', 'JRANDOM', 'JCONSTANT', '__dumpster__'):
        password = '__loadster__' if name == '__dumpster__' else 'rayjandom'
        subprocess.run(['htpasswd', '-bs' if users.exists() else '-bcs', users, name, password],
                       check=True, stderr=subprocess.PIPE)
    if server == 'go-dav':
        work = home / 'cmdline/svn-test-work'
        # davautocheck.sh:573-581,611-619,636-747
        groups = home / 'groups'
        groups.write_text('random: jrandom\nconstant: jconstant\n')
        repos = str(work / 'repositories')
        locations = [
            dict(Prefix='/nodavroot', Mode='plain'),
            dict(Prefix='/ddt-test-work/repositories', Parent=repos, Mode='user',
                 ListParentPath=True, DenyRecursiveRoot=True),
        ]

        def authz(name, mode, parent=str(work / 'local_tmp'), **options):
            locations.append(dict(Prefix='/authz-test-work/' + name, Parent=parent,
                                  Mode=mode, ListParentPath=True, **options))

        authz('anon', 'anonymous')
        authz('in-repos-authz', 'mixed', repos, AuthzFile='^/authz')
        authz('mixed', 'mixed')
        authz('mixed-noauthwhenanon', 'no-auth-when-anonymous')
        authz('authn', 'user')
        authz('authn-anonoff', 'anonymous-off')
        authz('authn-lcuser', 'user', Lowercase=True)
        authz('authn-group', 'group', GroupFile=str(groups), Group='random')
        authz('sallrany', 'any', Header='ALLOW', Value='1')
        authz('sallrall', 'all', Header='ALLOW', Value='1')
        prefix = '/svn-test-work/repositories/'
        redirects = [dict(From=prefix + 'REDIRECT-' + kind + '-', To=prefix, Status=status)
                     for kind, status in [('PERM', 301), ('TEMP', 302)]]
        config = home / 'locations.json'
        config.write_text(json.dumps(dict(Locations=locations, Redirects=redirects)))
        return ['/out/go-dav', '--listen', addr, '--parent-path', work / 'repositories',
                '--mount-path', '/svn-test-work/repositories',
                '--location', f'/svn-test-work/local_tmp/repos=repo:{work}/local_tmp/repos',
                '--location', f'/svn-test-work/local_tmp/trojan=repo:{work}/local_tmp/trojan',
                '--locations', config, '--authz-file', work / 'authz', '--password-file', users, '--require-user']
    return ['sh', '/scripts/httpd.sh', addr, 'on' if server == 'dav-v2' else 'off']


def run(job):
    number, (server, suite) = job
    script = suite + '_tests.py'
    port = 13690 + number
    addr = f'127.0.0.1:{port}'
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp) / 'cmdline'
        shutil.copytree(cmdline, root)
        subprocess.run(['chmod', '-R', 'u+w', root], check=True)
        # Bootstrap both pristine trees locally: otherwise missing commit aborts
        # the entire file before test 1. Test operations still use the selected transport.
        actions = root / 'svntest/actions.py'
        source = actions.read_text()
        assert source.count('dump_dir, repos_url)') == 1
        actions.write_text(source.replace('dump_dir, repos_url)',
                          "dump_dir, 'file://' + os.path.abspath(repos_dir))"))
        # TestRunner.list() omits @Wimp tests even though run() executes them.
        main = root / 'svntest/main.py'
        source = main.read_text()
        omitted = 'else:\n          print(" %3d    %-5s  %s%s"'
        assert source.count(omitted) == 1
        main.write_text(source.replace(omitted, 'print(" %3d    %-5s  %s%s"'))
        # Sandbox._ensure_authz resets shared DAV rules only for explicit zero.
        args = ['python3', script, '--bin=/bin-svn', '--tools-bin=/bin-svn',
                '--parallel-instances=0']
        if server in ('apache', 'go'):
            binary = '/bin-svn/svnserve' if server == 'apache' else '/out/gosvnserve'
            cmd = [binary, '-d', '--foreground', '-r', root,
                   '--listen-host', '127.0.0.1', '--listen-port', str(port)]
            args.append('--url=svn://' + addr)
        else:
            cmd = dav_command(server, addr, Path(tmp))
            args.extend(['--url=http://' + addr, '--httpd-version=' + httpd_version])
        env = dict(os.environ, HOME=tmp, LC_ALL='C')
        log_path = Path(f'/out/{server}-{suite}.log')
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
    jobs = ((server, suite) for suite in suites for server in servers)
    data = dict(pool.map(run, enumerate(jobs)))
sys.exit(report(Path('/out'), suites, data, servers))
