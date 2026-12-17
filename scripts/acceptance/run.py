import os
import re
import shutil
import subprocess
import sys
import tempfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from dav import dav_command
from report import report
from suite import execute, prepare

modes = {'--dav-v2': ('apache', 'dav-v2'), '--dav-v1': ('apache', 'dav-v1'),
         '--go-dav': ('dav-v2', 'go-dav')}
servers = ('apache', 'go')
transport = None
if sys.argv[1:2] == ['--go-client']:
    sys.argv.pop(1)
    servers = ('apache-client', 'go-client')
    transport = 'apache'
    if sys.argv[1:2] in (['--dav'], ['--local']):
        transport = 'dav-v2' if sys.argv.pop(1) == '--dav' else 'local'
    client_bin = Path('/tmp/bin-go')
    client_bin.mkdir()
    for tool in Path('/bin-svn').iterdir():
        (client_bin / tool.name).symlink_to('/out/svn' if tool.name == 'svn' else tool)
elif len(sys.argv) > 1 and sys.argv[1] in modes:
    servers = modes[sys.argv.pop(1)]
if transport == 'dav-v2' or servers in modes.values():
    version = subprocess.check_output(['apache2', '-v'], text=True)
    httpd_version = re.search(r'Apache/([\d.]+)', version)[1]

cmdline = Path('/src/subversion/tests/cmdline')
suites = sys.argv[1:] or sorted(p.name.removesuffix('_tests.py') for p in cmdline.glob('*_tests.py'))

if not suites or len(set(suites)) != len(suites) or not all(re.fullmatch(r'\w+', s) for s in suites):
    sys.exit('Expected unique suite names, e.g. basic checkout')


def run(job):
    number, (lane, suite) = job
    server = transport or lane
    script = suite + '_tests.py'
    port = 13690 + number
    addr = f'127.0.0.1:{port}'
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp) / 'cmdline'
        shutil.copytree(cmdline, root)
        subprocess.run(['chmod', '-R', 'u+w', root], check=True)
        go_client = lane == 'go-client'
        prepare(root, go_client)
        binaries = client_bin if go_client else '/bin-svn'
        # Sandbox._ensure_authz resets shared DAV rules only for explicit zero.
        args = ['python3', script, f'--bin={binaries}', '--tools-bin=/bin-svn',
                '--parallel-instances=0']
        if server == 'local':
            cmd = None
        elif server in ('apache', 'go'):
            binary = '/bin-svn/svnserve' if server == 'apache' else '/out/gosvnserve'
            cmd = [binary, '-d', '--foreground', '-r', root,
                   '--listen-host', '127.0.0.1', '--listen-port', str(port)]
            args.append('--url=svn://' + addr)
        else:
            cmd = dav_command(addr, Path(tmp), '/out/go-dav' if server == 'go-dav' else None)
            if not cmd:
                cmd = ['sh', '/scripts/httpd.sh', addr, 'on' if server == 'dav-v2' else 'off']
            args.extend(['--url=http://' + addr, '--httpd-version=' + httpd_version])
        env = dict(os.environ, HOME=tmp, LC_ALL='C')
        log_path = Path(f'/out/{lane}-{suite}.log')
        return execute(lane, suite, root, port, cmd, args, env, log_path)


with ThreadPoolExecutor(4) as pool:
    jobs = ((server, suite) for suite in suites for server in servers)
    data = dict(pool.map(run, enumerate(jobs)))
sys.exit(report(Path('/out'), suites, data, servers))
