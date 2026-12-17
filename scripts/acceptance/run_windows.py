import argparse
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from dav import dav_command
from report import report
from suite import execute, prepare


def httpd_command(addr, home, bins):
    # Use the same pinned shell fragment as httpd.sh, with native absolute paths.
    source = (home / 'cmdline/davautocheck.sh').read_text()
    start = source.index('Alias /nodavroot ')
    end = source.index('__EOF__', source.index('/REDIRECT-TEMP-', start))
    fragment = 'cat <<__EOF__\n' + source[start:end] + '__EOF__\n'
    fragment = fragment.replace('$ABS_BUILDDIR/subversion/tests', '$ABS_BUILDDIR')
    fragment = fragment.replace('cat >> "$HTTPD_CFG"', 'cat')
    path = home.as_posix()
    env = dict(os.environ, ABS_BUILDDIR=path,
               HTTPD_USERS=f'"{path}/users"', HTTPD_GROUPS=f'"{path}/groups"',
               HTTPD_DONTDOTHAT=path + '/dontdothat', ADVERTISE_V2_PROTOCOL='on',
               CACHE_REVPROPS_SETTING='off', BLOCK_READ_SETTING='off', SVN_PATH_AUTHZ_LINE='')
    bash = Path(shutil.which('git')).parents[1] / 'bin/bash.exe'
    locations = subprocess.check_output([bash, '-e'], input=fragment.encode(), env=env).decode()
    assert locations.count('<Location ') == 14 and 'REDIRECT-TEMP-' in locations
    (home / 'groups').write_text('random: jrandom\nconstant: jconstant\n')
    (home / 'dontdothat').write_text('[recursive-actions]\n/ = deny\n')
    (home / 'empty').mkdir()
    (home / 'mime.types').touch()
    modules = ('mime alias dav dav_fs auth_basic authn_core authn_file authz_core authz_user '
               'authz_groupfile authz_host access_compat dav_svn authz_svn dontdothat')
    config = home / 'httpd.conf'
    config.write_text(f'ServerRoot "{path}"\n' + ''.join(
        f'LoadModule {mod}_module "{bins.parent.as_posix()}/modules/mod_{mod}.so"\n'
        for mod in modules.split()) + f"""
DocumentRoot empty
ServerName localhost
Listen {addr}
PidFile httpd.pid
ErrorLog error.log
TypesConfig mime.types
DavLockDB lock.db
""" + locations)
    # Single-process mode: terminating the suite must also release all repo handles.
    return [bins / 'httpd.exe', '-X', '-d', home, '-f', config]


def run(server, binary, script, bins, out, httpd_version):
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
        addr = f'127.0.0.1:{port}'
        args = [sys.executable, script.name, f'--bin={bins}', f'--tools-bin={bins}',
                '--parallel-instances=0']
        if httpd_version:
            cmd = dav_command(addr, Path(tmp), binary, bins / 'htpasswd.exe')
            if not cmd:
                cmd = httpd_command(addr, Path(tmp), bins)
            args.extend(['--url=http://' + addr, '--httpd-version=' + httpd_version])
        else:
            cmd = [binary, '-d', '--foreground', '-r', root,
                   '--listen-host', '127.0.0.1', '--listen-port', str(port)]
            args.append('--url=svn://' + addr)
        env = dict(os.environ, HOME=tmp, USERPROFILE=tmp, APPDATA=tmp, PYTHONUTF8='1')
        try:
            return execute(server, suite, root, port, cmd, args, env, log)
        except Exception:
            error = Path(tmp) / 'error.log'
            if error.exists():
                print(error.read_text(errors='replace')[-2000:], flush=True)
            if log.exists():
                print(log.read_text(errors='replace')[-2000:], flush=True)
            raise


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--src', required=True, type=Path)
    parser.add_argument('--bin', required=True, type=Path)
    parser.add_argument('--dav', action='store_true')
    parser.add_argument('--go', type=Path, help='Go server executable; omit for Apache only')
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
    httpd_version = None
    if options.dav:
        version = subprocess.check_output([bins / 'httpd.exe', '-v'], text=True)
        httpd_version = re.search(r'Apache/([\d.]+)', version)[1]
    servers = {'apache': None if options.dav else bins / 'svnserve.exe'}
    if options.go:
        servers['go'] = options.go.resolve()
    out = options.out.resolve()
    out.mkdir(parents=True, exist_ok=True)
    with ThreadPoolExecutor(2) as pool:
        jobs = [pool.submit(run, name, binary, scripts[s], bins, out, httpd_version)
                for s in suites for name, binary in servers.items()]
        try:
            data = dict(job.result() for job in jobs)
        finally:
            for job in jobs:
                job.cancel()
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
