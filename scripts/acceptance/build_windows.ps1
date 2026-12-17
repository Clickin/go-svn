# Run in an empty directory with PowerShell 7.4+, Python 3.12 and Visual C++.
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
function Extract($url, $digest, $algorithm = 'SHA256') {
    $file = Split-Path $url -Leaf
    curl.exe -fLsS --retry 3 $url -o $file
    if ((Get-FileHash $file -Algorithm $algorithm).Hash -ne $digest) { throw "Bad digest: $file" }
    tar.exe -xf $file
}
Extract https://www.apachelounge.com/download/VS18/binaries/httpd-2.4.72-261209-Win64-VS18.zip 12940ba85884332b3cbf6c0e3b03dd74819087df6bc42032b4105b7d847c61a2
Extract https://archive.apache.org/dist/serf/serf-1.3.10.tar.bz2 be81ef08baa2516ecda76a77adf7def7bc3227eeb578b9a33b45f7b41dc064e6
Extract https://www.sqlite.org/2025/sqlite-amalgamation-3500400.zip 1d3049dd0f830a025a53105fc79fd2ab9431aea99e137809d064d8ee8356b032
Extract https://archive.apache.org/dist/subversion/subversion-1.15.0.tar.gz cd75df45c549682e94037d3a49a521096960ca4b2b83ecd698938960f242533f87c82fac466ca2e937f46812ee52aa6214483cc0d3f7920dfc83826e3ce6219f SHA512

$vs = & "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe" -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
& "$vs\Common7\Tools\Launch-VsDevShell.ps1" -Arch amd64 -HostArch amd64 -SkipAutomaticLocation
# Apache Lounge supplies one SDK for httpd, APR, APR-util, Expat, OpenSSL and zlib.
Copy-Item Apache24/lib/libz.lib Apache24/lib/z.lib
Push-Location serf-1.3.10
cl.exe /nologo /MD /O2 /c /I. /I../Apache24/include /DWIN32 /DWIN64 /DWIN32_LEAN_AND_MEAN /DNDEBUG /DSERF_HAVE_SSPI /DOPENSSL_NO_STDIO *.c buckets/*.c auth/*.c
lib.exe /nologo /out:serf-1.lib *.obj
Pop-Location

# SVN's inline build defines SQLITE_OMIT_WAL, which hides a Win32 filename helper.
Push-Location sqlite-amalgamation-3500400
New-Item -ItemType Directory include,lib | Out-Null
Copy-Item sqlite3.h include
cl.exe /nologo /MD /O2 /c sqlite3.c
lib.exe /nologo /out:lib/sqlite3.lib sqlite3.obj
Pop-Location

Push-Location subversion-1.15.0
python gen-make.py -t vcproj --vsnet-version=2022 --with-apr=../Apache24 --with-apr-util=../Apache24 --with-httpd=../Apache24 --with-zlib=../Apache24 --with-openssl=../Apache24 --with-serf=../serf-1.3.10 --with-sqlite=../sqlite-amalgamation-3500400
$tools = 'svn','svnadmin','svnlook','svnmucc','svnserve','svnrdump','svnsync','svnversion','svndumpfilter','svnfsfs','svnauthz','svnauthz-validate','entries-dump','wc-lock-tester','wc-incomplete-tester','lock-helper','atomic-ra-revprop-change'
$modules = 'mod_dav_svn','mod_authz_svn','mod_dontdothat'
$targets = ($tools -replace '^','Programs\') + ($modules -replace '^','Libraries\')
msbuild subversion_vcnet.sln /m /v:minimal /p:Configuration=Release /p:Platform=x64 /p:PlatformToolset=v145 "/t:$($targets -join ';')"
New-Item -ItemType Directory ../dist/subversion/tests -Force | Out-Null
Copy-Item subversion/tests/cmdline ../dist/subversion/tests -Recurse
Copy-Item ../Apache24/bin,../Apache24/modules ../dist -Recurse
Get-ChildItem Release -Recurse -Include *.dll,*.exe | Copy-Item -Destination ../dist/bin
Get-ChildItem Release -Recurse -Filter *.so | Copy-Item -Destination ../dist/modules
Pop-Location
foreach ($tool in $tools) { Get-Item "dist/bin/$tool.exe" | Out-Null }
foreach ($module in $modules) { Get-Item "dist/modules/$module.so" | Out-Null }
./dist/bin/svn.exe --version
