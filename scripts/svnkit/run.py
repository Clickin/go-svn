"""Run the same jsvn workflow twice, with only the server changed."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import socket
import subprocess
import sys
import time


ADMIN = '/bin-svn/svnadmin'
ADDR = '127.0.0.1:8369'
ROOT = Path('/tmp/work')


def seed():
    Path('tree/trunk').mkdir(parents=True)
    Path('tree/trunk/file').write_text('first\n')
    Path('tree/libs').mkdir()
    Path('tree/libs/lib').write_text('external\n')
    Path('tree/private').mkdir()
    Path('tree/private/secret').write_text('hidden\n')
    subprocess.run([ADMIN, 'create', 'seed'], check=True)
    subprocess.run(['/bin-svn/svn', 'import', '-q', 'tree', 'file:///tmp/seed',
                    '--username', 'alice', '-m', 'initial import'], check=True)
    Path('seed/conf/svnserve.conf').write_text(
        '[general]\nanon-access = none\nauth-access = write\npassword-db = passwd\nauthz-db = authz\n')
    Path('seed/conf/passwd').write_text('[users]\nalice = test\nbob = test\n')
    Path('seed/conf/authz').write_text('[/]\n$authenticated = rw\n[/private]\n* =\n')
    hook = Path('seed/hooks/pre-revprop-change')
    hook.write_text('#!/bin/sh\nexit 0\n')
    hook.chmod(0o755)
    Path('users').touch()
    for user in ['alice', 'bob']:
        subprocess.run(['htpasswd', '-bs', 'users', user, 'test'], check=True)


def command(lane, server):
    if lane == 'svn':
        return ['/bin-svn/svnserve' if server == 'apache' else '/out/gosvnserve',
                '-d', '--foreground', '-r', ROOT, '--listen-port', '8369']
    v2 = lane == 'dav-v2'
    if server == 'go':
        return ['/out/gosvn-httpd', '-listen', ADDR, '-mount-path', '/repo',
                '-root-path', ROOT / 'repo', '-authz-file', ROOT / 'repo/conf/authz',
                '-password-file', '/tmp/users', '-require-user'] + ([] if v2 else ['-disable-v2'])
    mods = 'mpm_event mime dav auth_basic authn_core authn_file authz_core authz_user'
    with open('httpd.conf', 'w') as conf:
        for mod in mods.split():
            print(f'LoadModule {mod}_module /usr/lib/apache2/modules/mod_{mod}.so', file=conf)
        print(f'''LoadModule dav_svn_module /src/subversion/mod_dav_svn/.libs/mod_dav_svn.so
LoadModule authz_svn_module /src/subversion/mod_authz_svn/.libs/mod_authz_svn.so
ServerRoot {ROOT}
DefaultRuntimeDir {ROOT}
ServerName localhost
Listen {ADDR}
PidFile {ROOT}/httpd.pid
ErrorLog /dev/stderr
CustomLog /dev/stderr "%r %s"
TypesConfig /etc/mime.types
<Location /repo>
 DAV svn
 SVNPath {ROOT}/repo
 SVNAdvertiseV2Protocol {'on' if v2 else 'off'}
 AuthType Basic
 AuthName "Subversion Repository"
 AuthUserFile /tmp/users
 Require valid-user
 AuthzSVNAccessFile {ROOT}/repo/conf/authz
</Location>''', file=conf)
    return ['apache2', '-DFOREGROUND', '-f', ROOT / 'httpd.conf']


def scenario(lane, out):
    url = ('svn' if lane == 'svn' else 'http') + '://' + ADDR + '/repo'
    opts = '-XX:TieredStopAtLevel=1'
    if lane == 'dav-v2':
        opts += ' -Dsvnkit.http.httpV2Enabled=true'
    env = dict(os.environ, JAVA_OPTS=opts)
    records = []

    def run(*args, user='alice', password='test', fail=False):
        p = subprocess.run(['/bin-jsvn/svn', *args, '--non-interactive', '--no-auth-cache',
                            '--username', user, '--password', password], env=env,
                           capture_output=True, text=True, timeout=90)
        records.append(dict(args=args, user=user, expected=int(fail), code=p.returncode,
                            stdout=p.stdout, stderr=p.stderr))
        with (out / 'steps.jsonl').open('a') as f:
            print(json.dumps(records[-1]), file=f)
        if p.returncode != int(fail):
            print(out, args, p.returncode, p.stdout, p.stderr, flush=True)
        if args[0] == 'log':
            records[-1]['stdout'] = re.sub(r'\d{4}-\d\d-\d\d \d\d:\d\d:\d\d [+-]\d{4} \([^)]+\)',
                                           'DATE', p.stdout)

    run('ls', url, password='wrong', fail=True)
    run('cat', url + '/private/secret', fail=True)
    run('checkout', url + '/trunk', 'wc')
    run('checkout', url + '/trunk', 'peer', user='bob')
    run('copy', url + '/trunk', url + '/branch', '-m', 'branch')
    Path('wc/file').write_text('first\nsecond\n')
    Path('wc/big').write_bytes(hashlib.shake_256(b'svnkit').digest(2 * 1024 * 1024))
    run('add', 'wc/big')
    run('propset', 'test:property', 'value', 'wc/file')
    run('propset', 'svn:externals', '^/libs vendor', 'wc')
    run('diff', 'wc/file')
    run('commit', 'wc', '-m', 'edit')
    run('status', '-u', 'peer')
    Path('peer/file').write_text('first\ncompeting\n')
    run('commit', 'peer', '-m', 'stale', user='bob', fail=True)
    run('update', 'peer', user='bob')
    run('resolve', '--accept', 'theirs-full', 'peer/file')
    if (Path('peer/big').read_bytes() != Path('wc/big').read_bytes() or
            Path('peer/vendor/lib').read_text() != 'external\n'):
        raise RuntimeError('incorrect update or external contents')
    run('update', 'wc')
    run('blame', 'wc/file')
    run('lock', 'wc/file', '-m', 'mine')
    run('lock', '--force', 'peer/file', user='bob')
    run('unlock', '--force', url + '/trunk/file')
    run('lock', 'wc/file', '--force')
    run('unlock', 'wc/file')
    # 1.10.13 sends PROPPATCH / in opt-in v2 mode, even to Apache.
    run('propset', '--revprop', '-r3', 'test:note', 'note', url, fail=lane == 'dav-v2')
    run('propget', '--revprop', '-r3', 'test:note', url)
    run('switch', url + '/branch', 'wc')
    run('merge', '-c3', url + '/trunk', 'wc')
    run('commit', 'wc', '-m', 'merge')
    run('copy', 'wc/file', 'wc/copy')
    run('move', 'wc/copy', 'wc/moved')
    run('commit', 'wc', '-m', 'copy and move')
    run('log', '-v', url)
    return records


def exercise(lane, server):
    out = Path('/out') / (lane + '-' + server)
    out.mkdir()
    ROOT.mkdir()
    os.chdir(ROOT)
    shutil.copytree('/tmp/seed', 'repo')
    with (out / 'server.log').open('w') as log, subprocess.Popen(
            command(lane, server), stdout=log, stderr=log) as proc:
        try:
            for _ in range(100):
                with socket.socket() as sock:
                    if sock.connect_ex(('127.0.0.1', 8369)) == 0:
                        break
                if proc.poll() is not None:
                    raise RuntimeError((out / 'server.log').read_text())
                time.sleep(.05)
            else:
                raise TimeoutError(server)
            records = scenario(lane, out)
        finally:
            proc.terminate()
            proc.wait(timeout=10)
    if server == 'apache' and lane != 'svn':
        method = 'POST /repo/!svn/me ' if lane == 'dav-v2' else 'MKACTIVITY /repo/!svn/act/'
        if method not in (out / 'server.log').read_text():
            raise RuntimeError(f'{lane}: expected {method} in Apache log')
    dump = subprocess.check_output([ADMIN, 'dump', '-q', 'repo'])
    (out / 'repo.dump').write_bytes(dump)
    os.chdir('/tmp')
    shutil.rmtree(ROOT)
    return records, re.sub(rb'K 8\nsvn:date\nV 27\n[0-9T:.\-]{26}Z', b'DATE', dump)


transports = ['svn', 'dav-v1', 'dav-v2']
lanes = sys.argv[1:] or transports
if not set(lanes) <= set(transports) or len(set(lanes)) != len(lanes):
    sys.exit('Expected unique transports: svn dav-v1 dav-v2')
os.chdir('/tmp')
seed()
failed = False
for lane in lanes:
    apache, a = exercise(lane, 'apache')
    go, b = exercise(lane, 'go')
    differences = 0
    for x, y in zip(apache, go, strict=True):
        if x != y or x['code'] != x['expected']:
            print(x, y, flush=True)
            differences += 1
    print(lane, len(apache), 'steps, mismatches:', differences, 'dumps equal:', a == b, flush=True)
    failed |= a != b or differences != 0
sys.exit(failed)
