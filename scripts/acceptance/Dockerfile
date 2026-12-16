FROM golang:1.27
RUN apt-get update && apt-get install -y --no-install-recommends autoconf libtool libapr1-dev libaprutil1-dev libsqlite3-dev zlib1g-dev liblz4-dev libutf8proc-dev python3
WORKDIR /src
COPY . .
RUN chmod -R u+w . && ./autogen.sh && CFLAGS='-O0 -g0' ./configure --disable-shared --without-serf --without-berkeley-db --without-sasl --disable-nls && \
    make -j4 all entries-dump atomic-ra-revprop-change lock-helper wc-lock-tester wc-incomplete-tester && \
    mkdir /bin-svn && for exe in svn svnadmin svndumpfilter svnfsfs svnlook svnmucc svnrdump svnserve svnsync svnversion; do cp subversion/$exe/$exe /bin-svn/ || exit 1; done && \
    cp tools/server-side/svnauthz tools/server-side/svnauthz-validate subversion/tests/cmdline/entries-dump \
       subversion/tests/cmdline/atomic-ra-revprop-change subversion/tests/cmdline/lock-helper \
       subversion/tests/libsvn_wc/wc-lock-tester subversion/tests/libsvn_wc/wc-incomplete-tester /bin-svn/ && \
    test "$(/bin-svn/svn --version --quiet)" = 1.15.0
