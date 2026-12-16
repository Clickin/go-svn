#!/bin/sh
set -eu
# cwd is the suite's private cmdline copy. Reuse 1.15.0's location generator
# (including authz variants, non-SVN roots, DontDoThat and redirects).
HTTPD_CFG=$HOME/httpd.conf
export HTTPD_USERS=$HOME/users
HTTPD_GROUPS=$HOME/groups
HTTPD_DONTDOTHAT=$HOME/dontdothat
export ABS_BUILDDIR=$HOME ADVERTISE_V2_PROTOCOL=$2
export CACHE_REVPROPS_SETTING=off BLOCK_READ_SETTING=off SVN_PATH_AUTHZ_LINE=''
printf 'random: jrandom\nconstant: jconstant\n' > "$HTTPD_GROUPS"
printf '[recursive-actions]\n/ = deny\n' > "$HTTPD_DONTDOTHAT"
mkdir -p "$HOME/subversion/tests"
ln -s "$PWD" "$HOME/subversion/tests/cmdline"
{
    for mod in mpm_event mime alias dav dav_fs auth_basic authn_core authn_file authz_core authz_user authz_groupfile authz_host access_compat; do
        echo "LoadModule ${mod}_module /usr/lib/apache2/modules/mod_$mod.so"
    done
    cat <<EOF
LoadModule dav_svn_module /src/subversion/mod_dav_svn/.libs/mod_dav_svn.so
LoadModule authz_svn_module /src/subversion/mod_authz_svn/.libs/mod_authz_svn.so
LoadModule dontdothat_module /src/tools/server-side/mod_dontdothat/.libs/mod_dontdothat.so
ServerRoot $HOME
DefaultRuntimeDir $HOME
DocumentRoot $HOME/empty
ServerName localhost
Listen $1
PidFile $HOME/httpd.pid
ErrorLog $HOME/error.log
TypesConfig $HOME/mime.types
DavLockDB $HOME/lock.db
EOF
} > "$HTTPD_CFG"
mkdir "$HOME/empty"
touch "$HOME/mime.types"
{
    echo "cat >> \"$HTTPD_CFG\" <<__EOF__"
    awk '/^Alias \/nodavroot / {copy=1} copy {print} /^RedirectMatch .*REDIRECT-TEMP-/ {getline; print; exit}' davautocheck.sh
} > "$HOME/locations.sh"
# shellcheck source=/dev/null
. "$HOME/locations.sh"
grep -q '^RedirectMatch .*REDIRECT-TEMP-' "$HTTPD_CFG"
exec apache2 -DFOREGROUND -f "$HTTPD_CFG"
