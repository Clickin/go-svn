import json
import subprocess


def dav_command(addr, home, binary, htpasswd='htpasswd'):
    users = home / 'users'
    for name in ('jrandom', 'jconstant', 'JRANDOM', 'JCONSTANT', '__dumpster__'):
        password = '__loadster__' if name == '__dumpster__' else 'rayjandom'
        subprocess.run([htpasswd, '-bs' if users.exists() else '-bcs', users, name, password],
                       check=True, stderr=subprocess.PIPE)
    if binary:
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
        return [binary, '--listen', addr, '--parent-path', work / 'repositories',
                '--mount-path', '/svn-test-work/repositories',
                '--location', f'/svn-test-work/local_tmp/repos=repo:{work}/local_tmp/repos',
                '--location', f'/svn-test-work/local_tmp/trojan=repo:{work}/local_tmp/trojan',
                '--locations', config, '--authz-file', work / 'authz', '--password-file', users, '--require-user']
