FROM ubuntu:22.04@sha256:962f6cadeae0ea6284001009daa4cc9a8c37e75d1f5191cf0eb83fe565b63dd7
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    ca-certificates git openssh-server libatomic1 libstdc++6 && \
    rm -rf /var/lib/apt/lists/* && mkdir -p /run/sshd /opt/code-server && \
    useradd --create-home --uid 1000 --shell /bin/bash coder
RUN --mount=from=code_server_release,target=/release,ro \
    echo '614877cf71005f14ea252bd2d9b1c12237cf7d73681ef150f0dff7f13849fdb5  /release/code-server.tar.gz' | sha256sum -c - && \
    tar -xzf /release/code-server.tar.gz --strip-components=1 -C /opt/code-server && \
    ln -s /opt/code-server/bin/code-server /usr/local/bin/code-server
COPY dev/workspace-code-server/start.sh /usr/local/bin/rock-workspace-start
RUN chmod 0555 /usr/local/bin/rock-workspace-start
USER 1000:1000
ENV HOME=/home/coder
WORKDIR /workspace
EXPOSE 8080 2222
ENTRYPOINT ["/usr/local/bin/rock-workspace-start"]
