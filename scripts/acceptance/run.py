import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from report import report
from suite import execute, prepare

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
        prepare(root)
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
        return execute(server, suite, root, port, cmd, args, env, log_path)


with ThreadPoolExecutor(4) as pool:
    jobs = ((server, suite) for suite in suites for server in servers)
    data = dict(pool.map(run, enumerate(jobs)))
sys.exit(report(Path('/out'), suites, data, servers))
