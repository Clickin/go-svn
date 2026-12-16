FROM golang:1.27
RUN apt-get update && apt-get install -y --no-install-recommends autoconf libtool libapr1-dev libaprutil1-dev libsqlite3-dev zlib1g-dev liblz4-dev libutf8proc-dev python3 apache2-dev apache2-bin apache2-utils libserf-dev
WORKDIR /src
COPY . .
RUN chmod -R u+w . && ./autogen.sh && CFLAGS='-O0 -g0' ./configure --with-serf --with-apxs=/usr/bin/apxs --without-berkeley-db --without-sasl --disable-nls && \
    make -j4 all apache-mod mod_dontdothat entries-dump atomic-ra-revprop-change lock-helper wc-lock-tester wc-incomplete-tester
RUN mkdir /bin-svn && cp -a subversion/libsvn_*/.libs/*.so.* /usr/local/lib/ && ldconfig && \
    for exe in svn svnadmin svndumpfilter svnfsfs svnlook svnmucc svnrdump svnserve svnsync svnversion; do cp subversion/$exe/.libs/$exe /bin-svn/ || exit 1; done && \
    cp tools/server-side/.libs/svnauthz tools/server-side/.libs/svnauthz-validate subversion/tests/cmdline/.libs/entries-dump \
       subversion/tests/cmdline/.libs/atomic-ra-revprop-change subversion/tests/cmdline/.libs/lock-helper \
       subversion/tests/libsvn_wc/.libs/wc-lock-tester subversion/tests/libsvn_wc/.libs/wc-incomplete-tester /bin-svn/ && \
    test "$(/bin-svn/svn --version --quiet)" = 1.15.0 && /bin-svn/svn --version | grep ra_serf
