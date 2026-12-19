FROM gosvn-accept:1.15.0
RUN apt-get update && apt-get install -y --no-install-recommends openjdk-21-jdk-headless && rm -rf /var/lib/apt/lists/*
WORKDIR /opt
COPY svnkit.zip .
RUN echo 'f95e8494f7e5220b829bad21456a3e2eee11593e8071291b9f47d15ce61cf588  svnkit.zip' | sha256sum -c - && \
    jar xf svnkit.zip && rm svnkit.zip && chmod +x svnkit-1.10.13/bin/jsvn && \
    cp -a /bin-svn /bin-jsvn && printf '%s\n' '#!/bin/sh' 'exec /opt/svnkit-1.10.13/bin/jsvn "$@"' > /bin-jsvn/svn && /bin-jsvn/svn --version
